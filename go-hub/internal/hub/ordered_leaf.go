package hub

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	meshcore "github.com/megamen32/mesh-core/bindings/go"
)

const LeafService = "bezhands-executor"

// leafEntry is the entry this node serves. A leaf is the public entry, so it
// listens for the network's own name unless the setting says otherwise.
func leafEntry(setting, origin string) string {
	if setting != "" {
		return setting
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || (u.Port() != "" && u.Port() != "443") {
		return ""
	}
	raw, _ := json.Marshal(map[string]any{"listen": "0.0.0.0:443", "sites": []string{strings.ToLower(u.Hostname())}})
	return string(raw)
}

// StartOrderedLeaf runs before opening a Hub listener or loading its stores.
// Only the pinned roster decides whether the local executor runs alone.
func StartOrderedLeaf(ctx context.Context, cfg Config) (string, error) {
	if cfg.MeshMode != "ordered" {
		return "", nil
	}
	s := &Server{cfg: cfg}
	var c orderedConfig
	invitation := strings.TrimSpace(os.Getenv("GPTADMIN_ORDERED_INVITATION"))
	raw, err := os.ReadFile(cfg.OrderedConfigFile)
	if errors.Is(err, os.ErrNotExist) {
		if invitation == "" {
			return "", nil
		}
		c, err = s.bootstrapOrdered(ctx)
	} else if err == nil {
		err = json.Unmarshal(raw, &c)
	}
	if err != nil {
		return "", err
	}
	if c.ObserverConfig == "" {
		return "", nil
	}
	f, err := orderedRosterFiles(c)
	if err != nil {
		return "", err
	}
	if invitation != "" {
		if err = f.installInvitation(ctx, invitation, ""); err != nil {
			return "", err
		}
	}
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return "", err
	}
	r, err := f.accept(ctx, data, false, "")
	if err != nil {
		return "", err
	}
	if !r.nodes[c.NodeID].leaf() {
		return "", nil
	}
	control := &orderedControl{id: c.NodeID}
	if err = bindOrderedRoster(ctx, control, c); err != nil {
		return "", err
	}
	if c.MeshSocket == "" {
		return "", errors.New("leaf requires meshd")
	}
	if _, err = meshExecutable("meshd"); err != nil {
		return "", err
	}
	for _, name := range []string{"domain.key", "successor.key"} {
		if _, err = os.Lstat(filepath.Join(filepath.Dir(f.Path), name)); !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("leaf requires an installation without a roster signing key")
		}
	}
	raw, err = os.ReadFile(c.ObserverConfig)
	if err != nil {
		return "", err
	}
	var daemon map[string]any
	if err = toml.Unmarshal(raw, &daemon); err != nil {
		return "", err
	}
	daemon["services"] = map[string]string{LeafService: filepath.Join(cfg.ConfigDir, "direct-mcp", "service.sock")}
	input := leafEntry(os.Getenv("GPTADMIN_LEAF_HTTPS_ENTRY"), cfg.PublicOrigin)
	if input != "" {
		var entry struct {
			Listen    string   `toml:"listen"`
			Sites     []string `toml:"sites"`
			Addresses []string `toml:"addresses"`
			Service   string   `toml:"service"`
			Nodes     []string `toml:"nodes"`
		}
		if err := json.Unmarshal([]byte(input), &entry); err != nil {
			return "", err
		}
		if entry.Listen == "" || len(entry.Sites) == 0 {
			return "", errors.New("leaf HTTPS entry requires listen and sites")
		}
		entry.Service = entryService
		entry.Nodes = entryNodes(r)
		if len(entry.Nodes) > 0 {
			daemon["https_entry"] = entry
		}
		c.refreshEntry = func(path string) (bool, error) {
			next, err := control.signedRoster()
			if err != nil {
				return false, err
			}
			ids := entryNodes(next)
			if !next.nodes[c.NodeID].leaf() {
				ids = nil
			}
			if slices.Equal(ids, entry.Nodes) {
				return false, nil
			}
			updated := entry
			updated.Nodes = ids
			if len(ids) == 0 {
				delete(daemon, "https_entry")
			} else {
				daemon["https_entry"] = updated
			}
			data, err := toml.Marshal(daemon)
			if err != nil {
				return false, err
			}
			if err = writeSecretFileAtomic(path, data); err != nil {
				return false, err
			}
			entry = updated
			return true, nil
		}
		hasStandby := false
		for _, node := range r.nodes {
			hasStandby = hasStandby || node.standby()
		}
		if !hasStandby {
			log.Print("standby fallback inactive: no signed standby in the roster; using the candidates")
		}
	} else {
		log.Print("meshd HTTPS entry inactive: no HTTPS PUBLIC_ORIGIN for the default listener; keeping the mesh executor")
	}
	raw, err = toml.Marshal(daemon)
	if err != nil {
		return "", err
	}
	c.ObserverConfig = filepath.Join(filepath.Dir(c.ObserverConfig), "leaf.toml")
	if err = writeSecretFileAtomic(c.ObserverConfig, raw); err != nil {
		return "", err
	}
	if control.mesh, err = meshcore.New(c.MeshSocket); err != nil {
		return "", err
	}
	s.ordered = control
	s.superviseOrdered(ctx, c)
	if input != "" {
		go logLeafEntryBind(ctx, control.mesh)
	}
	// Candidates renew the signed list twice a day and revoke members in it.
	go s.followRosterMesh(ctx)
	go vouchForNode(ctx, control.mesh)
	return c.MeshSocket, nil
}

// The daemon keeps the executor online if the HTTPS bind fails. Report that
// reason only on a change; ordinary mesh operation does not require the TCP port.
func logLeafEntryBind(ctx context.Context, mesh *meshcore.Client) {
	tick := time.NewTicker(orderedStatusRefresh)
	defer tick.Stop()
	var previous string
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			view, err := mesh.Status(ctx)
			var entry struct {
				BindError string `json:"bind_error"`
			}
			if err != nil || json.Unmarshal(view["https_entry"], &entry) != nil {
				continue
			}
			if entry.BindError != "" && entry.BindError != previous {
				log.Printf("meshd HTTPS entry cannot listen: %s; keeping the mesh executor", entry.BindError)
			}
			previous = entry.BindError
		}
	}
}
