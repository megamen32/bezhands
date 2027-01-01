// Package osuser runs a piece of this program with the file permissions of
// another system user, on one thread, while the rest of the process keeps its
// own. No process is started, so open files stay in this process and nothing
// has to be passed between the two.
package osuser

import (
	"errors"
	"runtime"
)

// ErrUnsupported means that this system cannot change the user of one thread.
var ErrUnsupported = errors.New("this system cannot run a single step as another user")

var errNotOrdinary = errors.New("a step as another user needs an ordinary user")

// Account is a resolved user. The groups are those a login would have. Windows
// has a sign-in session in place of the numbers.
type Account struct {
	UID, GID uint32
	Groups   []uint32
	Session  uint32
	Name     string
	Home     string
}

// Do runs step as account and waits for it. The step must not start programs:
// they would inherit the real user of this process. A goroutine that the step
// starts runs as this process, not as account.
func Do(account Account, step func()) error {
	return onThread(func() (bool, error) {
		restore, err := become(account)
		if err != nil {
			return false, err
		}
		step()
		return restore() == nil, nil
	})
}

// Outside runs step with the permissions of the process, also from inside Do.
func Outside(step func()) {
	_ = onThread(func() (bool, error) { step(); return true, nil })
}

// onThread gives run a thread of its own. A thread that could not get its user
// back is never used again: it ends with its goroutine.
func onThread(run func() (clean bool, err error)) error {
	var err error
	var panicked any
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		clean := false
		defer func() {
			if clean {
				runtime.UnlockOSThread()
			}
		}()
		defer func() { panicked = recover() }()
		clean, err = run()
	}()
	<-done
	if panicked != nil {
		panic(panicked)
	}
	return err
}
