package hub_test

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/megamen32/gptadmin/go-hub/internal/hub"
	"github.com/megamen32/gptadmin/go-hub/internal/hub/controlstore"
	"os"
	"path/filepath"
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
	const site = "pool.example.test"
	ctx := context.Background()
	stores := map[string]*controlstore.OrderedLwwStore{}
	rows := map[string]hub.EntryRows{"one": nil, "two": nil, "three": nil}
	for id := range rows {
		store, err := controlstore.OpenOrderedLwwStore(filepath.Join(t.TempDir(), "rights"), id)
		if err != nil {
			t.Fatal(err)
		}
		stores[id] = store
	}
	read := func(id string) (d hub.EntryDecision) {
		r, ok, err := stores[id].Get(ctx, "entry-selection", site)
		if err != nil || ok && json.Unmarshal(r.Value, &d) != nil {
			t.Fatal("decision read", err)
		}
		return
	}
	leader := "one"
	var checked int64
	interrupted := errors.New("leader lost before removal")
	rejected := false
	tick := func(a, b bool, both bool) {
		now = now.Add(20 * time.Second)
		for id := range rows {
			rows[id] = rows[id].Record(now.Unix(), map[string]bool{ips[0]: a || !both && id != "one", ips[1]: b})
		}
		d := read(leader)
		var err error
		checked, err = hub.EntryTick(ctx, site, ips, now.Unix(), rows, d, checked, func(change string, next hub.EntryDecision) error {
			if next != d && d.Current != "" {
				healthy := hub.EntryRows(nil).Record(now.Unix(), map[string]bool{ips[0]: true, ips[1]: true})
				if healthy.Accept(change, site, ips, d, now.Unix()) {
					t.Fatal("healthy witness approved failure")
				}
				rejected = true
			}
			witness := "three"
			if !rows[witness].Accept(change, site, ips, read(witness), now.Unix()) {
				t.Fatal("missing independent confirmation", change)
			}
			if d != next {
				raw, _ := json.Marshal(next)
				r, e := stores[leader].Put(ctx, "entry-selection", site, raw, 0)
				if e != nil {
					return e
				}
				for id := range rows {
					if id != leader {
						if e = stores[id].Merge(ctx, []controlstore.ControlRecord{r}); e != nil {
							return e
						}
					}
				}
				d = next
			}
			if data, _ := os.ReadFile(pool); leader == "one" && string(data) == ips[0]+" "+ips[1] {
				return interrupted
			}
			return nil
		})
		if err == interrupted {
			delete(rows, leader)
			delete(stores, leader)
			leader = "two"
			if got := read(leader); got.Current != ips[1] || got.Moved != now.Unix() {
				t.Fatal("lost selection", got)
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
	check := func(i int) {
		data, _ := os.ReadFile(pool)
		if string(data) != ips[i] {
			t.Fatalf("%v got %s want %s", now, data, ips[i])
		}
	}
	tick(true, true, true)
	if _, err := os.Stat(filepath.Join(dir, "watch.lock")); !os.IsNotExist(err) {
		t.Fatal("watcher still requires a shared lock")
	}
	for range 4 {
		tick(false, true, false)
	}
	check(0)
	for range 3 {
		tick(false, true, true)
	}
	if leader != "two" || !rejected {
		t.Fatal("missing takeover or witness rejection")
	}
	tick(false, true, true)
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

func TestEntryTimeoutRequiresThreeFailures(t *testing.T) {
	rows := hub.EntryRows(nil)
	for i := range 1 {
		rows = rows.Record(int64(i*20+1), map[string]bool{"192.0.2.1": false, "192.0.2.2": true, "192.0.2.3": true})
	}
	called := false
	_, err := hub.EntryTick(context.Background(), "pool.example.test", []string{"192.0.2.1", "192.0.2.2", "192.0.2.3"}, 22, map[string]hub.EntryRows{"one": rows, "two": rows, "three": rows}, hub.EntryDecision{Current: "192.0.2.1"}, 0, func(string, hub.EntryDecision) error { called = true; return nil })
	if err != nil || called {
		t.Fatalf("one shared timeout must not move DNS: called=%v err=%v", called, err)
	}
}
