//go:build linux || darwin

package rootservice

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/sudodoor"
)

// settings are written once, by the owner with the password of this machine.
type settings struct {
	Machine string `json:"machine"`
	Key     string `json:"key"` // public, of the Hubs at home
	UID     int    `json:"uid"` // the only user who may ask
}

const (
	settingsFile = "settings.json"
	usedFile     = "used.json"
	permitBytes  = 4 << 10
	// A permit with a later end was not made by a Hub of this version.
	longestPermit = 10 * time.Minute
)

type service struct {
	dir     string
	program string
	now     func() time.Time
}

// Main handles `<program> root-service …`. The service manager gives each
// connection to a program of its own as the standard input, so nothing waits
// in memory between commands.
func Main() bool {
	if len(os.Args) < 2 || os.Args[1] != "root-service" {
		return false
	}
	if len(os.Args) > 2 {
		if err := manage(os.Args[2], os.Args[3:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return true
	}
	if err := serveInput(); err != nil {
		os.Exit(1)
	}
	return true
}

func serveInput() error {
	if os.Geteuid() != 0 {
		return errors.New("the root service is started by the system")
	}
	raw, err := net.FileConn(os.Stdin)
	if err != nil {
		return err
	}
	conn, ok := raw.(*net.UnixConn)
	if !ok {
		return errors.New("a local socket is expected")
	}
	// Standard output and error are the same connection.
	log.SetOutput(io.Discard)
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	for stream := range 3 {
		if err := sudodoor.Dup(int(null.Fd()), stream); err != nil {
			return err
		}
	}
	program, err := os.Executable()
	if err != nil {
		return err
	}
	return service{dir: settingsDir, program: program, now: time.Now}.serve(conn)
}

func (s service) serve(conn *net.UnixConn) error {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	reader := bufio.NewReader(io.LimitReader(conn, permitBytes))
	door, err := s.open(conn, reader)
	if err != nil {
		_ = json.NewEncoder(conn).Encode(answer{Error: err.Error()})
		return err
	}
	defer door.Wait()
	defer door.Close()
	_ = conn.SetReadDeadline(time.Time{})
	if err := json.NewEncoder(conn).Encode(answer{Dir: door.Dir()}); err != nil {
		return err
	}
	// The client holds the connection as long as its command runs.
	if word, err := reader.ReadString('\n'); err == nil && word == stopWord {
		door.Stop()
	}
	return nil
}

func (s service) open(conn *net.UnixConn, reader *bufio.Reader) (*sudodoor.Door, error) {
	var set settings
	raw, err := os.ReadFile(filepath.Join(s.dir, settingsFile))
	if err != nil || json.Unmarshal(raw, &set) != nil {
		return nil, errors.New("the settings of the root service cannot be read")
	}
	if uid, err := peer(conn); err != nil || uid != set.UID {
		return nil, errors.New("this user may not ask")
	}
	line, err := reader.ReadBytes('\n')
	var permit Permit
	if err != nil || json.Unmarshal(line, &permit) != nil {
		return nil, errors.New("there is no permit")
	}
	key, err := connectionrights.DecodeKey(set.Key)
	if err != nil {
		return nil, errors.New("the key of the root service cannot be used")
	}
	until, ok := connectionrights.VerifyRoot(key, set.Machine, permit.Job, permit.Signed)
	if !ok {
		return nil, errors.New("the permit is not signed for this machine and command; if the OAuth secret of the Hub was changed, install the root service again")
	}
	if now := s.now(); !now.Before(until) || until.Sub(now) > longestPermit {
		return nil, errors.New("the permit is out of date")
	}
	account, err := user.LookupId(strconv.Itoa(set.UID))
	if err != nil {
		return nil, errors.New("the user of the root service is gone")
	}
	gid, err := strconv.Atoi(account.Gid)
	if err != nil {
		return nil, err
	}
	if err := s.use(permit.Job, until); err != nil {
		return nil, err
	}
	return sudodoor.Open(s.program, sudodoor.Caller{Name: account.Username, UID: set.UID, GID: gid}, true)
}

// use lets each permit open one door. The list outlives the program and holds
// a job only until its permit ends by itself.
func (s service) use(job string, until time.Time) error {
	failed := errors.New("the root service cannot remember this permit, so it does not use it")
	file, err := os.OpenFile(filepath.Join(s.dir, usedFile), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return failed
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return failed
	}
	raw, err := io.ReadAll(file)
	used := map[string]int64{}
	if err != nil || len(raw) > 0 && json.Unmarshal(raw, &used) != nil {
		return failed
	}
	if _, again := used[job]; again {
		return errors.New("the permit was already used")
	}
	for old, end := range used {
		if end <= s.now().Unix() {
			delete(used, old)
		}
	}
	used[job] = until.Unix()
	if raw, err = json.Marshal(used); err != nil {
		return failed
	}
	// Longer first, then cut: a stop in between leaves text that is refused.
	if _, err := file.WriteAt(raw, 0); err != nil {
		return failed
	}
	if file.Truncate(int64(len(raw))) != nil || file.Sync() != nil {
		return failed
	}
	return nil
}
