package hub

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	retiredMeshRelay     = "https://vusa.bezrabotnyi.com:7443"
	retiredMeshRelayTOML = `relay_policy = [{ url = "` + retiredMeshRelay + `" }]`
	ownMeshRelayTOML     = `relay_policy = [{ url = "` + ownRelayURL + `" }]`
)

func assertOwnRelayFirst(t *testing.T, daemon, node []byte) {
	t.Helper()
	if !strings.Contains(string(daemon), ownMeshRelayTOML+"\n") {
		t.Fatalf("meshd.toml does not put the own relay first:\n%s", daemon)
	}
	var config struct {
		Relays []struct {
			URL string `json:"url"`
		} `json:"relay_policy"`
	}
	if json.Unmarshal(node, &config) != nil || len(config.Relays) != 1 || config.Relays[0].URL != ownRelayURL {
		t.Fatalf("mesh-node.json does not put the own relay first: %s", node)
	}
}

// A fresh node and a node set up before the own relay existed both carry the
// own relay in the two configs the daemons read. The files are read back from
// disk, and a second pass leaves them as they are.
func TestNodeCarriesTheOwnRelay(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	roster := filepath.Join(bin, "mesh-roster")
	script := "#!/bin/sh\n# keygen prints the node id; publish leaves the domain pin beside the roster.\n" +
		"case \"$1\" in\n" +
		"  keygen) : > \"$3\"; echo aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa ;;\n" +
		"  publish) echo bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb > \"$2/domain.key.pub\" ;;\n" +
		"esac\n"
	if err := os.WriteFile(roster, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "meshd"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPTADMIN_MESH_ROSTER_BIN", roster)
	t.Setenv("GPTADMIN_MESHD_BIN", filepath.Join(bin, "meshd"))
	t.Setenv("GPTADMIN_ORDERED_INVITATION", "")
	t.Setenv("GPTADMIN_ORDERED_PEERS_JSON", "")
	cfg := FromEnv()
	cfg.ConfigDir = root
	cfg.OrderedConfigFile = filepath.Join(root, "ordered.json")
	booted, err := (&Server{cfg: cfg}).bootstrapOrdered(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	assertOwnRelayFirst(t, readFile(t, booted.ObserverConfig), readFile(t, booted.NodeConfig))

	for name, daemon := range map[string]string{
		"public relays alone": "use_n0_public_relays = true\n",
		"the retired relay":   retiredMeshRelayTOML + "\n",
	} {
		dir := t.TempDir()
		old := orderedConfig{
			ObserverConfig: filepath.Join(dir, "meshd.toml"),
			NodeConfig:     filepath.Join(dir, "mesh-node.json"),
		}
		if err := os.WriteFile(old.ObserverConfig, []byte("socket_path = \"x\"\n"+daemon+"\n[services]\ngptadmin-control = \"y\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(old.NodeConfig, []byte(`{"key_path":"k","use_n0_public_relays":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := useOwnRelay(old); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		daemonFile, nodeFile := readFile(t, old.ObserverConfig), readFile(t, old.NodeConfig)
		assertOwnRelayFirst(t, daemonFile, nodeFile)
		if err := useOwnRelay(old); err != nil {
			t.Fatalf("%s: second pass: %v", name, err)
		}
		if string(readFile(t, old.ObserverConfig)) != string(daemonFile) || string(readFile(t, old.NodeConfig)) != string(nodeFile) {
			t.Fatalf("%s: a second pass rewrote the configs", name)
		}
	}
}

func TestRelayPolicyOfMeshDToml(t *testing.T) {
	public := "socket_path = \"x\"\nuse_n0_public_relays = true\n\n[services]\ngptadmin-control = \"y\"\n"
	own := "socket_path = \"x\"\nuse_n0_public_relays = true\n\n" + ownMeshRelayTOML + "\n[services]\ngptadmin-control = \"y\"\n"
	custom := `relay_policy = [{ url = "https://relay.example:7443" }]` + "\nuse_n0_public_relays = true\n[services]\n"
	// Own first and another relay after it is still the own relay first.
	withSecond := strings.Replace(own, ownRelayURL+`" }]`, ownRelayURL+`" }, { url = "https://relay.example:7443" }]`, 1)
	for _, tc := range []struct{ name, config, want string }{
		{"public relays alone", public, own},
		{"the retired relay", strings.Replace(own, ownMeshRelayTOML, retiredMeshRelayTOML, 1), own},
		{"already own", own, own},
		{"own among others", withSecond, withSecond},
		{"another relay of the operator", custom, custom},
		{"public relays off: roster relays or direct only", "use_n0_public_relays = false\n[services]\n", "use_n0_public_relays = false\n[services]\n"},
		{"no trailing newline", "use_n0_public_relays = true", "use_n0_public_relays = true\n" + ownMeshRelayTOML + "\n"},
	} {
		got, changed := withRelayPolicy([]byte(tc.config))
		if string(got) != tc.want || changed != (tc.config != tc.want) {
			t.Errorf("%s: changed=%v\n got: %q\nwant: %q", tc.name, changed, got, tc.want)
		}
	}
}

func TestRelayPolicyOfMeshNodeConfig(t *testing.T) {
	own := `{"key_path":"k","relay_policy":[{"url":"` + ownRelayURL + `"}],"use_n0_public_relays":true}`
	custom := `{"key_path":"k","relay_policy":[{"url":"https://relay.example:7443"}],"use_n0_public_relays":true}`
	for _, tc := range []struct{ name, config, want string }{
		{"public relays alone", `{"key_path":"k","use_n0_public_relays":true}`, own},
		{"the retired relay", `{"key_path":"k","relay_policy":[{"url":"` + retiredMeshRelay + `"}],"use_n0_public_relays":true}`, own},
		{"already own", own, own},
		{"another relay of the operator", custom, custom},
		{"public relays off", `{"key_path":"k","use_n0_public_relays":false}`, `{"key_path":"k","use_n0_public_relays":false}`},
		{"not JSON", `{`, `{`},
	} {
		got, changed := withRelayPolicyJSON([]byte(tc.config))
		if string(got) != tc.want || changed != (tc.config != tc.want) {
			t.Errorf("%s: changed=%v\n got: %s\nwant: %s", tc.name, changed, got, tc.want)
		}
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
