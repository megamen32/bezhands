//go:build linux || darwin

package rootservice

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

// manage puts the service in place or takes it away. It runs once under sudo.
func manage(action string, args []string) error {
	if os.Geteuid() != 0 {
		return errors.New("run this with sudo")
	}
	switch action {
	case "install":
		return install(args)
	case "remove":
		return remove()
	}
	return fmt.Errorf("root-service install --machine NAME --key KEY [--uid UID], or root-service remove")
}

func install(args []string) error {
	flags := flag.NewFlagSet("root-service install", flag.ContinueOnError)
	machine := flags.String("machine", "", "name of this machine in BezHands")
	key := flags.String("key", "", "public key of the Hubs at home, connection_rights.key of /healthz")
	caller, _ := strconv.Atoi(os.Getenv("SUDO_UID"))
	owner := flags.Int("uid", caller, "the user BezHands runs as")
	if err := flags.Parse(args); err != nil {
		return err
	}
	uid := *owner
	if uid <= 0 {
		return errors.New("run this with sudo as the user of BezHands, or name them with --uid")
	}
	if _, err := connectionrights.DecodeKey(*key); err != nil || *machine == "" {
		return errors.New("--machine and a valid --key are needed")
	}
	raw, err := json.Marshal(settings{Machine: *machine, Key: *key, UID: uid})
	if err != nil {
		return err
	}
	stopUnits()
	// The program is a copy that only root can change: the user owns theirs.
	if err := copySelf(programPath); err != nil {
		return err
	}
	if err := os.MkdirAll(settingsDir, 0o700); err != nil {
		return err
	}
	if err := errors.Join(os.Chmod(settingsDir, 0o700), os.WriteFile(filepath.Join(settingsDir, settingsFile), raw, 0o600)); err != nil {
		return err
	}
	for path, text := range units(uid) {
		if err := errors.Join(os.WriteFile(path, []byte(text), 0o644), os.Chmod(path, 0o644)); err != nil {
			return err
		}
	}
	return startUnits()
}

func remove() error {
	stopUnits()
	paths := []string{programPath, socketPath}
	for path := range units(0) {
		paths = append(paths, path)
	}
	var err error
	for _, path := range paths {
		if failed := os.Remove(path); failed != nil && !errors.Is(failed, os.ErrNotExist) {
			err = errors.Join(err, failed)
		}
	}
	return errors.Join(err, os.RemoveAll(settingsDir))
}

func copySelf(to string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	from, err := os.Open(self)
	if err != nil {
		return err
	}
	defer from.Close()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	next, err := os.CreateTemp(filepath.Dir(to), ".bezhands-root-")
	if err != nil {
		return err
	}
	defer os.Remove(next.Name())
	if _, err = io.Copy(next, from); err == nil {
		err = next.Chmod(0o755)
	}
	if err = errors.Join(err, next.Close()); err != nil {
		return err
	}
	return os.Rename(next.Name(), to)
}

func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %v: %w: %s", name, args, err, out)
	}
	return nil
}
