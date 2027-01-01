//go:build !windows && !darwin && !(linux && (amd64 || arm64))

package osuser

const Supported = false

func become(Account) (func() error, error) { return nil, ErrUnsupported }
