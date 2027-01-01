package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/controlstore"
	"github.com/megamen32/gptadmin/go-hub/internal/meshlink"
)

const (
	// REMOVE_AFTER(1280): explicit bindings for installs enrolled before
	// membership pinned the mesh identity. Signed membership is now the default.
	meshCommandRoutesKey = "mesh_command_routes"
	meshCommandsPath     = "/admin/api/mesh-commands"
	maxMeshCommandRoutes = 256
	// The stream already selects the peer; this name is never resolved.
	meshPeerOrigin = "http://mesh-peer.invalid"
)

func validateMeshCommandRoutes(value any) (any, error) {
	routes, ok := value.(map[string]any)
	if !ok || len(routes) > maxMeshCommandRoutes {
		return nil, fmt.Errorf("%s must be an object with at most %d routes", meshCommandRoutesKey, maxMeshCommandRoutes)
	}
	clean := make(map[string]any, len(routes))
	for target, raw := range routes {
		peer, ok := raw.(string)
		if name := strings.TrimPrefix(target, "shell:"); !ok || name == target || validateNodeMemberName(target) != nil {
			return nil, fmt.Errorf("%s: %q is not a shell executor", meshCommandRoutesKey, target)
		}
		if !meshlink.PeerID(peer) {
			return nil, fmt.Errorf("%s: %q needs a 64 digit lowercase mesh node id", meshCommandRoutesKey, target)
		}
		clean[target] = peer
	}
	return clean, nil
}

// Roster refresh can read disk. Take the snapshot outside the Hub lock.
func (s *Server) meshCommandView() (string, controlstore.RosterState) {
	if s.meshRouter == nil || s.ordered == nil {
		return "", controlstore.RosterState{}
	}
	return s.ordered.id, s.ordered.RosterState()
}

func meshCommandRoutePeer(bound, legacy, self string, roster controlstore.RosterState) (peer, source string) {
	if bound != "" {
		if !roster.Limited && roster.Serial != 0 && roster.Members[bound] && bound != self && meshlink.PeerID(bound) {
			return bound, "membership"
		}
		// Revocation or a stale roster cannot restore an old override.
		return "", ""
	}
	// REMOVE_AFTER(1280): keep the configured identity for 1279 upgrades
	// without an enrolled binding, not as an opt-in for signed members.
	if legacy != self && meshlink.PeerID(legacy) && !roster.Limited && roster.Allows(legacy) {
		return legacy, "legacy"
	}
	return "", ""
}

func (s *Server) meshCommandPeerLocked(target, self string, roster controlstore.RosterState) (peer, source string) {
	if s.meshRouter == nil || s.localExecutors[target] != nil {
		return "", ""
	}
	bound := s.membershipRoutes[target].OrderedNodeID
	routes, _ := s.settings.Values[meshCommandRoutesKey].(map[string]any)
	legacy, _ := routes[target].(string)
	return meshCommandRoutePeer(bound, legacy, self, roster)
}

// meshPeerSocket sits beside the daemon socket, in the same private directory.
func meshPeerSocket(cfg orderedConfig) string {
	if cfg.MeshSocket == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(cfg.MeshSocket), "hub.sock")
}

// withMeshStreamService adds this Hub to the daemon's stream services. Any
// table the operator already wrote is left alone. Older daemons ignore it.
func withMeshStreamService(config []byte, socket string) ([]byte, bool) {
	for line := range strings.Lines(string(config)) {
		if strings.HasPrefix(strings.TrimSpace(line), "[stream_services]") {
			return config, false
		}
	}
	return fmt.Appendf(slices.Clone(config), "\n[stream_services]\n%s = %q\n", meshlink.Service, socket), true
}

func registerMeshStreamService(cfg orderedConfig) error {
	socket := meshPeerSocket(cfg)
	if socket == "" || cfg.ObserverConfig == "" {
		return nil
	}
	current, err := os.ReadFile(cfg.ObserverConfig)
	if err != nil {
		return err
	}
	updated, changed := withMeshStreamService(current, socket)
	if entryReady() {
		var err error
		updated, err = registerEntry(updated, entryPath(socket))
		if err != nil {
			return err
		}
		changed = !slices.Equal(current, updated)
	} else {
		log.Print("meshd HTTPS entry inactive: no usable origin TLS configuration; keeping existing ingress")
	}
	if changed {
		return writeSecretFileAtomic(cfg.ObserverConfig, updated)
	}
	return nil
}

// meshPeerPath lists what a peer Hub may ask for over the mesh. Everything
// else, administration included, stays on its own listener.
func meshPeerPath(path string) bool {
	return slices.Contains([]string{"/mcp", "/mcp-relay/call", "/mcp-relay/tools", ownerReadPath}, path) ||
		strings.HasPrefix(path, "/mcp-relay/job/")
}

// meshPeerHandler enters the ordinary peer route. The transport identity adds
// no rights: the original bearer is authorized here like over HTTPS, and the
// hop mark forbids forwarding the call anywhere else.
func meshPeerHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !meshPeerPath(r.URL.Path) || r.Header.Get("Authorization") == "" {
			writeJSON(w, http.StatusNotFound, map[string]any{"detail": "not available over the mesh"})
			return
		}
		r.Header.Set(nodePeerHopHeader, "1")
		next.ServeHTTP(w, r)
	})
}

