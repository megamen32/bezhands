//go:build linux || darwin

package osuser

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"testing"
)

// These tests need root, which has something to give away. CI runs them so.
func nobody(t *testing.T) Account {
	t.Helper()
	if os.Geteuid() != 0 {
		if os.Getenv("BEZHANDS_TEST_AS_ROOT") != "" {
			t.Fatal("this run promised root")
		}
		t.Skip("needs root")
	}
	if !Supported {
		t.Skip("not on this system")
	}
	account, err := Lookup("nobody")
	if err != nil {
		t.Fatal(err)
	}
	return account
}

func secretOfRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "secret")
	if err := os.WriteFile(path, []byte("root only"), 0o600); err != nil {
		t.Fatal(err)
	}
	for at := dir; at != "/" && at != os.TempDir(); at = filepath.Dir(at) {
		_ = os.Chmod(at, 0o755)
	}
	return path
}

func TestDoHasOnlyTheRightsOfTheAccount(t *testing.T) {
	account := nobody(t)
	secret := secretOfRoot(t)
	open := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(open, 0o777); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(open, 0o777)
	for at := filepath.Dir(open); at != "/" && at != os.TempDir(); at = filepath.Dir(at) {
		_ = os.Chmod(at, 0o755)
	}
	var read, write, chown, own error
	err := Do(account, func() {
		_, read = os.ReadFile(secret)
		write = os.WriteFile("/etc/bezhands-root-test", nil, 0o600)
		own = os.WriteFile(filepath.Join(open, "mine"), []byte("x"), 0o600)
		chown = os.Chown(filepath.Join(open, "mine"), 0, 0)
	})
	if err != nil {
		t.Fatal(err)
	}
	if read == nil || write == nil || chown == nil {
		t.Fatalf("root leaked into the step: read=%v write=%v chown=%v", read, write, chown)
	}
	info, err := os.Stat(filepath.Join(open, "mine"))
	if own != nil || err != nil || info.Sys().(*syscall.Stat_t).Uid != account.UID {
		t.Fatalf("the file does not belong to the account: %v %v %v", own, err, info)
	}
	if _, err := os.ReadFile(secret); err != nil {
		t.Fatalf("the process lost its own rights: %v", err)
	}
}

// Files under /proc are guarded by more than their mode.
func TestDoCannotReachTheProcessItself(t *testing.T) {
	account := nobody(t)
	if runtime.GOOS != "linux" {
		t.Skip("/proc")
	}
	held, err := os.Open(secretOfRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	opened := map[string]error{}
	if err := Do(account, func() {
		for _, path := range []string{"/proc/self/environ", "/proc/thread-self/environ", "/proc/self/mem", "/proc/thread-self/mem", "/proc/self/fd/" + strconv.Itoa(int(held.Fd()))} {
			f, err := os.Open(path)
			if f != nil {
				f.Close()
			}
			opened[path] = err
		}
		f, err := os.OpenFile("/proc/sys/kernel/core_pattern", os.O_WRONLY, 0)
		if f != nil {
			f.Close()
		}
		opened["core_pattern"] = err
	}); err != nil {
		t.Fatal(err)
	}
	for path, err := range opened {
		if err == nil {
			t.Errorf("%s opens for the account", path)
		}
	}
}

func TestOutsideHasTheRightsOfTheProcess(t *testing.T) {
	account := nobody(t)
	secret := secretOfRoot(t)
	var inside, outside error
	if err := Do(account, func() {
		Outside(func() { _, outside = os.ReadFile(secret) })
		_, inside = os.ReadFile(secret)
	}); err != nil || outside != nil || inside == nil {
		t.Fatalf("err=%v outside=%v inside=%v", err, outside, inside)
	}
}

func TestDoRefusesRoot(t *testing.T) {
	if err := Do(Account{}, func() { t.Error("the step ran") }); err == nil {
		t.Fatal("a step as root was accepted")
	}
}

func TestDoPassesAPanicOn(t *testing.T) {
	account := nobody(t)
	defer func() {
		if recover() != "stop" {
			t.Fatal("the panic was lost")
		}
	}()
	_ = Do(account, func() { panic("stop") })
}

// Steps and ordinary work share the threads of the runtime. None may keep the
// user of the other.
func TestThreadsKeepTheirOwnUser(t *testing.T) {
	account := nobody(t)
	secret := secretOfRoot(t)
	var wait sync.WaitGroup
	for range 32 {
		wait.Add(2)
		go func() {
			defer wait.Done()
			for range 200 {
				if err := Do(account, func() {
					if _, err := os.ReadFile(secret); err == nil {
						t.Error("a step had the rights of root")
					}
				}); err != nil {
					t.Error(err)
				}
			}
		}()
		go func() {
			defer wait.Done()
			for range 200 {
				if _, err := os.ReadFile(secret); err != nil {
					t.Errorf("the process lost its rights: %v", err)
				}
				runtime.Gosched()
			}
		}()
	}
	wait.Wait()
}
