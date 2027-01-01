//go:build linux || darwin

package rootservice

import (
	"crypto/ed25519"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/sudodoor"
)

// The test program is also the program under the name sudo.
func TestMain(m *testing.M) {
	if sudodoor.Main() {
		return
	}
	os.Exit(m.Run())
}

type fixture struct {
	t      *testing.T
	signer ed25519.PrivateKey
	ended  chan error
}

// newFixture answers each connection as the service manager does.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	if os.Geteuid() != 0 {
		if os.Getenv("BEZHANDS_TEST_AS_ROOT") != "" {
			t.Fatal("this run promised root")
		}
		t.Skip("needs root")
	}
	if _, err := exec.LookPath("sudo"); err != nil {
		t.Skip("needs sudo")
	}
	signer, err := connectionrights.SigningKey("the secret of the test Hub")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "root-service")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	raw, _ := json.Marshal(settings{Machine: "box", Key: connectionrights.EncodeKey(signer.Public().(ed25519.PublicKey)), UID: 0})
	if err := os.WriteFile(filepath.Join(dir, settingsFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	old := socketPath
	socketPath = filepath.Join(dir, "socket")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close(); socketPath = old })
	f := &fixture{t: t, signer: signer, ended: make(chan error, 16)}
	go func() {
		for {
			conn, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			go func() { f.ended <- service{dir: dir, program: program, now: time.Now}.serve(conn) }()
		}
	}()
	return f
}

func (f *fixture) permit(machine, job string, lasts time.Duration) Permit {
	return Permit{Job: job, Signed: connectionrights.SignRoot(f.signer, machine, job, time.Now().Add(lasts))}
}

func (f *fixture) waitEnd() {
	f.t.Helper()
	select {
	case <-f.ended:
	case <-time.After(10 * time.Second):
		f.t.Fatal("the service did not end")
	}
}

func TestAPermitOpensOneDoorForOneCommand(t *testing.T) {
	f := newFixture(t)
	permit := f.permit("box", "job-1", time.Minute)
	door, err := Open(permit)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(door.Program(), "id", "-un").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "root" {
		t.Fatalf("through the door: %v %s", err, out)
	}
	if _, err := Open(permit); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Fatalf("the same permit twice: %v", err)
	}
	f.waitEnd()
	program := door.Program()
	door.Close()
	f.waitEnd()
	if _, err := os.Stat(program); !os.IsNotExist(err) {
		t.Fatalf("the door is still there: %v", err)
	}
}

func TestTheServiceBelievesOnlyThePermit(t *testing.T) {
	f := newFixture(t)
	other, _ := connectionrights.SigningKey("another Hub")
	good := f.permit("box", "job-1", time.Minute)
	for name, permit := range map[string]Permit{
		"none":            {Job: "job-1"},
		"another Hub":     {Job: "job-1", Signed: connectionrights.SignRoot(other, "box", "job-1", time.Now().Add(time.Minute))},
		"another machine": f.permit("server", "job-1", time.Minute),
		"another job":     {Job: "job-2", Signed: good.Signed},
		"a later end":     {Job: "job-1", Signed: "9" + good.Signed},
		"over":            f.permit("box", "job-1", -time.Second),
		"far too long":    f.permit("box", "job-1", time.Hour),
	} {
		if door, err := Open(permit); err == nil {
			door.Close()
			t.Errorf("%s: the door opened", name)
		}
	}
}

func TestStopEndsWhatTheCommandStarted(t *testing.T) {
	f := newFixture(t)
	door, err := Open(f.permit("box", "job-1", time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(door.Program(), "sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	door.Stop()
	f.waitEnd()
	if err := cmd.Wait(); err == nil {
		t.Fatal("the program ended well")
	}
}

func TestADamagedListStopsRoot(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(socketPath), usedFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if door, err := Open(f.permit("box", "job-1", time.Minute)); err == nil {
		door.Close()
		t.Fatal("a permit opened though it cannot be remembered")
	}
}