// serveMeshPeers never fails the Hub: without this listener peers simply keep
// using the WebSocket and HTTPS routes.
func (s *Server) serveMeshPeers(handler http.Handler) *http.Server {
	server := &http.Server{Handler: meshPeerHandler(handler), ReadHeaderTimeout: 10 * time.Second}
	if s.meshHubSocket == "" {
		return server
	}
	listener, err := meshlink.Listen(s.meshHubSocket, s.ordered.rosterPeer)
	if err != nil {
		log.Printf("mesh peer listener unavailable: %v", err)
		return server
	}
	go func() { _ = server.Serve(listener) }()
	return server
}

// forwardOverMesh delivers one call to the owner Hub through meshd. false
// means the caller may use another route: nothing was sent, or it was a read.
func (s *Server) forwardOverMesh(w http.ResponseWriter, r *http.Request, peer, target, origin string, body []byte, endpoint string, readingJob bool) bool {
	upstream, err := s.newNodePeerUpstream(r, meshPeerOrigin+endpoint, target, body, endpoint)
	if err != nil {
		return false
	}
	response, err := s.meshRouter.Do(upstream, peer, s.nodePeerClient.Timeout, func() { releaseAuthAdmission(r) })
	if errors.Is(err, meshlink.ErrNotOpened) {
		return false
	}
	replayable := readingJob || endpoint == "/mcp-relay/tools"
	detail := "node peer delivery failed; execution outcome may be unknown"
	var receipt map[string]json.RawMessage
	if err == nil {
		defer response.Body.Close()
		receipt, detail = readNodePeerReceipt(response)
	}
	if detail != "" {
		if replayable {
			return false
		}
		s.writeNodePeerFailure(w, target, origin, endpoint, body, http.StatusBadGateway, detail, true)
		return true
	}
	s.writeNodePeerReceipt(w, response, receipt, target, origin, endpoint)
	return true
}

type meshCommandMember struct {
	NodeID string `json:"node_id"`
	Name   string `json:"name,omitempty"`
	Local  bool   `json:"local,omitempty"`
}

type meshCommandRoute struct {
	Target string         `json:"target"`
	NodeID string         `json:"node_id"`
	Source string         `json:"source"`
	Path   *meshlink.Path `json:"path"`
	meshlink.Stats
}

func rosterCommandMembers(roster verifiedRoster, local string) []meshCommandMember {
	members := make([]meshCommandMember, 0, len(roster.Nodes))
	for _, raw := range roster.Nodes {
		var member meshCommandMember
		if json.Unmarshal(raw, &member) == nil {
			member.Local = member.NodeID == local
			members = append(members, member)
		}
	}
	return members
}

func (s *Server) meshCommandStatus(ctx context.Context) map[string]any {
	if s.meshRouter == nil {
		return map[string]any{"available": false, "reason": "meshd is not configured", "routes": []meshCommandRoute{}, "members": []meshCommandMember{}}
	}
	self, roster := s.meshCommandView()
	s.mu.Lock()
	configured, _ := s.settings.Values[meshCommandRoutesKey].(map[string]any)
	configured = cloneMap(configured)
	revision := s.settingsRevision
	routes := make([]meshCommandRoute, 0)
	for target := range s.membershipRoutes {
		if peer, source := s.meshCommandPeerLocked(target, self, roster); peer != "" {
			routes = append(routes, meshCommandRoute{Target: target, NodeID: peer, Source: source})
		}
	}
	for target := range configured {
		if _, known := s.membershipRoutes[target]; known {
			continue
		}
		if peer, source := s.meshCommandPeerLocked(target, self, roster); peer != "" {
			routes = append(routes, meshCommandRoute{Target: target, NodeID: peer, Source: source})
		}
	}
	s.mu.Unlock()
	stats := s.meshRouter.Stats()
	for i := range routes {
		peer := routes[i].NodeID
		routes[i].Path, _ = s.meshRouter.Path(ctx, peer)
		routes[i].Stats = stats[peer]
	}
	slices.SortFunc(routes, func(a, b meshCommandRoute) int { return strings.Compare(a.Target, b.Target) })
	members := []meshCommandMember{}
	if s.ordered != nil && s.ordered.signedRoster != nil {
		if roster, err := s.ordered.signedRoster(); err == nil {
			members = rosterCommandMembers(roster, s.ordered.id)
		}
	}
	return map[string]any{"available": true, "node_id": self, "routes": routes, "members": members, "settings_revision": revision, "configured_routes": configured}
}

// meshCommandsHTTP reports signed command routes and probes legacy bindings.
func (s *Server) meshCommandsHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.meshCommandStatus(r.Context()))
	case http.MethodPost:
		var request struct {
			Probe string `json:"probe"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&request) != nil || !meshlink.PeerID(request.Probe) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "probe requires a mesh node id"})
			return
		}
		if s.meshRouter == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"detail": "this node runs without meshd"})
			return
		}
		if err := s.meshRouter.Probe(r.Context(), request.Probe); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "detail": err.Error()})
			return
		}
		path, _ := s.meshRouter.Path(r.Context(), request.Probe)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": path})
	default:
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"detail": "method not allowed"})
	}
}
