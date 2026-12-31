package floating

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func sealed(t *testing.T, secret string) Record {
	t.Helper()
	r, err := Record{Name: "phone", URL: "https://phone.example/mcp"}.Seal(map[string]string{"Authorization": "Bearer sample-token"}, secret)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestHeadersOpenOnlyWithTheirSecretNameAndAddress(t *testing.T) {
	r := sealed(t, "first")
	if raw, _ := json.Marshal(r); bytes.Contains(raw, []byte("sample-token")) {
		t.Fatal("the record shows the header")
	}
	for name, secrets := range map[string][]string{"current": {"first", ""}, "previous": {"second", "first"}} {
		if h, err := r.Headers(secrets...); err != nil || h["Authorization"] != "Bearer sample-token" {
			t.Fatalf("%s: %v %v", name, h, err)
		}
	}
	if _, err := r.Headers("second", ""); !errors.Is(err, ErrNoKey) {
		t.Fatal(err)
	}
	moved, renamed := r, r
	moved.URL, renamed.Name = "https://elsewhere.example/mcp", "other"
	for _, changed := range []Record{moved, renamed} {
		if _, err := changed.Headers("first"); err == nil {
			t.Fatal("headers follow a changed record")
		}
	}
}

func TestResealWaitsForEveryVoter(t *testing.T) {
	r, now := sealed(t, "first"), KeyPrint("second")
	if _, moved, err := r.Reseal("second", "first", []string{now, KeyPrint("first")}); moved || err != nil {
		t.Fatal("resealed while one voter holds only the old secret", err)
	}
	next, moved, err := r.Reseal("second", "first", []string{now, now})
	if !moved || err != nil {
		t.Fatal(moved, err)
	}
	if h, err := next.Headers("second"); err != nil || h["Authorization"] == "" {
		t.Fatal(h, err)
	}
	if _, again, _ := next.Reseal("second", "", nil); again {
		t.Fatal("resealed twice")
	}
}

func TestAddressThatMeansAnotherServerOnEveryHubIsRefused(t *testing.T) {
	for _, local := range []string{"http://127.0.0.1:8080/mcp", "http://localhost/mcp", "http://api.localhost/", "http://[::1]/mcp", "http://0.0.0.0:1/", "http://LOCALHOST./"} {
		if err := ValidAddress(local); !errors.Is(err, ErrLocal) {
			t.Errorf("%s: %v", local, err)
		}
	}
	for _, bad := range []string{"", "ftp://x.example/", "https://user:pw@x.example/", "https://x.example/#a", "/mcp"} {
		if ValidAddress(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, good := range []string{"https://x.example/mcp?key=a", "http://192.0.2.7:9000/mcp"} {
		if err := ValidAddress(good); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
}

func TestFormerAddressLeadsUntilItsDate(t *testing.T) {
	r := Record{Name: "phone", Former: []Former{{Target: "mcp:shell:a:Phone", Until: start}}}
	if !r.Leads("mcp:shell:a:Phone", start.Add(-time.Second)) || r.Leads("mcp:shell:a:Phone", start) || r.Leads("mcp:shell:a:Other", start.Add(-time.Second)) {
		t.Fatal("former address")
	}
}
