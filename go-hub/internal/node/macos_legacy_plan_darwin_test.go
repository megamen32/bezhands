//go:build darwin

package node

import (
	"strings"
	"testing"
	"time"

	shell "github.com/megamen32/gptadmin/go-shellmcp/runtime"
)

func TestLegacyBlocker(t *testing.T) {
	for _, test := range []struct {
		name, want string
		change     func(*legacyDecision)
	}{
		{"same", "", func(*legacyDecision) {}},
		{"seed", "", func(o *legacyDecision) { o.seed, o.origin = o.origin, "" }},
		{"root", "LaunchDaemon", func(o *legacyDecision) { o.root = true }},
		{"different user", "belongs to this user", func(o *legacyDecision) { o.owned = false }},
		{"different hub", "different hub", func(o *legacyDecision) { o.client += "/other" }},
		{"busy", "worker directories", func(o *legacyDecision) { o.busy = true }},
		{"offline", "full is not ready", func(o *legacyDecision) { o.ready = false }},
	} {
		t.Run(test.name, func(t *testing.T) {
			o := legacyDecision{owned: true, ready: true, client: "https://hub.example/", origin: "https://hub.example"}
			test.change(&o)
			if got := legacyBlocker(o); test.want == "" && got != "" || !strings.Contains(got, test.want) {
				t.Fatalf("blocker = %q, want %q", got, test.want)
			}
		})
	}
}

func TestPlanLegacyChildren(t *testing.T) {
	old := shell.LegacyChild{Ref: "old", Command: "/bin/cat"}
	fresh := shell.LegacyChild{Ref: "new", URL: "https://child.example/mcp"}
	for _, test := range []struct {
		name, blocker string
		input         shell.LegacyChild
		add           int
	}{
		{"duplicate", "", old, 0},
		{"new", "", fresh, 1},
		{"ref conflict", "different address or command", shell.LegacyChild{Ref: "old", Command: "/bin/false"}, 0},
		{"env credential", "needs its credential", shell.LegacyChild{Ref: "new", EnvCredential: "missing"}, 0},
		{"header credential", "needs its credential", shell.LegacyChild{Ref: "new", HeaderCredential: "missing"}, 0},
		{"legacy path", "depends on legacy", shell.LegacyChild{Ref: "new", Command: "/legacy/install/child"}, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := planLegacyChildren(legacyPaths{etc: "/legacy/etc", install: "/legacy/install"},
				[]shell.LegacyChild{old}, []shell.LegacyChild{test.input}, nil, nil)
			if len(got) != test.add || test.blocker == "" && err != nil || test.blocker != "" && (err == nil || !strings.Contains(err.Error(), test.blocker)) {
				t.Fatalf("got %d additions, error %v", len(got), err)
			}
		})
	}
	for _, test := range []struct {
		name                   string
		source, prior          shell.LegacyChild
		available, unavailable map[string]bool
		wantError              bool
	}{
		{"legacy-only environment", shell.LegacyChild{Ref: "old", Command: "/bin/cat", Env: map[string]string{"TOKEN": "$FIXTURE"}}, old, nil, nil, true},
		{"unmatched environment binding", shell.LegacyChild{Ref: "old", Command: "/bin/cat", Env: map[string]string{"TOKEN": "${FIXTURE}"}}, old, map[string]bool{"FIXTURE": true}, nil, true},
		{"configured environment", shell.LegacyChild{Ref: "old", Command: "/bin/cat", Env: map[string]string{"TOKEN": "${FIXTURE}"}},
			shell.LegacyChild{Ref: "old", Command: "/bin/cat", Env: map[string]string{"TOKEN": "${FIXTURE}"}}, map[string]bool{"FIXTURE": true}, nil, false},
		{"duplicate full has missing credential", old, old, nil, map[string]bool{"old": true}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := planLegacyChildren(legacyPaths{etc: "/legacy/etc", install: "/legacy/install"},
				[]shell.LegacyChild{test.prior}, []shell.LegacyChild{test.source}, test.available, test.unavailable)
			if (err != nil) != test.wantError {
				t.Fatalf("error=%v, wantError=%t", err, test.wantError)
			}
		})
	}
	for _, test := range []struct {
		name                       string
		sourceEnabled, fullEnabled bool
		wantError                  string
	}{
		{"enabled client MCP disabled in full", true, false, "disabled in full"},
		{"matching enabled entries", true, true, ""},
		{"disabled client entry", false, false, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := shell.LegacyChild{Ref: "old", Command: "/bin/cat", Enabled: test.sourceEnabled}
			prior := shell.LegacyChild{Ref: "old", Command: "/bin/cat", Enabled: test.fullEnabled}
			_, err := planLegacyChildren(legacyPaths{etc: "/legacy/etc", install: "/legacy/install"},
				[]shell.LegacyChild{prior}, []shell.LegacyChild{source}, nil, nil)
			if test.wantError == "" && err != nil ||
				test.wantError != "" && (err == nil || !strings.Contains(err.Error(), test.wantError) || !strings.Contains(err.Error(), `"old"`)) {
				t.Fatalf("error=%v, want %q naming old", err, test.wantError)
			}
		})
	}
	for _, test := range []struct {
		name, priorCwd, sourceCwd string
		wantError                 bool
	}{
		{"same working directory", "/work/one", "/work/one", false},
		{"different working directory", "/work/one", "/work/two", true},
		{"both working directories unset", "", "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			prior := shell.LegacyChild{Ref: "old", Command: "/bin/cat", Cwd: test.priorCwd, Enabled: true}
			source := shell.LegacyChild{Ref: "old", Command: "/bin/cat", Cwd: test.sourceCwd, Enabled: true}
			_, err := planLegacyChildren(legacyPaths{etc: "/legacy/etc", install: "/legacy/install"},
				[]shell.LegacyChild{prior}, []shell.LegacyChild{source}, nil, nil)
			if (err != nil) != test.wantError ||
				err != nil && (!strings.Contains(err.Error(), `"old"`) || !strings.Contains(err.Error(), "working directory")) {
				t.Fatalf("error=%v, wantError=%t", err, test.wantError)
			}
		})
	}
}

