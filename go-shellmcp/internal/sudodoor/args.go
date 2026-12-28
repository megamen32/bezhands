// Package sudodoor lets the word sudo in an agent's command work without a
// password while the owner allows root for that command.
//
// The client puts its own program under the name sudo first in PATH. That
// program has no rights: it hands its arguments and its three streams to the
// client through a socket that exists for this one command, and the client,
// which is root, starts the real sudo with them.
package sudodoor

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	programName = "sudo"
	socketName  = "door"
)

// withValue are the short options of sudo that take one.
const withValue = "CDRTUacghprtu"

var longWithValue = []string{"--chdir", "--chroot", "--close-from", "--command-timeout", "--group", "--host", "--other-user", "--prompt", "--role", "--type", "--user"}

// noCommand are options after which sudo runs no program of the caller, or
// takes file names instead of one.
const noCommand = "eKklVv"

var longNoCommand = []string{"--edit", "--list", "--remove-timestamp", "--reset-timestamp", "--validate", "--version", "--help"}

// commandIndex finds the program in the arguments of sudo, or returns -1.
func commandIndex(args []string) int {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			if i+1 < len(args) {
				return i + 1
			}
			return -1
		case strings.HasPrefix(arg, "--"):
			if slices.Contains(longNoCommand, arg) {
				return -1
			}
			if slices.Contains(longWithValue, arg) {
				i++
			}
		case len(arg) > 1 && arg[0] == '-':
			for at, letter := range arg[1:] {
				if strings.ContainsRune(noCommand, letter) {
					return -1
				}
				if strings.ContainsRune(withValue, letter) {
					if at == len(arg)-2 {
						i++ // the value is the next argument
					}
					break
				}
			}
		case strings.Contains(arg, "=") && !strings.Contains(strings.SplitN(arg, "=", 2)[0], "/"):
			// NAME=value for the program
		default:
			return i
		}
	}
	return -1
}

// keepCaller makes a program see who asked for sudo. The client starts sudo as
// root, so without this SUDO_USER would say root.
func keepCaller(args []string, caller []string) []string {
	at := commandIndex(args)
	if at < 0 || len(caller) == 0 {
		return slices.Clone(args)
	}
	return slices.Concat(args[:at], []string{"env"}, caller, args[at:])
}

// rootEnvironment drops what would change the real sudo itself, and this
// folder, so that a sudo inside the started program is the real one.
func rootEnvironment(environment []string, dir string) []string {
	out := make([]string, 0, len(environment))
	for _, entry := range environment {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || strings.HasPrefix(name, "LD_") || strings.HasPrefix(name, "DYLD_") {
			continue
		}
		if name == "PATH" {
			entry = "PATH=" + pathWithout(value, dir)
		}
		out = append(out, entry)
	}
	return out
}

func pathWithout(path, dir string) string {
	folders := filepath.SplitList(path)
	folders = slices.DeleteFunc(folders, func(folder string) bool { return filepath.Clean(folder) == dir })
	return strings.Join(folders, string(os.PathListSeparator))
}
