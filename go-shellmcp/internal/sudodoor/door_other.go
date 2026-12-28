//go:build !linux && !darwin

package sudodoor

import "errors"

type Caller struct {
	Name     string
	UID, GID int
}

type Door struct{}

func Open(string, Caller, bool) (*Door, error) {
	return nil, errors.New("sudo is not available on this system")
}

func (*Door) Dir() string     { return "" }
func (*Door) Program() string { return "" }
func (*Door) Close()          {}
func (*Door) Stop()           {}

func Main() bool { return false }
