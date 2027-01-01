package shell

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/osuser"
)

// The run is a system task on a machine where somebody is signed in.
func TestAskingMachineRunsCommandsAsTheSignedInUser(t *testing.T) {
	if os.Getenv("BEZHANDS_TEST_SIGNED_IN") == "" {
		t.Skip("needs a system task and a signed-in user")
	}
	account, err := osuser.Lookup(osuser.SignedIn)
	if err != nil {
		t.Fatal(err)
	}
	whoami := func(req Request) Result {
		req.Cmd, req.DefaultUser, req.Env = "whoami & echo %MARK%", osuser.SignedIn, map[string]string{"MARK": "given"}
		return Run(context.Background(), req, 0)
	}
	system, user := `nt authority\system`, strings.ToLower(account.Name)
	for name, step := range map[string]struct {
		req  Request
		want string
	}{
		"nobody is asked":      {Request{}, system},
		"an ordinary command":  {Request{Sudo: SudoClosed}, user},
		"root, answered":       {Request{Sudo: SudoAllowed, RunAsUser: "root"}, system},
		"open, but not needed": {Request{Sudo: SudoAllowed}, user},
	} {
		got := whoami(step.req)
		if out := strings.ToLower(got.Stdout); got.ReturnCode != 0 || !strings.Contains(out, step.want) || !strings.Contains(out, "given") {
			t.Errorf("%s: want %s, got %+v", name, step.want, got)
		}
	}
	if got := whoami(Request{Sudo: SudoAllowed, RunAsUser: "somebody"}); got.Error == "" {
		t.Errorf("another user ran: %+v", got)
	}
}
