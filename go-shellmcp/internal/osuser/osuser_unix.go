//go:build !windows

package osuser

import (
	"fmt"
	"os"
	"os/user"
	"strconv"
)

// Privileged reports whether this process has root to give away.
func Privileged() bool { return os.Geteuid() == 0 }

// Ordinary names the ordinary user of a machine whose settings name none.
func Ordinary() string { return "" }

func Lookup(name string) (Account, error) {
	found, err := user.Lookup(name)
	if err != nil {
		return Account{}, fmt.Errorf("lookup %q: %w", name, err)
	}
	names, err := found.GroupIds()
	if err != nil {
		return Account{}, fmt.Errorf("groups of %q: %w", name, err)
	}
	ids := make([]uint32, 0, len(names)+2)
	for _, text := range append([]string{found.Uid, found.Gid}, names...) {
		id, err := strconv.ParseUint(text, 10, 32)
		if err != nil {
			return Account{}, fmt.Errorf("id %q of %q: %w", text, name, err)
		}
		ids = append(ids, uint32(id))
	}
	return Account{UID: ids[0], GID: ids[1], Groups: ids[2:], Name: found.Username, Home: found.HomeDir}, nil
}
