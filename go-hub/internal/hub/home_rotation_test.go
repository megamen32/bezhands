package hub

import (
	"crypto/ed25519"
	"encoding/base64"
	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestHomeRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private")
	old, _ := connectionrights.SigningKey("first")
	next, _ := connectionrights.SigningKey("second")
	if proof, err := homeRotation(path, old); err != nil || proof != "" {
		t.Fatal(err)
	}
	key := connectionrights.EncodeKey(next.Public().(ed25519.PublicKey))
	for range 2 {
		proof, err := homeRotation(path, next)
		if err != nil {
			t.Fatal(err)
		}
		sig, err := base64.RawURLEncoding.DecodeString(proof)
		if err != nil || !ed25519.Verify(old.Public().(ed25519.PublicKey), []byte(connectionrights.RotationDomain+key), sig) {
			t.Fatal("lost transition")
		}
	}
	s := &Server{}
	s.connectionRights.bundle = connectionRightsBundle{Key: key, Records: []connectionrights.Record{{}}}
	for _, q := range []string{"", "?home_key=learn", "?home_key=" + key} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/queue/test"+q, nil)
		if s.offerHomeKey(w, r) != (q == "?home_key=learn") {
			t.Fatal(q)
		}
	}
}
