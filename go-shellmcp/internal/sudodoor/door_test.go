//go:build linux || darwin

package sudodoor

import (
	"os"
	"testing"
)

// The test program is also the program under the name sudo.
func TestMain(m *testing.M) {
	if Main() {
		return
	}
	os.Exit(m.Run())
}
