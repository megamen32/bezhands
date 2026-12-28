package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// A leader built before the root door refuses the whole heartbeat over a key
// in executor_meta that it does not know, and skips fields it does not know.
// REMOVE_AFTER(1279): then all keys go in executor_meta.
func TestALeaderWithoutTheRootDoorTakesTheHeartbeat(t *testing.T) {
	knownBefore := []string{"build_version", "file_transfer_version", "file_stream_version", "filesystem_acl_version", "cores", "mem_mb",
		"git_commit", "os", "hostname", "backend", "mode", "default_user", "default_home", "default_cwd", "physical_machine_id"}
	writer := membershipWriterNode(t, "writer")
	answers, refused := []int{}, []string{}
	before := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/heartbeat") {
			raw, _ := io.ReadAll(r.Body)
			var beat map[string]any
			_ = json.Unmarshal(raw, &beat)
			if meta := mapValue(beat["executor_meta"]); len(meta) > 0 {
				for key := range meta {
					if !slices.Contains(knownBefore, key) {
						refused = append(refused, key)
					}
				}
			}
			delete(beat, "executor_meta_1279")
			raw, _ = json.Marshal(beat)
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
			answer := httptest.NewRecorder()
			writer.Handler().ServeHTTP(answer, r)
			answers = append(answers, answer.Code)
			w.WriteHeader(answer.Code)
			_, _ = w.Write(answer.Body.Bytes())
			return
		}
		writer.Handler().ServeHTTP(w, r)
	}))
	defer before.Close()
	writer.cfg.NodePublicURL = before.URL
	writer.ensureWriterSelfEntry()
	member, nodeID, key := membershipMemberNode(t, "peer", before.URL, "")
	ms := httptest.NewServer(member.Handler())
	defer ms.Close()
	join, _ := json.Marshal(nodeJoinRequest{NodeID: nodeID, NodeKey: key, Name: "shell:peer", Endpoints: []string{ms.URL}, Build: nodeJoinBuild{GitCommit: "test"}, LocalID: "peer-identity"})
	if joined := membershipHTTP(writer, http.MethodPost, "/admin/api/nodes/join", membershipIssueGrant(t, writer, "shell:peer"), join); joined.Code != http.StatusOK {
		t.Fatalf("join: %d %s", joined.Code, joined.Body)
	}
	member.mu.Lock()
	for name, value := range map[string]any{"build_version": float64(1279), "physical_machine_id": "p" + strings.Repeat("a", 64), rootDoorMeta: float64(1), rootRunsAsMeta: "root", rootChildrenMeta: "child"} {
		member.agents["shell:peer"].Meta[name] = value
	}
	member.mu.Unlock()
	client := &http.Client{Timeout: 5 * time.Second}
	member.membershipMemberTick(client, true)
	member.membershipMemberTick(client, true)
	if len(answers) == 0 || slices.ContainsFunc(answers, func(code int) bool { return code != http.StatusOK }) || len(refused) > 0 {
		t.Fatalf("the leader answers %v and refuses %v", answers, refused)
	}
	writer.membershipMu.Lock()
	stored := writer.membership.Nodes[nodeID].ExecutorMeta
	writer.membershipMu.Unlock()
	if intFromAny(stored["build_version"]) != 1279 || stored[rootDoorMeta] != nil {
		t.Fatalf("the leader keeps %v", stored)
	}
}
