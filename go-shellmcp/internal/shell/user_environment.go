package shell

import (
	"sort"
	"strings"
)

// sudo logs every variable it is asked to keep together with its value, so the
// environment of another user's command does not go through sudo. It arrives
// as the first line of standard input, and withUserEnvironment reads it.

// readUserEnvironment runs as `sh -c <this> sh <program> <arguments>`. The
// shell's read takes one line and leaves the rest of the input to the program.
// The program is looked up before the caller's own PATH is set.
// It stays on one line, because sudo passes it on in SUDO_COMMAND.
const readUserEnvironment = `IFS= read -r __gptadmin_env || exit 125; ` +
	`__gptadmin_nl=$(printf '\nx'); __gptadmin_nl=${__gptadmin_nl%x}; ` +
	`__gptadmin_run=$(command -v -- "$1") || __gptadmin_run=$1; shift; ` +
	`eval "$__gptadmin_env"; unset __gptadmin_env __gptadmin_nl; ` +
	`exec "$__gptadmin_run" "$@"`

// withUserEnvironment wraps a command that needs an environment.
func withUserEnvironment(argv []string) []string {
	return append([]string{"sh", "-c", readUserEnvironment, "sh"}, argv...)
}

// userEnvironmentLine is the shell line that sets environment. It holds no line
// break of its own: one inside a value is written as a variable of the reader.
// first is a folder that goes before every other one in PATH.
func userEnvironmentLine(environment map[string]string, first string) string {
	names := make([]string, 0, len(environment))
	for name := range environment {
		names = append(names, name)
	}
	sort.Strings(names)
	quote := strings.NewReplacer(`'`, `'\''`, "\n", `'"$__gptadmin_nl"'`)
	var line strings.Builder
	for _, name := range names {
		line.WriteString("export " + name + "='" + quote.Replace(environment[name]) + "'; ")
	}
	if first != "" {
		line.WriteString("export PATH='" + quote.Replace(first) + `':"$PATH"; `)
	}
	return line.String() + "\n"
}
