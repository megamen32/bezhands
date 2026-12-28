package hub_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/hub"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHomeNegotiation(t *testing.T) {
	var probe string
	h := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe = r.URL.Query().Get("home_key")
		w.Write([]byte(`{"runtime_settings":{}}`))
	}))
	defer h.Close()
	c := hub.Client{HTTP: h.Client(), BaseURL: h.URL, Home: hub.OpenHome(t.TempDir())}
	if _, _, err := c.PollQueue(t.Context(), hub.Beat{Name: "test"}, 0); err != nil {
		t.Fatal(err)
	}
	if probe != "learn" {
		t.Fatalf("no home negotiation: %q", probe)
	}
}

func TestHomeTrust(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "connection-home.pub"), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	first, signer, _ := ed25519.GenerateKey(nil)
	second, _, _ := ed25519.GenerateKey(nil)
	a, b := connectionrights.EncodeKey(first), connectionrights.EncodeKey(second)
	offer := func(key, proof string, wantCheck bool) error {
		h := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if (r.URL.Query().Get(connectionrights.Capability) == "1") != wantCheck {
				t.Error("wrong verification status")
			}
			w.Header().Set(connectionrights.HomeHeader, key)
			w.Header().Set(connectionrights.RotationHeader, proof)
			w.Write([]byte(`{"runtime_settings":{}}`))
		}))
		defer h.Close()
		c := hub.Client{HTTP: h.Client(), BaseURL: h.URL, Home: hub.OpenHome(dir)}
		_, _, err := c.PollQueue(t.Context(), hub.Beat{Name: "test"}, 0)
		return err
	}
	if err := offer(a, "", false); err != nil || hub.OpenHome(dir).Key() != a {
		t.Fatal(err)
	}
	if err := offer(b, "", true); err == nil || !strings.Contains(err.Error(), "shellmcp-go set-home-key "+b) || hub.OpenHome(dir).Key() != a {
		t.Fatal(err)
	}
	sig := ed25519.Sign(signer, []byte(connectionrights.RotationDomain+b))
	if err := offer(b, base64.RawURLEncoding.EncodeToString(sig), true); err != nil || hub.OpenHome(dir).Key() != b {
		t.Fatal(err)
	}
	if err := hub.SetHome(dir, a); err != nil || hub.OpenHome(dir).Key() != a {
		t.Fatal(err)
	}
}
