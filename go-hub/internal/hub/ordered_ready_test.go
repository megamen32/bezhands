package hub

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// The mesh daemon hears from a working node often enough that a few lost calls
// do not cost it the role, and nothing after the node is told to stop.
func TestWorkingNodeVouchesForItself(t *testing.T) {
	s, mesh := coordinatorMesh(t)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); vouchForNode(ctx, s.ordered.mesh) }()
	deadline := time.Now().Add(2*orderedReadyEvery + time.Second)
	for {
		mesh.mu.Lock()
		calls := len(mesh.vouched)
		mesh.mu.Unlock()
		if calls >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d calls in %s", calls, 2*orderedReadyEvery+time.Second)
		}
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	<-done
	want := readyCall{For: orderedYieldAfter.Milliseconds(), RestartAfter: orderedHangRestart.Milliseconds()}
	if mesh.vouched[0] != want || 3*orderedReadyEvery > orderedYieldAfter {
		t.Fatalf("vouched %+v every %s", mesh.vouched[0], orderedReadyEvery)
	}
}

// Requests that wait for each other for ever end the process. A disk that does
// not return never does.
func TestOnlyDeadlockEndsTheProcess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		held, ended := make(chan struct{}), 0
		w := &lockWatch{end: func(string) { ended++ }}
		go w.watch(ctx, stateLockInterval, func() { <-held })
		time.Sleep(orderedHangRestart - time.Second)
		if ended != 0 {
			t.Fatal("ended too early")
		}
		time.Sleep(2 * time.Second)
		if ended != 1 {
			t.Fatalf("ended %d times", ended)
		}
		close(held)
		time.Sleep(3 * orderedHangRestart)
		if ended != 1 {
			t.Fatal("ended although the locks are free")
		}
		cancel()
		synctest.Wait()
	})
}

func TestFileWaitIsNoDeadlock(t *testing.T) {
	for stack, want := range map[string]bool{
		"goroutine 7 [syscall, 6 minutes]:\nsyscall.Syscall(0x4a)\n\t/x.go:1\nsyscall.fsync(0x9)\n\t/x.go:2\nos.(*File).Sync(0xc0)\n\t/x.go:3\n":                true,
		"goroutine 7 [syscall, 6 minutes]:\nsyscall.renameat(0x9)\n\t/x.go:2\nos.Rename({0xc0})\n\t/x.go:3\n":                                                   true,
		"goroutine 7 [syscall]:\nsyscall.Syscall(0x4a)\n\t/x.go:1\nos.(*File).Sync(0xc0)\n\t/x.go:3\n":                                                          false,
		"goroutine 9 [syscall, 90 minutes]:\nsyscall.Syscall6(0xf7)\n\t/x.go:1\nos.(*Process).pidfdWait(0xc0)\n\t/x.go:2\nos/exec.(*Cmd).Wait(0xc0)\n\t/x.go\n": false,
		"goroutine 5 [syscall, 90 minutes]:\nos/signal.signal_recv()\n\t/x.go:1\nos/signal.loop()\n\t/x.go:2\n":                                                 false,
		"goroutine 3 [sync.Mutex.Lock, 6 minutes]:\nsync.(*Mutex).Lock(...)\n\t/x.go:1\nos.(*File).Write(0xc0)\n\t/x.go:3\n":                                    false,
	} {
		if got := waitsForFile("goroutine 1 [running]:\nmain.main()\n\t/x.go:1\n\n" + stack); got != want {
			t.Errorf("%v for %s", got, strings.SplitN(stack, "\n", 4)[1:3])
		}
	}
}
