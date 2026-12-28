package hub

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A computer with a full node and a separate client runs two programs. The
// panel must show one computer, and must not believe a program nobody approved.
func TestAdminMachinesPutTwoClientsOfOneComputerTogether(t *testing.T) {
	const computer = "p0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	s := New(Config{CtlToken: "compact-admin", ConfigDir: t.TempDir()})
	defer s.Close()
	now := nowFloat()
	s.mu.Lock()
	seedMachineAgent(s, "shell:mac-node", "id-a", "fp-a", now, true)
	seedMachineAgent(s, "shell:mac-client", "id-b", "fp-b", now, true)
	seedMachineAgent(s, "shell:stranger", "id-c", "fp-c", now, false)
	seedMachineAgent(s, "shell:garbled", "id-d", "fp-d", now, true)
	for _, name := range []string{"mac-node", "mac-client", "stranger"} {
		s.agents["shell:"+name].Meta["physical_machine_id"] = computer
		s.agents["shell:"+name].Meta["os"] = "darwin arm64"
	}
	s.agents["shell:garbled"].Meta["physical_machine_id"] = "p-not-an-id"
	s.mu.Unlock()
	view := adminMachinesHTTP(t, s)
	node, client := machineByTarget(t, view, "shell:mac-node"), machineByTarget(t, view, "shell:mac-client")
	if node["physical_machine_id"] != computer || client["physical_machine_id"] != computer {
		t.Fatalf("two clients of one computer stay apart: %v, %v", node["physical_machine_id"], client["physical_machine_id"])
	}
	if node["machine_id"] == client["machine_id"] {
		t.Fatal("tasks of the two clients can no longer be told apart")
	}
	for _, target := range []string{"shell:stranger", "shell:garbled"} {
		if id := machineByTarget(t, view, target)["physical_machine_id"]; id != nil {
			t.Fatalf("%s joined a computer without proof: %v", target, id)
		}
	}
}

// A copied Linux disk carries the machine ID of the original, so equal IDs only
// suggest one computer there and the owner decides.
func TestAdminMachinesOnlySuggestOneLinuxComputer(t *testing.T) {
	computer := "p" + strings.Repeat("ab", 32)
	s := New(Config{CtlToken: "compact-admin", ConfigDir: t.TempDir()})
	defer s.Close()
	s.mu.Lock()
	seedMachineAgent(s, "shell:vm", "id-a", "fp-a", nowFloat(), true)
	s.agents["shell:vm"].Meta["physical_machine_id"], s.agents["shell:vm"].Meta["os"] = computer, "linux"
	s.mu.Unlock()
	row := machineByTarget(t, adminMachinesHTTP(t, s), "shell:vm")
	if row["physical_machine_id"] != nil || row["computer_hint"] != computer {
		t.Fatalf("a hint was taken for a proof or lost: %v %v", row["physical_machine_id"], row["computer_hint"])
	}
}

func TestOwnerPutsAClientIntoAProvenComputer(t *testing.T) {
	row := func(id, physical string) map[string]any {
		out := map[string]any{"machine_id": id, "identity_verified": true, "primary_available": true}
		if physical != "" {
			out["physical_machine_id"] = physical
		}
		return out
	}
	rows := map[string]map[string]any{"hub": row("hub", "pc"), "client": row("client", ""), "other": row("other", "pd")}
	join := func(a, b string) (machineDisplayState, error) {
		return nextMachineDisplayState(machineDisplayState{}, rows, machineDisplayMutation{Action: "associate", MachineID: a, PeerMachineID: b, Confirmed: true, Revision: new(uint64)}, "new")
	}
	for _, pair := range [][2]string{{"hub", "client"}, {"client", "hub"}} {
		if next, err := join(pair[0], pair[1]); err != nil || next.Groups["client"] != "pc" || next.Groups["hub"] != "" {
			t.Fatalf("%v: %v %v", pair, next.Groups, err)
		}
	}
	if _, err := join("hub", "other"); err == nil {
		t.Fatal("two different computers became one")
	}
}

func TestMachineNameSurvivesLearningItsComputer(t *testing.T) {
	state := machineDisplayState{Aliases: map[string]string{"m1": "Рабочий Mac"}}
	row := map[string]any{"machine_id": "m1", "identity_verified": true, "primary_available": true, "physical_machine_id": "pc"}
	applyMachineDisplay([]map[string]any{row}, state)
	if row["display_alias"] != "Рабочий Mac" {
		t.Fatalf("the owner's name is lost: %v", row["display_alias"])
	}
	next, err := nextMachineDisplayState(state, map[string]map[string]any{"m1": row}, machineDisplayMutation{Action: "rename", MachineID: "m1", Revision: new(uint64)}, "")
	if err != nil || len(next.Aliases) != 0 {
		t.Fatalf("the name cannot be taken back: %v %v", next.Aliases, err)
	}
}

func TestExecutorMetaForWriterKeepsAnOlderWriterWorking(t *testing.T) {
	meta := func() map[string]any { return map[string]any{"os": "darwin", "physical_machine_id": "p"} }
	if sent := executorMetaForWriter(meta(), 1278); len(sent) != 1 {
		t.Fatalf("a 1278 writer refuses this heartbeat: %v", sent)
	}
	if sent := executorMetaForWriter(meta(), 1279); len(sent) != 2 {
		t.Fatalf("a 1279 writer does not learn the computer: %v", sent)
	}
}

// The hub keeps a membership entry for itself. It is the machine the owner
// already sees, not a second one with the same name.
func TestAdminMachinesShowTheHubItselfOnce(t *testing.T) {
	s := membershipWriterNode(t, "writer")
	s.cfg.CtlToken = "compact-admin"
	s.ensureWriterSelfEntry()
	observations, registered := s.adminMachineObservations()
	rows, _ := projectAdminMachines(observations, registered, nowFloat())
	sources := map[string]bool{}
	for _, o := range observations {
		sources[o.Source] = true
	}
	if !sources["registry"] || !sources["authenticated_membership"] {
		t.Skipf("the fixture has only %v", sources)
	}
	if len(rows) != 1 || rows[0]["identity_verified"] != true || rows[0]["status"] != "online" {
		t.Fatalf("the hub is listed %d times: %v", len(rows), rows)
	}
}

// One switched off machine must not hold the task list for its whole timeout.
func TestCompactTasksDoNotWaitForASwitchedOffMachine(t *testing.T) {
	s := New(Config{CtlToken: "compact-admin", ConfigDir: t.TempDir(), DefaultTimeout: 20 * time.Second})
	defer s.Close()
	s.mu.Lock()
	for _, name := range []string{"off-1", "off-2"} {
		seedMachineAgent(s, "shell:"+name, "id-"+name, "fp-"+name, nowFloat()-86400, true)
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r := httptest.NewRequest("GET", "/admin/api/jobs?view=compact&limit=1", nil).WithContext(ctx)
	r.Header.Set("Authorization", "Bearer compact-admin")
	w := httptest.NewRecorder()
	started := time.Now()
	s.Handler().ServeHTTP(w, r)
	if took := time.Since(started); w.Code != 200 || took > 3*time.Second || !strings.Contains(w.Body.String(), "tasks") {
		t.Fatalf("HTTP %d after %s: %.200s", w.Code, took, w.Body.String())
	}
}