func TestPlanLegacyChildrenPathDependencies(t *testing.T) {
	p := legacyPaths{etc: "/legacy/etc", install: "/legacy/install"}
	for _, test := range []struct {
		name  string
		child shell.LegacyChild
		want  bool
	}{
		{"safe", shell.LegacyChild{Command: "/bin/cat", Cwd: "/other"}, false},
		{"command", shell.LegacyChild{Command: "/legacy/install/bin/child"}, true},
		{"cwd", shell.LegacyChild{Cwd: "/legacy/etc"}, true},
		{"args", shell.LegacyChild{Args: []string{"--config=/legacy/etc/config"}}, true},
		{"env", shell.LegacyChild{Env: map[string]string{"PATH": "/bin:/legacy/install/bin"}}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.child.Ref = "old"
			got := referencesLegacyPaths(p, test.child.Command, test.child.Cwd, test.child.Args, test.child.Env)
			if got != test.want {
				t.Fatalf("dependency = %t, want %t", got, test.want)
			}
			// A matching Full record must be safe too, even with no additions.
			additions, err := planLegacyChildren(p, []shell.LegacyChild{test.child}, []shell.LegacyChild{test.child}, nil, nil)
			if (err != nil) != test.want || len(additions) != 0 {
				t.Fatalf("duplicate additions=%d error=%v wantError=%t", len(additions), err, test.want)
			}
		})
	}
}

func TestLegacyRetryDelay(t *testing.T) {
	for uptime, want := range map[time.Duration]time.Duration{
		0:                 5 * time.Second,
		119 * time.Second: 5 * time.Second,
		2 * time.Minute:   10 * time.Minute,
		24 * time.Hour:    10 * time.Minute,
	} {
		if got := legacyRetryDelay(uptime); got != want {
			t.Errorf("retry after %s of uptime: got %s, want %s", uptime, got, want)
		}
	}
}
