package sudodoor

import (
	"slices"
	"strings"
	"testing"
)

func TestKeepCaller(t *testing.T) {
	caller := []string{"SUDO_USER=me"}
	for args, want := range map[string]string{
		"id -u":                       "env SUDO_USER=me id -u",
		"-u postgres psql -c x":       "-u postgres env SUDO_USER=me psql -c x",
		"-upostgres psql":             "-upostgres env SUDO_USER=me psql",
		"-nu postgres psql":           "-nu postgres env SUDO_USER=me psql",
		"-E -H id":                    "-E -H env SUDO_USER=me id",
		"--user postgres id":          "--user postgres env SUDO_USER=me id",
		"--user=postgres id":          "--user=postgres env SUDO_USER=me id",
		"A=1 B=/x/y id":               "A=1 B=/x/y env SUDO_USER=me id",
		"-- id":                       "-- env SUDO_USER=me id",
		"/opt/a=b/run":                "env SUDO_USER=me /opt/a=b/run",
		"-l":                          "-l",
		"-n -v":                       "-n -v",
		"-i":                          "-i",
		"-e /etc/hosts":               "-e /etc/hosts",
		"--":                          "--",
		"--version":                   "--version",
		"systemctl -u x restart sudo": "env SUDO_USER=me systemctl -u x restart sudo",
	} {
		if got := strings.Join(keepCaller(strings.Fields(args), caller), " "); got != want {
			t.Errorf("sudo %s: %s, want %s", args, got, want)
		}
	}
}

func TestRootEnvironment(t *testing.T) {
	got := rootEnvironment([]string{"PATH=/tmp/door:/usr/bin:/bin", "LD_PRELOAD=/tmp/x.so", "DYLD_INSERT_LIBRARIES=x", "HOME=/home/me", "broken"}, "/tmp/door")
	if want := []string{"PATH=/usr/bin:/bin", "HOME=/home/me"}; !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}
