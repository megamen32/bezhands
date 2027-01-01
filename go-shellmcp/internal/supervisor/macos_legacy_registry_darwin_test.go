package supervisor_test

import (
	"path/filepath"
	"testing"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/supervisor"
)

// Exercise the durable registry boundary: an acknowledged, independent disable
// must survive a failed retirement, including the next Full process startup.
func TestLegacyAdoptionRollbackPreservesEnableState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.json")
	manager := supervisor.NewPersistent(nil, path)
	current := supervisor.Agent{Ref: "existing", Command: "/bin/cat", Enabled: true}
	if err := manager.Upsert(current); err != nil {
		t.Fatal(err)
	}
	finish, err := manager.AdoptLegacy([]supervisor.Agent{{Ref: "adopted", Command: "/bin/cat"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.SetEnabled(current.Ref, false); err != nil {
		t.Fatal(err)
	}
	if err := finish(false); err != nil {
		t.Fatal(err)
	}
	agents, err := supervisor.LoadAgents(path)
	if err != nil {
		t.Fatal(err)
	}
	restarted := supervisor.NewPersistent(agents, path)
	for _, instance := range []*supervisor.Manager{manager, restarted} {
		existing, err := instance.Agent(current.Ref)
		if err != nil || existing.Enabled || len(instance.Agents()) != 1 {
			t.Fatalf("rollback lost acknowledged disable: enabled=%t count=%d err=%v",
				existing.Enabled, len(instance.Agents()), err)
		}
	}
}
