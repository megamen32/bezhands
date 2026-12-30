package hub

import (
	"encoding/json"
	"testing"
)

// After a start two confirmations of the same rights may end one after the
// other. The second must not refuse a request whose votes are being counted. A
// change of rights in that time still does, even one that was taken back.
func TestSameRightsPublishedAgainKeepTheVote(t *testing.T) {
	for name, row := range map[string]struct {
		meanwhile func(*Server)
		refused   bool
	}{
		"nothing changed":       {func(s *Server) {}, false},
		"the same rights again": {func(s *Server) { s.publishAdmissionLocked() }, false},
		"newer rights":          {func(s *Server) { s.authState.Generation++; s.publishAdmissionLocked() }, true},
		"a change is under way": {func(s *Server) { s.markAuthPendingLocked() }, true},
		"a change was taken back": {func(s *Server) {
			s.markAuthPendingLocked()
			s.authState.Pending = false
			s.publishAdmissionLocked()
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			s, mesh := coordinatorMesh(t)
			s.ordered.admission = s.admissionState.Load
			if err := s.ordered.writable(); err != nil {
				t.Fatal(err)
			}
			mesh.answer = func(_ string, body json.RawMessage) []byte {
				s.mu.Lock()
				defer s.mu.Unlock()
				row.meanwhile(s)
				return nil
			}
			if err := s.ordered.writable(); (err != nil) != row.refused {
				t.Fatalf("refused %v, want %t", err, row.refused)
			}
		})
	}
}
