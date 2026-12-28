package hub

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMemberOfflineShellAsksTheWriterBeforeRunningHere(t *testing.T) {
	const bearer = "header.payload.signature"
	const body = `{"jsonrpc":"2.0","method":"initialize"}`
	for _, test := range []struct {
		name        string
		proof, want int
	}{
		{"writer cannot decide", http.StatusConflict, http.StatusNoContent},
		{"writer rejects the bearer", http.StatusForbidden, http.StatusUnauthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			var proofs atomic.Int32
			writer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != nodeBearerAdmissionPath {
					t.Errorf("unexpected writer path %s", r.URL.Path)
				}
				proofs.Add(1)
				w.WriteHeader(test.proof)
			}))
			defer writer.Close()
			s := New(Config{AuthMode: "reader", ConfigDir: t.TempDir(), AuthSourceID: "writer",
				ReaderOfflineSharedSigner: true, OAuthClientSecret: "fixture", PublicOrigin: "https://issuer.test"})
			defer s.Close()
			s.nodeIdentity = &nodeIdentity{WriterID: "writer", WriterURL: writer.URL}
			s.authState = authSnapshotState{WriterID: "writer", Generation: 1, Digest: "snapshot", ReadOnly: true}
			s.nodeBearerAdmissionClient = writer.Client()
			local := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got, _ := io.ReadAll(r.Body)
				if !offlineShellMCP(r) || string(got) != body {
					t.Error("fallback lost the restricted MCP guard or original body")
				}
				w.WriteHeader(http.StatusNoContent)
			})
			r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer "+bearer)
			w := httptest.NewRecorder()
			s.memberOfflineShellFallback(r, local)(w, r)
			if w.Code != test.want || proofs.Load() != 1 {
				t.Fatalf("HTTP %d, writer probes=%d", w.Code, proofs.Load())
			}
		})
	}
}
