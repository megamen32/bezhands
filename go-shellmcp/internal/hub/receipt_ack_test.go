package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResultNeedsPositiveHubAcknowledgement(t *testing.T) {
	for _, body := range []string{"", `{}`, `{"ok":false}`, "<html>gateway</html>"} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Write([]byte(body))
		}))
		client := New(s.URL, nil, "fixture", "", "")
		err := client.PostResult(context.Background(), "android", TaskResult{ID: "pending"})
		s.Close()
		if err == nil || !strings.Contains(err.Error(), "acknowledge") {
			t.Fatalf("unconfirmed receipt would be removed from outbox")
		}
	}
}

func TestScopedReceiptRequiresOwnerAndCompleteJobID(t *testing.T) {
	const id = "ot1.bm9kZS0x.job"
	// Exact-number preservation covers outboxes created by earlier versions.
	const data = "{\"id\":\"" + id + "\",\"result\":{\"n\":9007199254740993}}"
	var ack map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw struct{ Result struct{ N json.Number } }
		if r.URL.Query().Get("job_id") != id || json.NewDecoder(r.Body).Decode(&raw) != nil || raw.Result.N != "9007199254740993" {
			t.Error("receipt body/route changed")
		}
		_ = json.NewEncoder(w).Encode(ack)
	}))
	defer srv.Close()
	client := New(srv.URL, nil, "", "", "")
	for _, tc := range []struct {
		ack   map[string]any
		valid bool
	}{
		{map[string]any{"ok": true}, false},
		{map[string]any{"ok": true, "id": "job", "owner_id": "node-1"}, false},
		{map[string]any{"ok": true, "id": id, "owner_id": "another"}, false},
		{map[string]any{"ok": true, "id": id, "owner_id": "node-1"}, true},
	} {
		ack = tc.ack
		if _, err := client.PostResultJSON(context.Background(), "phone", id, []byte(data)); (err == nil) != tc.valid {
			t.Fatalf("unexpected acknowledgement %v", err)
		}
	}
}
