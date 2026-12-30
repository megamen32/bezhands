package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A machine that is refused its commands for a while would run them all at
// once as soon as the refusal ends.
func TestCommandIsNotQueuedForRefusedMachine(t *testing.T) {
	now := time.Now()
	s := New(Config{ConfigDir: t.TempDir(), Now: func() time.Time { return now }})
	defer s.Close()
	send := func() map[string]any {
		return s.callShellTool("shell:mac", "shell_exec", map[string]any{"cmd": "true"}, true, 0)
	}
	refuse := func() { s.memberTroubles.note("shell:mac", troubleQueue, "the machine is listed twice", 0, now) }
	refuse()
	if out := send(); out["job_id"] == nil {
		t.Fatalf("one refusal, as at a change of coordinator, stopped a command: %v", out)
	}
	now = now.Add(queueRefusedAfter)
	refuse()
	out := send()
	if out["job_id"] != nil || out["executed"] != false || out["retryable"] != true || !strings.Contains(firstString(mapValue(out["error"]), "message"), "listed twice") {
		t.Fatalf("the command waits for a machine that cannot take it: %v", out)
	}
	if len(s.shellQueues["mac"]) != 1 {
		t.Fatalf("queued: %v", s.shellQueues["mac"])
	}
	now = now.Add(queueRefusedFresh + time.Second)
	if out := send(); out["job_id"] == nil {
		t.Fatalf("an old refusal stops commands for a machine that is away: %v", out)
	}
	refuse()
	s.memberTroubles.clear("shell:mac", troubleQueue)
	if out := send(); out["job_id"] == nil {
		t.Fatalf("a machine that takes its commands again gets none: %v", out)
	}
}

func TestCommandDoesNotStartAfterItsOwnTimeout(t *testing.T) {
	s := New(Config{ConfigDir: t.TempDir()})
	defer s.Close()
	start := func(timeout int, background bool, wait float64) *shellJob {
		t.Helper()
		out := s.callShellTool("shell:mac", "shell_exec", map[string]any{"cmd": "true", "timeout": timeout}, background, time.Millisecond)
		job := s.shellJobs[firstString(out, "job_id")]
		if job == nil {
			t.Fatalf("no command: %v", out)
		}
		job.CreatedAt -= wait
		return job
	}
	late := start(5, false, minCommandWait+1)
	restarted := start(5, false, minCommandWait-5)
	long := start(600, false, minCommandWait+1)
	unlimited := start(0, false, 600)
	deferred := start(5, true, 600)
	s.mu.Lock()
	s.expireRequestsLocked()
	s.mu.Unlock()
	if late.Status != "cancelled" || firstString(mapValue(late.Error), "code") != "waited_too_long" || mapValue(late.Error)["executed"] != false {
		t.Fatalf("late: %s %v", late.Status, late.Error)
	}
	if text := firstString(s.detailedShellTask(late), "statusMessage"); !strings.HasPrefix(text, "not executed") {
		t.Fatalf("its author reads %q", text)
	}
	for name, job := range map[string]*shellJob{"after a restart": restarted, "long": long, "without a timeout": unlimited, "started on purpose": deferred} {
		if job.Status != "queued" {
			t.Errorf("%s: %s", name, job.Status)
		}
	}
	// The poll decides again, without waiting for the maintenance tick.
	restarted.CreatedAt -= 10
	s.shellQueues["mac"] = []string{restarted.ID, deferred.ID}
	w := httptest.NewRecorder()
	s.pollShellQueue(w, httptest.NewRequest(http.MethodGet, "/queue/mac?timeout=1&durable_accept=1&receipt_redaction=1&protected_output=1&sealed_output=1", nil), "mac")
	var envelope map[string]any
	if json.Unmarshal(w.Body.Bytes(), &envelope) != nil || envelope["id"] != deferred.ID || restarted.Status != "cancelled" {
		t.Fatalf("dispatched %v, the late one is %s", envelope["id"], restarted.Status)
	}
}

func pollShell(s *Server, name string) string {
	w := httptest.NewRecorder()
	s.pollShellQueue(w, httptest.NewRequest(http.MethodGet, "/queue/"+name+"?timeout=1&durable_accept=1&receipt_redaction=1&protected_output=1&sealed_output=1", nil), name)
	var envelope map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &envelope)
	return firstString(envelope, "id")
}

