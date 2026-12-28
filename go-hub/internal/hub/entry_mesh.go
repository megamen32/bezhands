package hub

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/pelletier/go-toml/v2"
)

type entryWatch struct {
	Directory, Site, Listen, Service string
	Nodes, Addresses                 []string
}

// Generate a separate daemon config so disabling the watcher restores the original.
func prepareEntryWatch(cfg *orderedConfig) (*entryWatch, error) {
	path := os.Getenv("BEZHANDS_ENTRY_WATCH")
	if path == "" {
		return nil, nil
	}
	var w entryWatch
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &w); err != nil {
		return nil, err
	}
	if cfg.ObserverConfig == "" || cfg.MeshSocket == "" || !filepath.IsAbs(w.Directory) || w.Site == "" || len(w.Nodes) == 0 || w.Listen == "" || w.Service == "" || len(w.Addresses) == 0 || len(w.Addresses) > 64 {
		return nil, errors.New("invalid entry watcher configuration")
	}
	var addresses []string
	for i, ip := range w.Addresses {
		if !validFRPRelayIPv4(ip) || slices.Contains(w.Addresses[:i], ip) {
			return nil, errors.New("invalid or duplicate entry address")
		}
		addresses = append(addresses, ip+":443")
	}
	base, err := os.ReadFile(cfg.ObserverConfig)
	if err != nil {
		return nil, err
	}
	extra, err := toml.Marshal(map[string]any{"https_entry": map[string]any{"listen": w.Listen, "service": w.Service, "nodes": w.Nodes, "sites": []string{w.Site}, "addresses": addresses}})
	if err != nil {
		return nil, err
	}
	combined := append(append(base, '\n'), extra...)
	var check map[string]any
	if err = toml.Unmarshal(combined, &check); err != nil {
		return nil, err
	}
	cfg.ObserverConfig += ".entries.toml"
	return &w, writeSecretFileAtomic(cfg.ObserverConfig, combined)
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
	slow := map[string]bool{}
	for _, row := range sample.External {
		for _, ip := range w.Addresses {
			if row.Site == w.Site && row.Address == ip+":443" {
				results[ip] = row.OK && row.Elapsed <= 5000
				slow[ip] = row.Elapsed > 5000
			}
		}
	}
	if len(results) != len(w.Addresses) {
		return errors.New("unexpected meshd entry checks")
	}
	group, writer, reason := o.liveElection(ctx)
	if reason != "" || !slices.Contains(group.ids, o.id) {
		return errors.New("entry election unavailable: " + reason)
	}
	var authorize func(string) error
	if writer == o.id {
		authorize = func(change string) error {
			if len(group.ids) < 2 {
				return errors.New("entry changes require another candidate")
			}
			return o.confirmWriteContext(ctx, change)
		}
	}
	return EntryTick(ctx, w.Directory, w.Site, w.Addresses, o.id, time.Now(), results, slow, group.ids, authorize)
}
