package hub_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/megamen32/gptadmin/go-hub/internal/hub"
)

func TestFRPDNSChange(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper")
	const script = `#!/usr/bin/python3
import json,sys,pathlib
root=pathlib.Path(__file__).parent
p=root/'pool'
r=json.load(sys.stdin)
assert r['name']=='pool.example.test'
values=p.read_text().split()
if r['action']=='read_a_pool':
    print(json.dumps(dict(ok=True,values=values)))
else:
    with (root/'writes').open('a') as f: f.write('x')
    if r['action']=='remove_a': values.remove(r['value'])
    elif r['action']=='append_a': values.append(r['value'])
    else: sys.exit(1)
    p.write_text(' '.join(values))
    if (root/'fail').exists(): p.unlink(); print(json.dumps(dict(ok=True,value=r['value'])))
    else: sys.exit(2)
`
	for name, data := range map[string]string{"helper": script, "pool": "192.0.2.1 192.0.2.2"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range map[string]string{"PROVIDER": "exec", "HELPER": helper, "ZONE": "example.test", "NAME": "pool.example.test", "CREDENTIALS_FILE": ""} {
		t.Setenv("GPTADMIN_FRP_DNS_"+k, v)
	}
	change := func(action, ip string) string {
		state, err := hub.ChangeFRPDNS(context.Background(), action, ip)
		if err != nil {
			return err.Error()
		}
		return state
	}
	const a, b = "192.0.2.1", "192.0.2.2"
	results := make(chan string, 2)
	for _, ip := range []string{a, b} {
		go func() { results <- change("remove_a", ip) }()
	}
	got := map[string]bool{}
	for range 2 {
		got[<-results] = true
	}
	if !got["done"] || !got["last_address"] {
		t.Fatal(got)
	}
	pool, _ := os.ReadFile(filepath.Join(dir, "pool"))
	removed := a
	if string(pool) == a {
		removed = b
	} else if string(pool) != b {
		t.Fatal(string(pool))
	}
	for _, tc := range [][2]string{{"remove_a", "already"}, {"append_a", "done"}, {"append_a", "already"}} {
		if s := change(tc[0], removed); s != tc[1] {
			t.Fatal(tc, s)
		}
	}
	if writes, _ := os.ReadFile(filepath.Join(dir, "writes")); string(writes) != "xx" {
		t.Fatal(string(writes))
	}
	if err := os.WriteFile(filepath.Join(dir, "fail"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if s := change("remove_a", removed); s != "unknown" {
		t.Fatal(s)
	}
}