// The limit belongs to the command, not to the Hub process that took it. Only a
// command with a stored record outlives that process.
func TestLateCommandDoesNotStartAfterTheHubRestarts(t *testing.T) {
	dir := t.TempDir()
	s := New(Config{ConfigDir: dir})
	now := nowFloat()
	s.mu.Lock()
	owner, err := s.ensureTaskOwnerLocked()
	if err != nil {
		t.Fatal(err)
	}
	for id, job := range map[string]*shellJob{
		"late":      {CreatedAt: now, WaitLimit: 1}, // over while the Hub is away
		"fresh":     {CreatedAt: now - 1, WaitLimit: minCommandWait},
		"released":  {CreatedAt: now - 600, WaitLimit: minCommandWait, ReleasedAt: now}, // the owner allowed root a moment ago
		"unlimited": {CreatedAt: now - 600},
	} {
		job.ID, job.OwnerID, job.Server, job.ToolName, job.Status, job.Cmd = id, owner, "mac", "shell_exec", "queued", "true"
		s.shellJobs[id] = job
	}
	err = s.saveTaskStateLocked("late", "fresh", "released", "unlimited")
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	s = New(Config{ConfigDir: dir})
	defer s.Close()
	got := map[string]bool{}
	for id := pollShell(s, "mac"); id != ""; id = pollShell(s, "mac") {
		got[id] = true
	}
	if len(got) != 3 || got["late"] {
		t.Fatalf("dispatched %v", got)
	}
	if text := firstString(s.detailedShellTask(s.shellJobs["late"]), "statusMessage"); !strings.HasPrefix(text, "not executed") {
		t.Fatalf("its author reads %q", text)
	}
}

// A machine may take a command and go away before it can say so. It starts only
// after the Hub has confirmed the acceptance, so the answer decides.
func TestLateAcceptanceDoesNotStartTheCommand(t *testing.T) {
	for _, c := range []struct {
		wait              float64
		updated, terminal bool
	}{{1, false, false}, {600, false, true}, {1, true, false}, {600, true, true}} {
		s := New(Config{ConfigDir: t.TempDir()})
		s.mu.Lock()
		job := &shellJob{ID: "keyed" + historySuffix("mac"), ClientOperation: true, Server: "mac", Status: "queued", CreatedAt: nowFloat(), ToolName: "shell_exec", Cmd: "true", RequestKey: "key", WaitLimit: minCommandWait}
		s.shellJobs[job.ID], s.shellQueues["mac"] = job, []string{job.ID}
		s.mu.Unlock()
		if pollShell(s, "mac") != job.ID || job.Status != "queued" {
			t.Fatalf("not offered: %s", job.Status)
		}
		job.CreatedAt -= c.wait
		if c.updated { // the machine was updated with it and starts again
			job.drainOperation = "operation"
		}
		w := httptest.NewRecorder()
		s.queue(w, httptest.NewRequest(http.MethodPost, "/queue/mac/accept", strings.NewReader(`{"id":"`+job.ID+`"}`)))
		var ack map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &ack); err != nil || w.Code != http.StatusOK || ack["terminal"] != c.terminal {
			t.Errorf("%+v: %d %s", c, w.Code, w.Body.String())
		}
		if text := firstString(s.detailedShellTask(job), "statusMessage"); c.terminal && !strings.HasPrefix(text, "not executed") {
			t.Errorf("its author reads %q", text)
		}
		s.Close()
	}
}

type drainStageFixture struct{ staged []string }

func (*drainStageFixture) ActiveCallbacks() int { return 0 }
func (*drainStageFixture) OutboxPending() int   { return 0 }
func (d *drainStageFixture) StageLocalDrain(_, _ string, data []byte) error {
	var job struct{ ID string }
	err := json.Unmarshal(data, &job)
	d.staged = append(d.staged, job.ID)
	return err
}
func (*drainStageFixture) LocalDrainRoutes(func(string, string, string, []byte)) {}
func (*drainStageFixture) CancelLocalDrain(string) error                         { return nil }

func restoredFromUpdate(t *testing.T, job *shellJob) (after shellJob) {
	t.Helper()
	metadata, err := json.Marshal(historyRecord(job)["Metadata"])
	if err != nil || json.Unmarshal(metadata, &after) != nil {
		t.Fatal(err)
	}
	return after
}

