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

	"github.com/megamen32/gptadmin/go-hub/internal/meshlink"
)

const (
	// REMOVE_AFTER(1280): remove explicit aliases after older installations
	// have a roster name or enrollment binding for each executor.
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

func (s *Server) meshCommandOverrideLocked(target string) string {
	if s.meshRouter == nil {
		return ""
	}
	routes, _ := s.settings.Values[meshCommandRoutesKey].(map[string]any)
	peer, _ := routes[target].(string)
	return peer
}

func (s *Server) meshCommandRoster() (verifiedRoster, string, string) {
	if s.meshRouter == nil || s.ordered == nil || s.ordered.signedRoster == nil {
		return verifiedRoster{}, "", "meshd or its signed roster is not configured"
	}
	roster, err := s.ordered.signedRoster()
	if err != nil || !roster.fresh(s.now().Unix()) || !roster.members[s.ordered.id] {
		return verifiedRoster{}, "", "there is no current signed roster for this Hub"
	}
	return roster, s.ordered.id, ""
}

func (s *Server) meshCommandPeer(target, enrolled, legacy string) string {
	if s.meshRouter == nil {
		return ""
	}
	roster, local, _ := s.meshCommandRoster()
	return decideMeshCommandPeer(target, enrolled, legacy, local, roster, s.ordered == nil)
}

func decideMeshCommandPeer(target, enrolled, legacy, local string, roster verifiedRoster, standalone bool) string {
	name, shell := strings.CutPrefix(target, "shell:")
	if !shell || name == "" {
		return ""
	}
	// REMOVE_AFTER(1280): an explicit alias is grandfathered only in
	// standalone mode or while the current signed roster still admits it.
	// It cannot supply authority when an ordered roster is unavailable.
	if enrolled == "" && legacy != "" {
		if meshlink.PeerID(legacy) && (standalone || local != "" && legacy != local && roster.members[legacy]) {
			return legacy
		}
		return ""
	}
	if local == "" {
		return ""
	}
	if enrolled != "" {
		if enrolled != local && meshlink.PeerID(enrolled) && roster.members[enrolled] {
			return enrolled
		}
		return ""
	}
	// For older enrollments (or static routes) only a unique signed name
	// can supply the missing binding. A leaf or a duplicate is not a match.
	var found string
	for id, member := range roster.nodes {
		if member.Name != target && member.Name != name {
			continue
		}
		if found != "" {
			return ""
		}
		found = id
	}
	if found != local && meshlink.PeerID(found) && roster.members[found] {
		return found
	}
	return ""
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

type meshCommandRoute struct {
	Target string         `json:"target"`
	NodeID string         `json:"node_id"`
	Path   *meshlink.Path `json:"path"`
	meshlink.Stats
}

// meshCommandStatus lists the effective mesh routes without making changes.
func (s *Server) meshCommandStatus(ctx context.Context) map[string]any {
	routes := []meshCommandRoute{}
	roster, local, reason := s.meshCommandRoster()
	if s.meshRouter == nil {
		return map[string]any{"available": false, "routes": routes, "reason": reason}
	}
	s.mu.Lock()
	configured, _ := s.settings.Values[meshCommandRoutesKey].(map[string]any)
	pins := make(map[string]string, len(s.nodePeers)+len(s.membershipRoutes)+len(configured))
	for target, route := range s.nodePeers {
		pins[target] = route.OrderedNodeID
	}
	for target, route := range s.membershipRoutes {
		pins[target] = route.OrderedNodeID
	}
	for target := range configured {
		if _, ok := pins[target]; !ok {
			pins[target] = ""
		}
	}
	peers := make(map[string]string, len(pins))
	for target, pinned := range pins {
		if s.localExecutors[target] != nil {
			continue
		}
		legacy, _ := configured[target].(string)
		if peer := decideMeshCommandPeer(target, pinned, legacy, local, roster, s.ordered == nil); peer != "" {
			peers[target] = peer
		}
	}
	revision := s.settingsRevision
	s.mu.Unlock()
	stats := s.meshRouter.Stats()
	for target, peer := range peers {
		path, _ := s.meshRouter.Path(ctx, peer)
		routes = append(routes, meshCommandRoute{Target: target, NodeID: peer, Path: path, Stats: stats[peer]})
	}
	slices.SortFunc(routes, func(a, b meshCommandRoute) int { return strings.Compare(a.Target, b.Target) })
	if len(routes) == 0 && reason == "" {
		reason = "no remote executor has an unambiguous binding in the signed roster"
	}
	if s.ordered != nil {
		local = s.ordered.id
	}
	return map[string]any{"available": true, "node_id": local, "routes": routes, "reason": reason, "settings_revision": revision}
}

// meshCommandsHTTP reports effective routes and can probe a mesh service.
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
