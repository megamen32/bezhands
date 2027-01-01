package hub

import (
	"encoding/json"
	"net/http"
)

// waitingCommandsLocked lists what nobody can have started on this machine.
func (s *Server) waitingCommandsLocked(target string, until float64) []string {
	var ids []string
	for id, j := range s.shellJobs {
		if j != nil && "shell:"+j.Server == target && j.notHandedOver() && !s.taskOwnedElsewhereLocked(j.OwnerID) && (until == 0 || j.CreatedAt <= until) {
			ids = append(ids, id)
		}
	}
	return ids
}

// adminWaitingCommands counts the commands that wait for one machine, and
// cancels them all. The caller names the moment of the count it was shown, so
// a command sent after that is left alone.
func (s *Server) adminWaitingCommands(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"detail": "use GET or POST"})
		return
	}
	if !s.adminTaskOperator(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"detail": "owner task management requires unscoped administrator access"})
		return
	}
	target := r.URL.Query().Get("target")
	if r.Method == http.MethodGet {
		s.mu.Lock()
		defer s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"target": target, "waiting": len(s.waitingCommandsLocked(target, 0)), "observed_at": nowFloat()})
		return
	}
	if cookieAdminSessionPresent(r, s) && !sameOriginAdminMutation(r, adminRequestOrigin(r)) {
		writeJSON(w, http.StatusForbidden, map[string]any{"detail": "same-origin admin request required"})
		return
	}
	var input struct {
		Confirm    bool    `json:"confirm"`
		ObservedAt float64 `json:"observed_at"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&input); err != nil || !input.Confirm || input.ObservedAt <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "confirm and observed_at are required"})
		return
	}
	s.mu.Lock()
	ids := s.waitingCommandsLocked(target, input.ObservedAt)
	change := s.beginTaskMutationLocked(ids...)
	for _, id := range ids {
		s.cancelTaskLocked(id)
		s.shellJobs[id].Error = map[string]any{"code": "cancelled_before_start", "message": "not executed: the administrator cancelled it before it started", "executed": false}
	}
	err := change.commit()
	s.cond.Broadcast()
	s.mu.Unlock()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"detail": "cancellation could not be confirmed; refresh and try again"})
		return
	}
	out := map[string]any{"target": target, "cancelled": len(ids)}
	if err := s.appendAccessOperation(map[string]any{"actor": s.actorForRequest(r), "action": "waiting_commands_cancel", "target": target, "count": len(ids), "http_status": http.StatusOK}); err != nil {
		out["audit_status"] = "unavailable"
	}
	writeJSON(w, http.StatusOK, out)
}
