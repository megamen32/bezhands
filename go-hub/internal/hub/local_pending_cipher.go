package hub

import (
	"crypto/rand"
	"encoding/json"
	"errors"
)

// Local queues reuse the installed secret store's AES-GCM key. Domain and
// immutable task ID are authenticated; ciphertext cannot move between tasks.
func (s *Server) sealPendingValue(namespace, id string, plain []byte) (json.RawMessage, error) {
	if s.secretStore == nil || s.secretStoreErr != nil {
		return nil, errors.New("pending local cipher unavailable")
	}
	a := s.secretStore.cipher
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		Version    int    `json:"version"`
		Nonce      []byte `json:"nonce"`
		Ciphertext []byte `json:"ciphertext"`
	}{1, nonce, a.Seal(nil, nonce, plain, []byte("gptadmin/local-pending/v1/"+namespace+"/"+id))})
}

func (s *Server) openPendingValue(namespace, id string, sealed json.RawMessage) ([]byte, error) {
	if s.secretStore == nil || s.secretStoreErr != nil {
		return nil, errors.New("pending local cipher unavailable")
	}
	var e struct {
		Version    int    `json:"version"`
		Nonce      []byte `json:"nonce"`
		Ciphertext []byte `json:"ciphertext"`
	}
	a := s.secretStore.cipher
	if err := json.Unmarshal(sealed, &e); err != nil || e.Version != 1 || len(e.Nonce) != a.NonceSize() {
		return nil, errors.New("invalid pending envelope")
	}
	return a.Open(nil, e.Nonce, e.Ciphertext, []byte("gptadmin/local-pending/v1/"+namespace+"/"+id))
}

// Use the same candidate predicate to park durable work at the poll gate.
func pendingShellSnapshot(j *shellJob) bool {
	return j.Status == "queued" && j.StartedAt == 0 && j.DoneAt == 0 &&
		j.Revision > 0 && len(j.pendingSealed) > 0
}

func (s *Server) durablePendingShellLocked(j *shellJob) bool {
	if j.drainOperation != "" && j.Status == "queued" && j.StartedAt == 0 && j.DoneAt == 0 {
		return true
	}
	if j.Status != "queued" || j.StartedAt != 0 || j.DoneAt != 0 || j.Revision <= 0 {
		return false
	}
	state, err := s.readTaskRecords(j.ID)
	if err != nil {
		return false
	}
	p, ok := state.Shell[j.ID]
	if !ok || p.Revision != j.Revision || p.Status != "queued" || p.StartedAt != 0 || len(p.SealedPending) == 0 {
		return false
	}
	_, err = s.openPendingValue(pendingShellNamespace, j.ID, p.SealedPending)
	return err == nil
}
