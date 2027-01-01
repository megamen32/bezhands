//go:build !linux && !darwin

package rootservice

import "errors"

type Permit struct{ Job, Signed string }

type Door struct{}

func Present() bool              { return false }
func Main() bool                 { return false }
func Open(Permit) (*Door, error) { return nil, errors.New("there is no root service for this system") }
func (*Door) Dir() string        { return "" }
func (*Door) Program() string    { return "" }
func (*Door) Close()             {}
func (*Door) Stop()              {}
