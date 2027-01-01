package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/osuser"
)

// installFolder holds the program and its keys, as the installer lays them out:
// bin next to the folder of the identity. Any other layout is not touched.
func installFolder() string {
	program, err := os.Executable()
	if err != nil {
		return ""
	}
	root := filepath.Dir(filepath.Dir(program))
	identity := os.Getenv("SHELL_IDENTITY_DIR")
	if identity == "" {
		identity = os.Getenv("SHELLMCP_IDENTITY_DIR")
	}
	if !strings.EqualFold(filepath.Base(filepath.Dir(program)), "bin") || !strings.EqualFold(filepath.Dir(filepath.Clean(identity)), root) {
		return ""
	}
	return root
}

var errInstallLayout = errors.New("the client does not lie as the installer lays it out: bin next to the folder of the identity")

// closeInstallFolder keeps the ordinary user away from the keys and from
// changing the programs that run as the system. New folders in ProgramData are
// open to all.
func closeInstallFolder() error { return withInstallFolder(osuser.CloseFolder) }

// canCloseInstallFolder changes nothing.
func canCloseInstallFolder() error { return withInstallFolder(osuser.CanCloseFolder) }

func withInstallFolder(step func(path, bin string) error) error {
	root := installFolder()
	if root == "" {
		return errInstallLayout
	}
	return step(root, filepath.Join(root, "bin"))
}
