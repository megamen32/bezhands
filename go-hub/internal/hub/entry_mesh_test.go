package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/controlstore"
)

type entryTestConn struct {
	net.Conn
	input  *bytes.Reader
	output bytes.Buffer
}

func (c *entryTestConn) Read(p []byte) (int, error)  { return c.input.Read(p) }
func (c *entryTestConn) Write(p []byte) (int, error) { return c.output.Write(p) }
func (c *entryTestConn) Close() error                { return nil }

func TestEntryMeshWitness(t *testing.T) {
	ctx := context.Background()
	ips := []string{"192.0.2.1", "192.0.2.2"}
	const site = "pool.example.test"
	peer := ingressServer(t, &ingressMesh{coordinator: "b", roster: ingressRoster}, "a", 7)
	store, err := controlstore.OpenOrderedLwwStore(filepath.Join(t.TempDir(), "rights"), "a")
	if err != nil {
		t.Fatal(err)
	}
	peer.ordered.OrderedLwwStore = store
	w := &entryWatch{Site: site, Addresses: ips}
	peer.ordered.entry = w
	mesh := &ingressMesh{coordinator: "b", roster: ingressRoster, dead: map[string]bool{"c": true}}
	mesh.answer = func(id string, body json.RawMessage) []byte {
		if id != "a" {
			return nil
		}
		conn := &entryTestConn{input: bytes.NewReader(orderedJSON(map[string]any{"peer": "b", "body": body}))}
		peer.handleOrderedMesh(conn)
		return conn.output.Bytes()
	}
	leader := ingressServer(t, mesh, "b", 7)
	leader.ordered.admission = leader.admissionState.Load
	now := time.Now().Unix()
	change := "entry:" + string(orderedJSON(entryVote{site, ips[0], "select", ips[1], ips, EntryDecision{}, EntryDecision{ips[1], now}}))
	for _, healthy := range []bool{true, false} {
		var rows EntryRows
		for i := 2; i >= 0; i-- {
			rows = rows.Record(now-int64(i*20), map[string]bool{ips[0]: healthy, ips[1]: true}, nil)
		}
		w.local.Store(&rows)
		raw, err := leader.ordered.sendMesh(ctx, "a", "ordered-entry-v1")
		var got entrySnapshot
		if err != nil || json.Unmarshal(raw, &got) != nil || got.Node != "a" || len(got.Rows[ips[0]].Results) != 3 {
			t.Fatal("mesh history", err, string(raw))
		}
		if err = leader.ordered.confirmWriteContext(ctx, change); (err != nil) != healthy {
			t.Fatalf("healthy=%t: %v", healthy, err)
		}
	}
}
