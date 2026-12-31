package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// manualNodes is the fleet shape: four candidates of one domain, the last one
// farthest from the lead. The fourth is the node that survives.
var manualNodes = []string{"first", "second", "third", "fourth"}

func manualRoster(t *testing.T, serial uint64, now int64, roles map[string][]string) verifiedRoster {
	t.Helper()
	rows := make([]map[string]any, 0, len(manualNodes))
	for i, name := range manualNodes {
		rows = append(rows, map[string]any{"name": name, "node_id": "id-" + name, "priority": i, "roles": roles[name], "addrs_hint": []string{name + ".test:4100"}})
	}
	raw := orderedJSON(map[string]any{"domain_id": "fleet", "format": "mesh-roster/2", "serial": serial, "issued_at": now - 60, "expires_at": now - 60 + 86400,
		"max_staleness": 86400, "revoked_nodes": []string{}, "nodes": rows, "relays": []map[string]string{{"url": "https://relay.test", "class": "own"}}})
	r, err := decodeVerifiedRoster(raw)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func allCandidates() map[string][]string {
	roles := make(map[string][]string, len(manualNodes))
	for _, name := range manualNodes {
		roles[name] = []string{"candidate"}
	}
	return roles
}

func onlyFourth() map[string][]string {
	roles := allCandidates()
	for _, name := range manualNodes[:3] {
		roles[name] = []string{"relay"}
	}
	return roles
}

func signedRows(t *testing.T, payload []byte) map[string]map[string]any {
	t.Helper()
	var roster struct {
		Serial uint64           `json:"serial"`
		Nodes  []map[string]any `json:"nodes"`
	}
	if err := json.Unmarshal(payload, &roster); err != nil {
		t.Fatal(err)
	}
	rows := make(map[string]map[string]any, len(roster.Nodes))
	for _, row := range roster.Nodes {
		rows[row["node_id"].(string)] = row
	}
	return rows
}

func TestManualLeaderKeepsSelfTheOnlyCandidate(t *testing.T) {
	now := time.Now().Unix()
	current := manualRoster(t, 33, now, allCandidates())
	plan, err := planManualLeader(current, verifiedRoster{}, "id-fourth", false, now)
	if err != nil {
		t.Fatal(err)
	}
	rows := signedRows(t, plan.Payload)
	if len(rows) != 4 || plan.Serial != 1033 || plan.Leader != "id-fourth" || len(plan.Demoted) != 3 {
		t.Fatalf("plan %+v keeps %d rows", plan, len(rows))
	}
	for id, row := range rows {
		roles := row["roles"].([]any)
		if id == "id-fourth" {
			if roles[0] != "candidate" || row["priority"] != float64(3) {
				t.Fatalf("the new leader changed: %v", row)
			}
			continue
		}
		if roles[0] != "relay" || len(roles) != 1 || row["name"] == "" || row["addrs_hint"] == nil || row["priority"] == nil {
			t.Fatalf("%s must stay listed as a plain relay: %v", id, row)
		}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(plan.Payload, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["relays"]) != `[{"class":"own","url":"https://relay.test"}]` || string(fields["revoked_nodes"]) != "[]" || string(fields["domain_id"]) != `"fleet"` {
		t.Fatalf("a signed field other than serial, time and roles changed: %s", plan.Payload)
	}
	var stamp struct {
		Issued  int64 `json:"issued_at"`
		Expires int64 `json:"expires_at"`
	}
	if json.Unmarshal(plan.Payload, &stamp) != nil || stamp.Issued != now || stamp.Expires != now+86400 {
		t.Fatalf("validity must start now and keep the length: %+v", stamp)
	}
	next, err := decodeVerifiedRoster(plan.Payload)
	if err != nil || len(next.members) != 1 || !next.members["id-fourth"] || !next.listed("id-second") {
		t.Fatalf("the next roster must vote with one node and list all four: %v %v", next.members, err)
	}
	if err := next.advances(current); err != nil {
		t.Fatalf("a node that held serial 33 refuses the takeover: %v", err)
	}
	if order := rosterOrder(current); order != "first (0), second (1), third (2), fourth (3)" {
		t.Fatalf("the plan lists the candidates by priority: %q", order)
	}
}

func TestManualLeaderRefusesWhatCannotLead(t *testing.T) {
	now := time.Now().Unix()
	for name, tc := range map[string]struct {
		roles   map[string][]string
		self    string
		restore bool
		serial  uint64
		saved   *verifiedRoster
		refusal string
	}{
		"already alone":      {onlyFourth(), "id-fourth", false, 33, nil, "уже единственный кандидат"},
		"relay cannot lead":  {map[string][]string{"first": {"candidate"}, "second": {"candidate"}, "third": {"candidate"}, "fourth": {"relay"}}, "id-fourth", false, 33, nil, "не кандидат"},
		"legacy roster":      {allCandidates(), "id-fourth", false, 0, nil, "mesh-roster/2"},
		"nothing to restore": {allCandidates(), "id-fourth", true, 33, nil, "возвращать нечего"},
		"other domain":       {allCandidates(), "id-fourth", true, 33, &verifiedRoster{Domain: "other", Serial: 3}, "другому домену"},
		"clock behind":       {allCandidates(), "id-fourth", false, 33, nil, "часы"},
	} {
		current := manualRoster(t, 33, now, tc.roles)
		current.Serial = tc.serial
		var saved verifiedRoster
		if tc.saved != nil {
			saved = *tc.saved
		}
		when := now
		if name == "clock behind" {
			when = now - 120
		}
		_, err := planManualLeader(current, saved, tc.self, tc.restore, when)
		if err == nil || !strings.Contains(err.Error(), tc.refusal) {
			t.Errorf("%s: got %v, want %q", name, err, tc.refusal)
		}
	}
}

func TestRestoreBringsTheCandidatesBackUnderThisNode(t *testing.T) {
	now := time.Now().Unix()
	saved := manualRoster(t, 33, now, allCandidates())
	// The lone leader renewed twice and listed one more relay since.
	current := manualRoster(t, 1035, now, onlyFourth())
	extra := orderedJSON(map[string]any{"name": "edge", "node_id": "id-edge", "priority": 9, "roles": []string{"relay"}})
	current.Nodes = append(current.Nodes, json.RawMessage(extra))
	current.nodes["id-edge"] = rosterNode{ID: "id-edge", Roles: []string{"relay"}}
	plan, err := planManualLeader(current, saved, "id-fourth", true, now)
	if err != nil {
		t.Fatal(err)
	}
	rows := signedRows(t, plan.Payload)
	if plan.Serial != 1036 || !plan.Restored || plan.Leader != "id-fourth" || len(rows) != 5 {
		t.Fatalf("plan %+v", plan)
	}
	// The saved candidates vote again, under this node: so the rights changed here reach them.
	for id, want := range map[string]float64{"id-fourth": 0, "id-first": 1, "id-second": 2, "id-third": 3, "id-edge": 10} {
		role := "candidate"
		if id == "id-edge" {
			role = "relay"
		}
		if row := rows[id]; row["priority"] != want || row["roles"].([]any)[0] != role {
			t.Fatalf("%s came back changed: %v, want priority %v and %s", id, row, want, role)
		}
	}
	transition, err := decodeVerifiedRoster(plan.Payload)
	if err != nil || len(transition.members) != 4 || transition.advances(current) != nil || !manualLeaderReturning(transition, saved) {
		t.Fatalf("the way back must vote with four under this node: %v %v", transition.members, err)
	}
	// The node signs the saved order itself; a repeated --restore meanwhile changes nothing.
	if _, err := planManualLeader(transition, saved, "id-fourth", true, now); !errors.Is(err, errManualLeaderReturning) {
		t.Fatalf("a restore during the way back was not refused: %v", err)
	}
	// A revocation signed during the takeover outranks the saved order.
	revoked := current
	revoked.Revoked = []string{"id-second"}
	revoked.Nodes = slices.DeleteFunc(slices.Clone(current.Nodes), func(row json.RawMessage) bool { return rosterRowID(row) == "id-second" })
	plan, err = planManualLeader(revoked, saved, "id-fourth", true, now)
	if rows = signedRows(t, mustPayload(t, plan, err)); rows["id-second"] != nil || len(rows) != 4 {
		t.Fatalf("a revoked node came back with the saved order: %v", rows)
	}
	// Once the node signed the saved order, only its file is left to remove.
	final, err := reissueRoster(transition, transition.Serial+1, restoreRows(transition, saved), now)
	if err != nil {
		t.Fatal(err)
	}
	back, err := decodeVerifiedRoster(final)
	if err != nil {
		t.Fatal(err)
	}
	if plan, err = planManualLeader(back, saved, "id-fourth", true, now); err != nil || plan.Payload != nil || !plan.Restored {
		t.Fatalf("a saved order that is installed already must need no signature: %+v %v", plan, err)
	}
}

func mustPayload(t *testing.T, plan manualLeaderPlan, err error) []byte {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return plan.Payload
}

func TestJudgedMembersNamesWhoCanStillVote(t *testing.T) {
	current := manualRoster(t, 33, time.Now().Unix(), allCandidates())
	view := meshRoleView{Candidates: map[string]json.RawMessage{
		"id-fourth": json.RawMessage(`{"status":"alive"}`),
		"id-first":  json.RawMessage(`{"status":"dead"}`),
		"id-second": json.RawMessage(`{"status":"alive","misses":1}`),
	}}
	alive, pending, dead := judgedMembers(current, "id-fourth", view)
	if len(alive) != 1 || alive[0] != "id-second" || len(pending) != 1 || pending[0] != "id-third" || len(dead) != 1 || dead[0] != "id-first" {
		t.Fatalf("alive %v pending %v dead %v", alive, pending, dead)
	}
	now := time.Now()
	if err := manualLeaderWait(now, now, current, "id-fourth", view); !errors.Is(err, errManualLeaderAlive) || !strings.Contains(err.Error(), "second") {
		t.Fatalf("a live candidate must stop the takeover by name: %v", err)
	}
	view.Candidates["id-second"] = json.RawMessage(`{"status":"dead"}`)
	if err := manualLeaderWait(now, now, current, "id-fourth", view); !errors.Is(err, errManualLeaderPending) || !strings.Contains(err.Error(), "third") {
		t.Fatalf("a candidate the observer did not judge yet must be waited for: %v", err)
	}
	if err := manualLeaderWait(now.Add(-2*time.Minute), now, current, "id-fourth", view); err == nil || !strings.Contains(err.Error(), "наблюдатель молчит") {
		t.Fatalf("a silent observer did not stop the command: %v", err)
	}
	view.Candidates["id-third"] = json.RawMessage(`{"status":"dead"}`)
	if err := manualLeaderWait(now, now, current, "id-fourth", view); err != nil {
		t.Fatalf("three dead candidates still block: %v", err)
	}
}

// The operator CLI is replaced by a double that signs nothing and verifies
// anything: the command's own decisions are under test, not the signature.
func fakeMeshRoster(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no shell for the mesh-roster double")
	}
	bin := filepath.Join(t.TempDir(), "mesh-roster")
	script := `#!/bin/sh
case "$1" in
  sign) printf '{"roster":%s,"signature":"test"}' "$(cat "$2")" ;;
  verify) sed -E 's/^\{"roster":(.*)\,"signature":"test"\}$/\1/' "$2" ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPTADMIN_MESH_ROSTER_BIN", bin)
	return bin
}

type manualStand struct {
	dir, roster, key, status string
}

func newManualStand(t *testing.T) manualStand {
	t.Helper()
	fakeMeshRoster(t)
	dir := t.TempDir()
	mesh := filepath.Join(dir, "ordered-mesh")
	if err := os.MkdirAll(mesh, 0700); err != nil {
		t.Fatal(err)
	}
	s := manualStand{dir: dir, roster: filepath.Join(mesh, "roster.json"), key: filepath.Join(mesh, "domain.key"), status: filepath.Join(mesh, "owner-status.json")}
	observer := orderedJSON(map[string]string{"domain_pubkey": "pin", "roster_file": s.roster, "roster_cache": filepath.Join(mesh, "cache.json")})
	if err := os.WriteFile(filepath.Join(mesh, "meshd.toml"), observer, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ordered.json"), orderedJSON(map[string]string{"node_id": "id-fourth", "observer_config": filepath.Join(mesh, "meshd.toml"), "status_file": s.status}), 0600); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s manualStand) temp(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(s.dir, "payload")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (s manualStand) sign(t *testing.T, payload []byte) []byte {
	t.Helper()
	signed, err := exec.Command(os.Getenv("GPTADMIN_MESH_ROSTER_BIN"), "sign", s.temp(t, payload), "--key", s.key).Output()
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func (s manualStand) view(t *testing.T, status map[string]string) {
	t.Helper()
	table := make(map[string]any, len(manualNodes))
	for _, name := range manualNodes {
		state := status[name]
		if state == "" {
			state = "dead"
		}
		table["id-"+name] = map[string]any{"status": state, "priority": 0, "misses": 3, "miss_limit": 3}
	}
	if err := os.WriteFile(s.status, orderedJSON(map[string]any{"alive_table": table, "roles": map[string]any{"coordinator": map[string]string{"owner_node_id": "id-first"}}}), 0600); err != nil {
		t.Fatal(err)
	}
}

func (s manualStand) installed(t *testing.T) verifiedRoster {
	t.Helper()
	raw, err := os.ReadFile(s.roster)
	if err != nil {
		t.Fatal(err)
	}
	return s.verified(t, raw)
}

func (s manualStand) verified(t *testing.T, raw []byte) verifiedRoster {
	t.Helper()
	r, err := rosterFiles{Pin: "pin", Path: s.roster, Cache: filepath.Join(s.dir, "ordered-mesh", "cache.json")}.verify(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestManualLeaderCommandTakesTheLeadAndComesBack(t *testing.T) {
	s := newManualStand(t)
	config := filepath.Join(s.dir, "ordered.json")
	now := time.Now().Unix()
	s.writeRoster(t, s.sign(t, manualRoster(t, 33, now, allCandidates()).payload))
	if err := os.WriteFile(s.key, []byte("key"), 0600); err != nil {
		t.Fatal(err)
	}
	s.view(t, map[string]string{"second": "alive"})
	var out bytes.Buffer
	asked := 0
	ask := func(string) bool { asked++; return asked > 1 }
	ctx := context.Background()

	// A server that still answers keeps the majority path: never take the lead over it.
	if err := ManualLeader(ctx, config, false, nil, &out); err == nil || !strings.Contains(err.Error(), "second") {
		t.Fatalf("took the lead over a live server: %v", err)
	}
	s.view(t, nil)
	// Without the signing key the command names the file to copy.
	if err := os.Remove(s.key); err != nil {
		t.Fatal(err)
	}
	if err := ManualLeader(ctx, config, false, nil, &out); err == nil || !strings.Contains(err.Error(), s.key) {
		t.Fatalf("ran without the signing key: %v", err)
	}
	if err := os.WriteFile(s.key, []byte("key"), 0600); err != nil {
		t.Fatal(err)
	}
	// A refusal at the prompt changes nothing.
	if err := ManualLeader(ctx, config, false, ask, &out); err != nil || asked != 1 {
		t.Fatalf("prompt: %v asked %d", err, asked)
	}
	if r := s.installed(t); r.Serial != 33 || len(r.members) != 4 {
		t.Fatalf("a declined prompt changed the roster: serial %d members %v", r.Serial, r.members)
	}
	if _, err := os.Stat(s.roster + manualLeaderSaved); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a declined prompt left a saved order: %v", err)
	}
	if !strings.Contains(out.String(), manualLeaderWayBack) || !strings.Contains(out.String(), "fourth — единственный кандидат") {
		t.Fatalf("the plan must show the change and the way back: %s", out.String())
	}
	out.Reset()
	if err := ManualLeader(ctx, config, false, func(string) bool { return true }, &out); err != nil {
		t.Fatal(err)
	}
	r := s.installed(t)
	if r.Serial != 1033 || len(r.members) != 1 || !r.members["id-fourth"] || len(r.nodes) != 4 {
		t.Fatalf("after the command: serial %d members %v nodes %d", r.Serial, r.members, len(r.nodes))
	}
	if text := out.String(); !strings.Contains(text, "Готово: serial 1033") || strings.Contains(text, "Отменено") {
		t.Fatalf("the owner is not told what changed: %s", text)
	}
	saved, err := os.ReadFile(s.roster + manualLeaderSaved)
	if err != nil || len(saved) == 0 {
		t.Fatalf("no saved order: %v", err)
	}
	// A second run neither asks nor replaces the saved order with the takeover itself.
	if err := ManualLeader(ctx, config, false, nil, &out); !errors.Is(err, errManualLeaderAlone) {
		t.Fatalf("a second takeover was not refused: %v", err)
	}
	if again, _ := os.ReadFile(s.roster + manualLeaderSaved); !bytes.Equal(again, saved) {
		t.Fatal("the saved order was overwritten by a repeated takeover")
	}
	// The leader renewed twice on its own; the saved order still returns under the next serial.
	payload := r.payload
	for range 2 {
		r, err := decodeVerifiedRoster(payload)
		if err != nil {
			t.Fatal(err)
		}
		if payload, err = reissueRoster(r, r.Serial+1, nil, time.Now().Unix()); err != nil {
			t.Fatal(err)
		}
	}
	s.writeRoster(t, s.sign(t, payload))
	out.Reset()
	if err := ManualLeader(ctx, config, true, nil, &out); err != nil {
		t.Fatal(err)
	}
	if r = s.installed(t); r.Serial != 1036 || len(r.members) != 4 || rosterOrder(r) != "fourth (0), first (1), second (2), third (3)" {
		t.Fatalf("after the restore: serial %d order %q", r.Serial, rosterOrder(r))
	}
	if text := out.String(); !strings.Contains(text, "Готово: serial 1036") || !strings.Contains(text, "first (0), second (1), third (2), fourth (3)") || !strings.Contains(text, "не на связи: first, second, third") {
		t.Fatalf("the restore must tell what the node does next and who is away: %s", text)
	}
	if again, _ := os.ReadFile(s.roster + manualLeaderSaved); !bytes.Equal(again, saved) {
		t.Fatal("the saved order must stay until the node signed it")
	}
	if err := ManualLeader(ctx, config, true, nil, &out); !errors.Is(err, errManualLeaderReturning) {
		t.Fatalf("a restore during the way back was not refused: %v", err)
	}
	// The node signed the saved order and stopped before it removed the file.
	if payload, err = reissueRoster(r, r.Serial+1, restoreRows(r, s.verified(t, saved)), time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	s.writeRoster(t, s.sign(t, payload))
	out.Reset()
	if err := ManualLeader(ctx, config, true, nil, &out); err != nil || !strings.Contains(out.String(), "уже возвращён") {
		t.Fatalf("a restore after the node finished: %v %s", err, out.String())
	}
	if _, err := os.Stat(s.roster + manualLeaderSaved); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the saved order must go once it is installed: %v", err)
	}
	if r = s.installed(t); r.Serial != 1037 || rosterOrder(r) != "first (0), second (1), third (2), fourth (3)" {
		t.Fatalf("after the way back: serial %d order %q", r.Serial, rosterOrder(r))
	}
	if err := ManualLeader(ctx, config, true, nil, &out); err == nil || !strings.Contains(err.Error(), "возвращать нечего") {
		t.Fatalf("a second restore was not refused: %v", err)
	}
}

// The node's own part leaves no file behind, also after a stop between
// signing and removing.
func TestNodeRemovesTheSavedOrderItSigned(t *testing.T) {
	s := newManualStand(t)
	now := time.Now().Unix()
	saved := manualRoster(t, 33, now, allCandidates())
	takeover := manualRoster(t, 1033, now, onlyFourth())
	back := manualRoster(t, 1034, now, allCandidates())
	s.writeRoster(t, s.sign(t, takeover.payload))
	if err := os.WriteFile(s.roster+manualLeaderSaved, s.sign(t, saved.payload), 0600); err != nil {
		t.Fatal(err)
	}
	node := &Server{ordered: &orderedControl{rosterFiles: rosterFiles{Pin: "pin", Path: s.roster, Cache: filepath.Join(s.dir, "ordered-mesh", "cache.json")}}}
	var way wayBack
	// While the takeover order stands, the node waits for --restore.
	if err := way.run(node, context.Background(), s.installed(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.roster + manualLeaderSaved); err != nil {
		t.Fatalf("the node acted before --restore: %v", err)
	}
	s.writeRoster(t, s.sign(t, back.payload))
	if err := way.run(node, context.Background(), s.installed(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.roster + manualLeaderSaved); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the saved order stays after the node signed it: %v", err)
	}
}

func (s manualStand) writeRoster(t *testing.T, signed []byte) {
	t.Helper()
	if err := os.WriteFile(s.roster, signed, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestManualLeaderRefusesAStaleObserver(t *testing.T) {
	s := newManualStand(t)
	config := filepath.Join(s.dir, "ordered.json")
	s.writeRoster(t, s.sign(t, manualRoster(t, 33, time.Now().Unix(), allCandidates()).payload))
	if err := os.WriteFile(s.key, []byte("key"), 0600); err != nil {
		t.Fatal(err)
	}
	s.view(t, nil)
	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(s.status, old, old); err != nil {
		t.Fatal(err)
	}
	err := ManualLeader(context.Background(), config, false, nil, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "наблюдатель") {
		t.Fatalf("a silent observer did not stop the command: %v", err)
	}
}

func TestManualLeaderConfigFileFindsTheLoneInstance(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GPTADMIN_CONFIG_DIR", "")
	manualLeaderInstances = filepath.Join(root, "gptadmin-node")
	if _, err := FindManualLeaderConfig(""); err == nil || !strings.Contains(err.Error(), "нет узла") {
		t.Fatalf("an empty root was accepted: %v", err)
	}
	first, second := filepath.Join(manualLeaderInstances, "one"), filepath.Join(manualLeaderInstances, "two")
	for _, dir := range []string{first, second} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(first, "ordered.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if file, err := FindManualLeaderConfig(""); err != nil || file != filepath.Join(first, "ordered.json") {
		t.Fatalf("the lone instance was not found: %s %v", file, err)
	}
	t.Setenv("GPTADMIN_CONFIG_DIR", second)
	if file, err := FindManualLeaderConfig(""); err != nil || file != filepath.Join(second, "ordered.json") {
		t.Fatalf("the configured instance was not used: %s %v", file, err)
	}
	t.Setenv("GPTADMIN_CONFIG_DIR", "")
	if err := os.WriteFile(filepath.Join(second, "ordered.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := FindManualLeaderConfig(""); err == nil || !strings.Contains(err.Error(), "--config-dir") || !strings.Contains(err.Error(), "one, two") {
		t.Fatalf("two instances must ask for a choice: %v", err)
	}
}

func TestReturningNodeAsksEveryMemberBeforeItLeads(t *testing.T) {
	mesh := &ingressMesh{coordinator: "b", roster: ingressRoster, observations: map[string]orderedObservation{"b": ingressWriter}}
	pulled := make(chan string, 8)
	release := make(chan struct{})
	mesh.answer = func(peer string, body json.RawMessage) []byte {
		if strings.Contains(string(body), rosterPullKey) {
			pulled <- peer
			<-release // the round is outstanding until the test lets the answers out
			return []byte("null")
		}
		return nil
	}
	// The member that just started leads in its own view, as a returning node
	// does on the order the others left behind.
	s := ingressServer(t, mesh, "b", 7)
	// The status view names no revocations; a verified roster lists them.
	var view map[string]any
	if err := json.Unmarshal(mesh.signedView(), &view); err != nil {
		t.Fatal(err)
	}
	view["revoked_nodes"] = []string{}
	r, err := decodeVerifiedRoster(orderedJSON(view))
	if err != nil {
		t.Fatal(err)
	}
	s.ordered.signedRoster = func() (verifiedRoster, error) { return r, nil }
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.ordered.settling.Store(true) // as the node does before it starts following
	go s.followRosterMesh(ctx)
	if _, _, reason := s.ordered.liveElection(context.Background()); reason != "roster_settle" {
		t.Fatalf("a node that just started led before it asked: %q", reason)
	}
	if err := s.ordered.confirmWrite(""); err == nil || !strings.Contains(err.Error(), "roster_settle") {
		t.Fatalf("a node that just started wrote before it asked: %v", err)
	}
	asked := map[string]bool{}
	for range ingressRoster[1:] {
		select {
		case peer := <-pulled:
			asked[peer] = true
		case <-time.After(5 * time.Second):
			t.Fatal("the first round did not ask every other member")
		}
	}
	if !asked["a"] || !asked["c"] {
		t.Fatalf("asked %v", asked)
	}
	// The answers are still held: every member was asked, none has answered.
	if s.ordered.settling.Load() == false {
		t.Fatal("the lead was released while the first round was still outstanding")
	}
	close(release)
	waitManual(t, "the lead after the first round", func() bool {
		_, writer, reason := s.ordered.liveElection(context.Background())
		return reason == "" && writer == "b"
	})
	// A member that follows another node's lead is never held back.
	reader := ingressServer(t, mesh, "c", 7)
	reader.ordered.signedRoster = func() (verifiedRoster, error) { return r, nil }
	reader.ordered.settling.Store(true)
	go reader.followRosterMesh(ctx)
	if _, writer, reason := reader.ordered.liveElection(context.Background()); reason != "" || writer != "b" {
		t.Fatalf("a returning member could not name its writer: %q", reason)
	}
}

// A right written as the only candidate gets its generation when someone asks
// for it. The saved candidates left with the rights before it and state those:
// they hold this node's rights only once they state the numbered one.
func TestWayBackCountsOnlyTheNumberedRight(t *testing.T) {
	holder, _, _, _ := bearerAdmissionNodes(t)
	mesh := &ingressMesh{coordinator: "b", roster: ingressRoster, observations: map[string]orderedObservation{}}
	holder.ordered = ingressServer(t, mesh, "b", 1).ordered
	holder.ordered.admission = holder.admissionState.Load
	// states makes both other members state the rights of state.
	states := func(state authSnapshotState) {
		for _, peer := range []string{"a", "c"} {
			mesh.observations[peer] = orderedObservation{Node: peer, Writer: "b", Generation: state.Generation, Digest: state.Digest, Receipts: state.ClientAccessDigest}
		}
	}
	holder.mu.Lock()
	before := holder.authState
	holder.mu.Unlock()
	states(before)
	holder.mu.Lock()
	holder.managedMCP["alone"] = managedMCPToken{ID: "alone", ClientID: "alone", TokenKind: "client", TokenDigest: sha256Hex([]byte("alone")), IssuedAt: time.Now().Unix()}
	err := holder.saveManagedMCPStateLocked() // saved; its generation comes when someone asks
	holder.publishAdmissionLocked()
	holder.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	members := verifiedRoster{members: map[string]bool{"a": true, "b": true, "c": true}}
	held, err := holder.manualLeaderShared(context.Background(), members)
	if err != nil || held != 1 {
		t.Fatalf("the rights from before the write counted as held: held=%d err=%v", held, err)
	}
	holder.mu.Lock()
	numbered := holder.authState
	holder.mu.Unlock()
	if numbered.Digest == before.Digest {
		t.Fatal("the right written alone was not numbered")
	}
	states(numbered)
	if held, err = holder.manualLeaderShared(context.Background(), members); err != nil || held != 3 {
		t.Fatalf("the members holding the numbered right were not counted: held=%d err=%v", held, err)
	}
}

func waitManual(t *testing.T, label string, ok func() bool) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for time.Now().Before(end) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(label)
}
