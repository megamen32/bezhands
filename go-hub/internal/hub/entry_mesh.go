package hub

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"github.com/pelletier/go-toml/v2"
)

type entryWatch struct {
	Site, Listen, Service string
	local                 atomic.Pointer[EntryRows]
	checked               int64
	Nodes, Addresses      []string
}

// Build a separate daemon config without changing the original on failure.
func prepareEntryWatch(cfg *orderedConfig, path string) (*entryWatch, error) {
	if cfg.ObserverConfig == "" || cfg.MeshSocket == "" {
		return nil, errors.New("requires managed meshd and its control socket")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("configuration file is missing")
		}
		return nil, err
	}
	base, err := os.ReadFile(cfg.ObserverConfig)
	if err != nil {
		return nil, err
	}
	w, combined, err := entryWatchConfig(base, data)
	if err != nil {
		return nil, err
	}
	generated := cfg.ObserverConfig + ".entries.toml"
	if err := writeSecretFileAtomic(generated, combined); err != nil {
		return nil, err
	}
	cfg.ObserverConfig = generated
	return w, nil
}

func entryWatchPath(dir, legacy string) string {
	// REMOVE_AFTER(1280): installations can keep the explicit path through
	// the 1279 upgrade; use entry-watch.json in the Node config directory next.
	if legacy != "" {
		return legacy
	}
	return filepath.Join(dir, "entry-watch.json")
}

func entryWatchConfig(base, data []byte) (*entryWatch, []byte, error) {
	var w entryWatch
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, nil, err
	}
	if w.Site == "" || (len(w.Nodes) == 0) != (w.Listen == "") || w.Service == "" || len(w.Addresses) == 0 || len(w.Addresses) > 64 {
		return nil, nil, errors.New("invalid entry watcher configuration")
	}
	var addresses []string
	for i, ip := range w.Addresses {
		if !validFRPRelayIPv4(ip) || slices.Contains(w.Addresses[:i], ip) {
			return nil, nil, errors.New("invalid or duplicate entry address")
		}
		addresses = append(addresses, ip+":443")
	}
	section := map[string]any{"service": w.Service, "sites": []string{w.Site}, "addresses": addresses}
	if w.Listen != "" {
		section["listen"], section["nodes"] = w.Listen, w.Nodes
	}
	extra, err := toml.Marshal(map[string]any{"https_entry": section})
	if err != nil {
		return nil, nil, err
	}
	combined := make([]byte, 0, len(base)+1+len(extra))
	combined = append(append(append(combined, base...), '\n'), extra...)
	var check map[string]any
	if err := toml.Unmarshal(combined, &check); err != nil {
		return nil, nil, err
	}
	return &w, combined, nil
}

func (s *Server) runEntryWatch(ctx context.Context, w *entryWatch) {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.taskRuntimeStop:
			return
		case <-ticker.C:
			if err := s.ordered.observeEntries(ctx, w); err != nil {
				log.Printf("entry hold: %v", err)
			}
		}
	}
}

func (o *orderedControl) observeEntries(ctx context.Context, w *entryWatch) error {
	status, err := o.mesh.Status(ctx)
	if err != nil {
		return err
	}
	var sample struct {
		External []struct {
			Site, Address string
			OK            bool
			Elapsed       int64 `json:"elapsed_ms"`
		}
	}
	if json.Unmarshal(status["https_entry"], &sample) != nil || len(sample.External) != len(w.Addresses) {
		return errors.New("incomplete meshd entry checks")
	}
	results := map[string]bool{}
	for _, row := range sample.External {
		for _, ip := range w.Addresses {
			if row.Site == w.Site && row.Address == ip+":443" {
				results[ip] = row.OK && row.Elapsed <= 5000
			}
		}
	}
	if len(results) != len(w.Addresses) {
		return errors.New("unexpected meshd entry checks")
	}
	rows := w.snapshot(o.id).Rows.Record(time.Now().Unix(), results)
	w.local.Store(&rows)
	group, writer, reason := o.liveElection(ctx)
	if reason != "" || !slices.Contains(group.ids, o.id) {
		return errors.New("entry election unavailable: " + reason)
	}
	if writer != o.id {
		w.checked = 0
		return nil
	}
	history := map[string]EntryRows{o.id: rows}
	probe, cancel := context.WithTimeout(ctx, orderedWitnessTimeout)
	defer cancel()
	replies := make(chan entrySnapshot, len(group.ids))
	for _, peer := range group.ids {
		if peer == o.id {
			continue
		}
		go func() {
			var r entrySnapshot
			raw, e := o.sendMesh(probe, peer, "ordered-entry-v1")
			if e != nil || json.Unmarshal(raw, &r) != nil || r.Node != peer || r.Site != w.Site || !slices.Equal(r.Order, w.Addresses) {
				r = entrySnapshot{}
			}
			replies <- r
		}()
	}
	for i := 1; i < len(group.ids); i++ {
		r := <-replies
		if r.Node != "" {
			history[r.Node] = r.Rows
		}
	}
	d, err := o.entryDecision()
	if err != nil {
		return err
	}
	checked, err := EntryTick(ctx, w.Site, w.Addresses, time.Now().Unix(), history, d, w.checked, func(change string, next EntryDecision) error {
		if err := o.confirmWriteContext(ctx, change); err != nil {
			return err
		}
		if next != d {
			changes, err := orderedChanges("entry-selection", nil, map[string]EntryDecision{w.Site: next})
			if err != nil {
				return err
			}
			if err = o.ApplyBatch(ctx, changes); err != nil {
				return err
			}
			o.sync.kick()
			d = next
		}
		return nil
	})
	w.checked = checked
	return err
}

type entrySnapshot struct {
	Node, Site string
	Order      []string
	Rows       EntryRows
}

func (w *entryWatch) snapshot(id string) entrySnapshot {
	r := entrySnapshot{id, w.Site, w.Addresses, nil}
	if rows := w.local.Load(); rows != nil {
		r.Rows = *rows
	}
	return r
}
func (o *orderedControl) entryDecision() (EntryDecision, error) {
	values := map[string]EntryDecision{}
	err := overlayOrdered(o, "entry-selection", values)
	return values[o.entry.Site], err
}
func (o *orderedControl) acceptEntry(change string, now int64) bool {
	if o.entry == nil {
		return false
	}
	d, err := o.entryDecision()
	return err == nil && o.entry.snapshot(o.id).Rows.Accept(change, o.entry.Site, o.entry.Addresses, d, now)
}
