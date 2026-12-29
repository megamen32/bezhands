package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/controlstore"
	"github.com/megamen32/gptadmin/go-hub/internal/hub/floating"
	"github.com/megamen32/gptadmin/go-shellmcp/remotemcp"
)

// A floating MCP server is reached over HTTP and belongs to no machine. Its
// record is shared by the network, the leading Hub calls it, and any voting Hub
// can take over. docs/FLOATING_MCP.md describes the rules.
const (
	floatingDomain     = "floating_mcp"
	floatingClaimsFile = "floating-claims.json"
	floatingKind       = "floating_mcp"

	floatingClaimsBytes = 32 << 20
)

type floatingServers struct {
	records atomic.Pointer[map[string]floating.Record]
	claims  *floating.Claims
	runs    *floating.Runs
	pool    *remotemcp.Pool
	path    string // the file with the claims
	keeping sync.Mutex
	ctx     context.Context
	stop    context.CancelFunc

	mu     sync.Mutex
	health map[string]floatingHealth
}

// floatingHealth is what this Hub saw last; it is never shared or stored.
type floatingHealth struct {
	At       time.Time
	Node     string
	Problem  string
	ReadOnly map[string]bool // tools that the server marks as changing nothing
}

// keptClaims is the file with the claims of this Hub. Running stays in it until
// an orderly stop, so after a crash the next start knows that some may miss.
type keptClaims struct {
	Running bool             `json:"running"`
	Claims  []floating.Entry `json:"claims,omitempty"`
}

func (s *Server) startFloating(ctx context.Context) error {
	path := filepath.Join(s.cfg.ConfigDir, floatingClaimsFile)
	kept, orderly, err := takeKeptClaims(path)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	s.floating = &floatingServers{claims: floating.NewClaims(kept, orderly, s.now()), runs: floating.NewRuns(s.now),
		pool: remotemcp.New(nil), path: path, ctx: ctx, stop: stop, health: map[string]floatingHealth{}}
	s.loadFloating()
	go s.keepFloatingSealed(ctx)
	return nil
}

// takeKeptClaims reads the claims of the last run and marks the file as in use.
// A Hub that never ran floating servers has promised nothing.
func takeKeptClaims(path string) (kept []floating.Entry, orderly bool, err error) {
	var file keptClaims
	raw, err := os.ReadFile(path)
	orderly = errors.Is(err, fs.ErrNotExist) || err == nil && json.Unmarshal(raw, &file) == nil && !file.Running
	return file.Claims, orderly, writeAccessStateJSON(path, keptClaims{Running: true, Claims: file.Claims}, floatingClaimsBytes)
}

func (s *Server) stopFloating() {
	f := s.floating
	if f == nil {
		return
	}
	f.stop()
	f.pool.Close()
	if kept, orderly := f.claims.Close(s.now()); orderly {
		if err := writeAccessStateJSON(f.path, keptClaims{Claims: kept}, floatingClaimsBytes); err != nil {
			log.Printf("floating MCP claims were not kept: %v", err)
		}
	}
}

// keepClaims writes the claims down for a Hub that no majority remembers for.
func (f *floatingServers) keepClaims(now time.Time) error {
	f.keeping.Lock()
	defer f.keeping.Unlock()
	return writeAccessStateJSON(f.path, keptClaims{Running: true, Claims: f.claims.Kept(now)}, floatingClaimsBytes)
}

// loadFloating reads the shared records after every change of them.
func (s *Server) loadFloating() {
	if s.floating == nil {
		return
	}
	records := floatingRecords(s.ordered.Records(floatingDomain))
	s.floating.records.Store(&records)
}

func floatingRecords(shared []controlstore.ControlRecord) map[string]floating.Record {
	records := map[string]floating.Record{}
	for _, row := range shared {
		var r floating.Record
		if row.Deleted || json.Unmarshal(row.Value, &r) != nil || r.Name != row.Key {
			continue
		}
		records[r.Name] = r
	}
	return records
}

func (s *Server) floatingAll() map[string]floating.Record {
	if s.floating == nil {
		return nil
	}
	return *s.floating.records.Load()
}

func (s *Server) floatingRecord(target string) (floating.Record, bool) {
	name, ok := strings.CutPrefix(target, floating.Target)
	if !ok {
		return floating.Record{}, false
	}
	r, ok := s.floatingAll()[name]
	return r, ok
}

func (s *Server) floatingAgents() []Agent {
	records := s.floatingAll()
	agents := make([]Agent, 0, len(records))
	for _, r := range records {
		title := r.Title
		if title == "" {
			title = r.Name
		}
		meta := map[string]any{"enabled": true, "approved": true, "belongs_to": "network", "public_mcp_slug": "net-" + r.Name, "revision": r.Revision()}
		if r.Owner != "" {
			meta["owner_profile_id"] = r.Owner
		}
		if health := s.floating.seen(r.Name); !health.At.IsZero() {
			row := map[string]any{"at": health.At.UTC().Format(time.RFC3339), "node": health.Node, "state": "ready"}
			if health.Problem != "" {
				row["state"], row["problem"] = "failed", health.Problem
			}
			meta["last_call"] = row
		}
		agents = append(agents, Agent{AgentID: r.Target(), Name: title, Kind: floatingKind, Transport: "streamable-http", Status: "online",
			Capabilities: []string{"tools/list", "tools/call"}, Meta: meta})
	}
	sort.Slice(agents, func(i, j int) bool { return agents[i].AgentID < agents[j].AgentID })
	return agents
}

// floatingFormer finds where an address of a moved server leads now.
func (s *Server) floatingFormer(target string) (string, bool) {
	for _, r := range s.floatingAll() {
		if r.Leads(target, s.now()) {
			log.Printf("floating MCP reached by a former address former=%s now=%s", target, r.Target())
			return r.Target(), true
		}
	}
	return "", false
}

// floatingBySlug keeps the web address of a moved server working as well.
func (s *Server) floatingBySlug(slug string) (Agent, bool) {
	for _, agent := range s.floatingAgents() {
		record, _ := s.floatingRecord(agent.AgentID)
		for _, former := range record.Former {
			host, ref := machineChild(former.Target)
			names := []string{agentSlug(former.Target), agentSlug("shell:"+host) + "-" + agentSlug(ref), agentSlug(ref)}
			if slices.Contains(names, slug) {
				if _, leads := s.floatingFormer(former.Target); leads {
					return agent, true
				}
			}
		}
	}
	return Agent{}, false
}

func (f *floatingServers) seen(name string) floatingHealth {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.health[name]
}

func (f *floatingServers) saw(name string, now time.Time, node, problem string, readOnly map[string]bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h := f.health[name]
	h.At, h.Node, h.Problem = now, node, problem
	if readOnly != nil {
		h.ReadOnly = readOnly
	}
	f.health[name] = h
}

// storeFloating writes one record for the whole network, or removes it.
func (s *Server) storeFloating(name string, r *floating.Record) error {
	record := controlstore.Record{Deleted: r == nil}
	if r != nil {
		record.Value = orderedJSON(r)
	}
	err := commitOrderedChanges(s.ordered, []controlstore.Mutation{{Namespace: floatingDomain, Key: name, Record: record}})
	if err == nil {
		s.loadFloating()
	}
	return err
}
