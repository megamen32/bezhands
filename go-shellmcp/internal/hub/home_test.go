package hub_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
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

func TestHomeFileReport(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "connection-home.pub"), 0700); err != nil {
		t.Fatal(err)
	}
	reported := false
	h := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var beat map[string]any
		if r.URL.Path != "/heartbeat" || json.NewDecoder(r.Body).Decode(&beat) != nil || beat["home_key_unreadable"] != true {
			t.Error("expected only a failure heartbeat")
			return
		}
		reported = true
		w.Write([]byte(`{}`))
	}))
	defer h.Close()
	c := hub.Client{HTTP: h.Client(), BaseURL: h.URL, Home: hub.OpenHome(dir)}
	if _, ok, err := c.PollQueue(t.Context(), hub.Beat{Name: "test"}, 0); err == nil || ok || !reported {
		t.Fatal("missing file report", err)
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
	client := hub.Client{Home: hub.OpenHome(dir)}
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
		client.HTTP, client.BaseURL = h.Client(), h.URL
		_, _, err := client.PollQueue(t.Context(), hub.Beat{Name: "test"}, 0)
		return err
	}
	path := filepath.Join(dir, "connection-home.pub")
	for _, setup := range []func() error{func() error { return nil }, func() error { return os.Mkdir(path, 0700) }} {
		if err := setup(); err != nil {
			t.Fatal(err)
		}
		if err := offer(a, "", false); err == nil || !strings.Contains(err.Error(), "connection-home.pub") {
			t.Fatalf("unsafe enrollment: %v", err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := offer(a, "", false); err != nil || hub.OpenHome(dir).Key() != a {
		t.Fatal(err)
	}
	if err := offer(b, "", true); err == nil || !strings.Contains(err.Error(), "shellmcp-go set-home-key "+b) || hub.OpenHome(dir).Key() != a {
		t.Fatal(err)
	}
	link := func(key ed25519.PrivateKey, to string) connectionrights.Transition {
		return connectionrights.Transition{From: connectionrights.EncodeKey(key.Public().(ed25519.PublicKey)), To: to, Signature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(connectionrights.RotationDomain+to)))}
	}
	c, third, _ := ed25519.GenerateKey(nil)
	d, fourth, _ := ed25519.GenerateKey(nil)
	proof, _ := json.Marshal([]connectionrights.Transition{link(signer, connectionrights.EncodeKey(c)), link(third, connectionrights.EncodeKey(d)), link(fourth, b)})
	if err := offer(b, string(proof), true); err != nil || hub.OpenHome(dir).Key() != b {
		t.Fatal(err)
	}
	if err := hub.SetHome(dir, a); err != nil || hub.OpenHome(dir).Key() != a {
		t.Fatal(err)
	}
}
