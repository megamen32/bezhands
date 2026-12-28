package hub_test

import (
	"context"
	"github.com/megamen32/gptadmin/go-hub/internal/hub"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestEntryWatch(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper")
	pool := filepath.Join(dir, "pool")
	for path, data := range map[string]string{pool: "192.0.2.1", helper: `#!/usr/bin/python3
import json,sys,pathlib
p=pathlib.Path(__file__).with_name('pool')
r=json.load(sys.stdin); a=p.read_text().split()
if r['action']=='read_a_pool': print(json.dumps(dict(ok=True,values=a)))
else:
 if r['action']=='append_a': a.append(r['value'])
 else: a.remove(r['value'])
 assert a
 with p.with_name('writes').open('a') as f: f.write(r['action']+' ')
 p.write_text(' '.join(a)); print(json.dumps(dict(ok=True,value=r['value'])))
`} {
		if err := os.WriteFile(path, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range map[string]string{"PROVIDER": "exec", "HELPER": helper, "ZONE": "example.test", "NAME": "pool.example.test", "CREDENTIALS_FILE": ""} {
		t.Setenv("GPTADMIN_FRP_DNS_"+k, v)
	}
	now := time.Unix(1800000000, 0)
	ips := []string{"192.0.2.1", "192.0.2.2"}
	tick := func(a, b bool, both bool) {
		now = now.Add(20 * time.Second)
		var wg sync.WaitGroup
		for _, id := range []string{"one", "two"} {
			if !both && id == "two" {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				err := hub.EntryTick(context.Background(), dir, "pool.example.test", ips, id, now, map[string]bool{ips[0]: a, ips[1]: b}, []string{"one", "two"}, func(string) error { return nil })
				if err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
	}
	check := func(i int) {
		data, _ := os.ReadFile(pool)
		if string(data) != ips[i] {
			t.Fatalf("%v got %s want %s", now, data, ips[i])
		}
	}
	tick(true, true, true)
	for range 4 {
		tick(false, true, false)
	}
	check(0)
	for range 3 {
		tick(false, true, true)
	}
	check(1)
	for range 4 {
		tick(false, false, true)
	}
	check(1)
	for i := range 36 {
		tick(i%2 == 0, true, true)
	}
	check(1)
	for range 90 {
		tick(true, true, true)
	}
	check(1)
	tick(true, true, true)
	check(0)
	data, _ := os.ReadFile(filepath.Join(dir, "writes"))
	if string(data) != "append_a remove_a append_a remove_a " {
		t.Fatal(string(data))
	}
}

func TestEntryTimeoutDoesNotMoveDNS(t *testing.T) {
	dir := t.TempDir()
	pool := filepath.Join(dir, "pool")
	helper := filepath.Join(dir, "helper")
	for path, data := range map[string]string{pool: "192.0.2.1", helper: `#!/usr/bin/python3
import json,sys,pathlib
p=pathlib.Path(__file__).with_name('pool'); r=json.load(sys.stdin); a=p.read_text().split()
if r['action']=='read_a_pool': print(json.dumps(dict(ok=True,values=a)))
else: print(json.dumps(dict(ok=True,value=r['value'])))
`} {
		if err := os.WriteFile(path, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range map[string]string{"PROVIDER": "exec", "HELPER": helper, "ZONE": "example.test", "NAME": "pool.example.test", "CREDENTIALS_FILE": ""} {
		t.Setenv("GPTADMIN_FRP_DNS_"+k, v)
	}
	for _, id := range []string{"one", "two", "three"} {
		if err := hub.EntryTick(context.Background(), dir, "pool.example.test", []string{"192.0.2.1", "192.0.2.2"}, id, time.Unix(1800000000, 0), map[string]bool{"192.0.2.1": false, "192.0.2.2": true}, []string{"one", "two", "three"}, func(string) error { t.Fatal("single timeout authorized DNS change"); return nil }); err != nil {
			t.Fatal(err)
		}
	}
}
