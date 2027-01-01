package bitwarden

import (
	"crypto/rand"
	"encoding/json"
	"testing"
)

func TestTargetFolder(t *testing.T) {
	a, b := Folder{ID: "a", Name: "Other"}, Folder{ID: "b", Name: "для агентов "}
	for name, tc := range map[string]struct {
		folders []Folder
		want    string
	}{
		"none":            {nil, ""},
		"the only one":    {[]Folder{a}, "a"},
		"by its name":     {[]Folder{a, b}, "b"},
		"nothing to pick": {[]Folder{a, {ID: "c"}}, ""},
	} {
		got, err := TargetFolder(tc.folders)
		if got.ID != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s: %q %v", name, got.ID, err)
		}
	}
}

// The checksum is the base64 text of SHA-256 over the address, as `printf %s
// https://shop.example | openssl dgst -sha256 -binary | base64` prints it.
func TestNewLoginBodyChecksItsAddress(t *testing.T) {
	key := legacyTestKey()
	raw, err := Vault{orgKeys: map[string]Key{"org": key}}.NewLoginBody(Folder{ID: "f", OrganizationID: "org"},
		NewLogin{Name: "Shop", Username: "boss", Password: "p", Hosts: []string{"shop.example"}}, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Cipher struct {
			Login struct {
				URIs []struct{ URI, URIChecksum string } `json:"uris"`
			} `json:"login"`
		} `json:"cipher"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || len(body.Cipher.Login.URIs) != 1 {
		t.Fatalf("%v %+v", err, body)
	}
	uri, err1 := Decrypt(key, body.Cipher.Login.URIs[0].URI)
	sum, err2 := Decrypt(key, body.Cipher.Login.URIs[0].URIChecksum)
	if err1 != nil || err2 != nil || string(uri) != "https://shop.example" || string(sum) != "9hek205zU9a0zFGAl3HDsJik0RBhjhRtip0A0tAkNPw=" {
		t.Errorf("%v %v %s %s", err1, err2, uri, sum)
	}
}

func TestIsAgentsFolder(t *testing.T) {
	for name, want := range map[string]bool{" для агентов ": true, AgentsFolder: true, "Другая": false, "": false} {
		if isAgentsFolder(name) != want {
			t.Errorf("isAgentsFolder(%q) = %v", name, !want)
		}
	}
}