// An update of the machine hands its queue to the executor, which runs it
// right after the restart.
func TestUpdateDoesNotRunLateCommands(t *testing.T) {
	s := New(Config{ConfigDir: t.TempDir()})
	defer s.Close()
	if err := s.RegisterLocalExecutor("mac", map[string]string{"server_id": "id", "public_key": "key", "fingerprint": "fp"}, strings.Repeat("t", 32)); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	owner, err := s.ensureTaskOwnerLocked()
	if err != nil {
		t.Fatal(err)
	}
	for id, age := range map[string]float64{"late": 600, "fresh": 1} {
		s.shellJobs[id] = &shellJob{ID: id, Server: "mac", Status: "queued", CreatedAt: nowFloat() - age, ToolName: "shell_exec", Cmd: "true", ReceiptTarget: "shell:mac",
			RequestKey: "key-" + id, ClientOperation: true, OwnerID: owner, WaitLimit: minCommandWait}
		s.shellQueues["mac"] = append(s.shellQueues["mac"], id)
	}
	s.mu.Unlock()
	executor := &drainStageFixture{}
	s.stageLocalDrain(executor)
	if after := restoredFromUpdate(t, s.shellJobs["fresh"]); after.WaitLimit != minCommandWait {
		t.Fatalf("the update forgot the limit: %v", after.WaitLimit)
	}
	if len(executor.staged) != 1 || executor.staged[0] != "fresh" || s.shellJobs["late"].Status != "cancelled" {
		t.Fatalf("handed over: %v, the late one is %s", executor.staged, s.shellJobs["late"].Status)
	}
}

func TestAdminCancelsAllWaitingCommandsOfOneMachine(t *testing.T) {
	s := New(Config{ConfigDir: t.TempDir(), CtlToken: "control"})
	defer s.Close()
	hub := s.Handler()
	ask := func(method, body string) (int, map[string]any) {
		r := httptest.NewRequest(method, "/admin/api/waiting?target=shell:mac", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer control")
		w := httptest.NewRecorder()
		hub.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	send := func(target string) string {
		return firstString(s.callShellTool(target, "shell_exec", map[string]any{"cmd": "true"}, true, 0), "job_id")
	}
	first, second, running, other := send("shell:mac"), send("shell:mac"), send("shell:mac"), send("shell:other")
	s.shellJobs[running].Status, s.shellJobs[running].StartedAt = "running", nowFloat()
	code, seen := ask(http.MethodGet, "")
	if code != http.StatusOK || seen["waiting"] != 2.0 {
		t.Fatalf("%d %v", code, seen)
	}
	time.Sleep(5 * time.Millisecond)
	later := send("shell:mac")
	at, _ := json.Marshal(seen["observed_at"])
	for _, body := range []string{`{}`, `{"confirm":true}`, `{"observed_at":` + string(at) + `}`} {
		if code, _ := ask(http.MethodPost, body); code != http.StatusBadRequest {
			t.Fatalf("%s: %d", body, code)
		}
	}
	code, out := ask(http.MethodPost, `{"confirm":true,"observed_at":`+string(at)+`}`)
	if code != http.StatusOK || out["cancelled"] != 2.0 {
		t.Fatalf("%d %v", code, out)
	}
	for id, want := range map[string]string{first: "cancelled", second: "cancelled", running: "running", later: "queued", other: "queued"} {
		if got := s.shellJobs[id].Status; got != want {
			t.Errorf("want %s, got %s", want, got)
		}
	}
	if len(s.shellControls["mac"]) != 0 {
		t.Error("the executor is told to stop a command that never started")
	}
	if text := firstString(s.detailedShellTask(s.shellJobs[first]), "statusMessage"); !strings.HasPrefix(text, "not executed") {
		t.Errorf("its author reads %q", text)
	}
	r := httptest.NewRequest(http.MethodPost, "/admin/api/waiting?target=shell:mac", strings.NewReader(`{"confirm":true,"observed_at":1}`))
	w := httptest.NewRecorder()
	hub.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("without a credential: %d", w.Code)
	}
}

// The task list promises the moment at which the command really leaves the queue.
func TestTaskListShowsTheShorterWait(t *testing.T) {
	s := New(Config{ConfigDir: t.TempDir()})
	defer s.Close()
	for timeout, wait := range map[int]float64{5: minCommandWait, 600: 600, 0: 10800} {
		out := s.callShellTool("shell:mac", "shell_exec", map[string]any{"cmd": "true", "timeout": timeout}, false, time.Millisecond)
		id := firstString(out, "job_id")
		row := s.compactRoutes(id)[id]
		if got := row.QueueExpiresAt - row.CreatedAt; row.QueueExpiresAt == 0 || got < wait-1 || got > wait+1 {
			t.Errorf("timeout %d: the list says %.0f s, the command waits %.0f s", timeout, got, wait)
		}
	}
}
