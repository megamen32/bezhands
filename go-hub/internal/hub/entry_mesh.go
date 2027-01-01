package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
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

const (
	entryWatchFile     = "entry-watch.json"
	entryWatchMaxBytes = 64 << 10
)

func readEntryWatch(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, entryWatchMaxBytes+1))
	if len(data) > entryWatchMaxBytes {
		return nil, errors.New("entry-watch.json exceeds 64 KiB")
	}
	return data, err
}

func parseEntryWatch(data []byte) (*entryWatch, error) {
	var w entryWatch
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, errors.New("invalid entry watcher JSON")
	}
	if !validFRPDNSZone(w.Site) || (len(w.Nodes) == 0) != (w.Listen == "") || len(w.Addresses) == 0 || len(w.Addresses) > 64 {
		return nil, errors.New("entry watcher needs a site and 1–64 ranked IPv4 addresses; a listener needs remote nodes")
	}
	if w.Service == "" {
		w.Service = entryService
	}
	for i, ip := range w.Addresses {
		if !validFRPRelayIPv4(ip) || slices.Contains(w.Addresses[:i], ip) {
			return nil, errors.New("invalid or duplicate entry address")
		}
	}
	return &w, nil
}

func entryWatchDaemon(base []byte, w *entryWatch) ([]byte, error) {
	var daemon map[string]any
	if err := toml.Unmarshal(base, &daemon); err != nil {
		return nil, err
	}
	if _, exists := daemon["https_entry"]; exists {
		return nil, errors.New("managed meshd already has an https_entry section")
	}
	addresses := make([]string, 0, len(w.Addresses))
	for _, ip := range w.Addresses {
		addresses = append(addresses, ip+":443")
	}
	section := map[string]any{"service": w.Service, "sites": []string{w.Site}, "addresses": addresses}
	if w.Listen != "" {
		section["listen"], section["nodes"] = w.Listen, w.Nodes
	}
	daemon["https_entry"] = section
	return toml.Marshal(daemon)
}

// Use a generated daemon config only once the local data, the DNS scope,
// and the daemon config have all been validated.
func prepareEntryWatch(cfg *orderedConfig, root string) (*entryWatch, error) {
	if cfg.ObserverConfig == "" || cfg.MeshSocket == "" {
		return nil, errors.New("managed meshd is required")
	}
	path := filepath.Join(root, entryWatchFile)
	data, err := readEntryWatch(path)
	legacy := false
	// REMOVE_AFTER(1280): import the 1279 environment path once into entry-watch.json.
	if errors.Is(err, os.ErrNotExist) {
		if previous := os.Getenv("BEZHANDS_ENTRY_WATCH"); previous != "" {
			data, err = readEntryWatch(previous)
			legacy = err == nil
		}
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("no ranked site and addresses in entry-watch.json")
		}
		return nil, err
	}
	w, err := parseEntryWatch(data)
	if err != nil {
		return nil, err
	}
	if _, err := entryDNSHelper(w.Site); err != nil {
		return nil, err
	}
	base, err := os.ReadFile(cfg.ObserverConfig)
	if err != nil {
		return nil, err
	}
	config, err := entryWatchDaemon(base, w)
	if err != nil {
		return nil, err
	}
	destination := cfg.ObserverConfig + ".entries.toml"
	if err := writeSecretFileAtomic(destination, config); err != nil {
		return nil, err
	}
	if legacy {
		if err := importEntryWatch(path, data); err != nil {
			return nil, err
		}
	}
	cfg.ObserverConfig = destination
	return w, nil
}

// REMOVE_AFTER(1280): legacy import publishes a complete file without replacing
// an operator's new entry-watch.json, even if it appeared during startup.
func importEntryWatch(path string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".entry-watch-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(data)
	if err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err = errors.Join(err, closeErr); err != nil {
		return err
	}
	return os.Link(temp.Name(), path)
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
