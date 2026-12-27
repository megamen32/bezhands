package hub

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// After a restart a member no longer holds the tasks it issued: their answers
// live with its executor. Only the member can say so. The writer refuses every
// foreign task as "retry later", and the executor would retry forever.
func TestMemberAnswersForItsOwnForgottenTask(t *testing.T) {
	var forwarded atomic.Int32
	writer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		forwarded.Add(1)
		receiptUnavailable(w)
	}))
	defer writer.Close()
	member := New(Config{ConfigDir: filepath.Join(t.TempDir(), "member"), PollMaxTimeout: time.Second})
	defer member.Close()
	member.nodePeerClient = writer.Client()
	member.memberQuorumHubs.Set([]string{writer.URL})
	member.nodeIdentity = &nodeIdentity{NodeID: "mac", NodeKey: strings.Repeat("m", 32)}
	if err := member.RegisterLocalExecutor("mac", map[string]string{"server_id": "mac", "fingerprint": "unit", "public_key": "unit"}, strings.Repeat("w", 32)); err != nil {
		t.Fatal(err)
	}
	own, _ := member.newOwnerTaskID("mac")
	other, _ := member.newOwnerTaskID("writer")
	for _, tc := range []struct {
		name, id, path string
		status         int
		forwarded      int32
	}{
		{"own answer", own, "result", http.StatusNotFound, 0},
		{"own progress", own, "progress", http.StatusNotFound, 0},
		{"own acceptance", own, "accept", http.StatusNotFound, 0},
		{"answer of the writer's task", other, "result", http.StatusServiceUnavailable, 1},
		{"answer of a task without an owner", "t1_legacy", "result", http.StatusServiceUnavailable, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forwarded.Store(0)
			r := httptest.NewRequest(http.MethodPost, "/queue/mac/"+tc.path, strings.NewReader(`{"id":"`+tc.id+`","result":"kept"}`))
			r.Header.Set("Authorization", "Bearer "+strings.Repeat("w", 32))
			w := httptest.NewRecorder()
			member.Handler().ServeHTTP(w, r)
			if w.Code != tc.status || forwarded.Load() != tc.forwarded {
				t.Fatalf("HTTP %d, forwarded %d times: %s; want HTTP %d, %d", w.Code, forwarded.Load(), w.Body, tc.status, tc.forwarded)
			}
		})
	}
}
