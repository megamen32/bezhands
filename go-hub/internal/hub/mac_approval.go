package hub

import "net/http"

// macos_approval: status is open to every caller of the target. Changing the
// mode and running a command need a direct full owner connection; the Client
// sends automatic runs only for jobs the Hub marked with mac_owner.

type macApprovalCaller struct {
	full, readOnly, filesystemACL, profile, owner bool
}

func macApprovalAllowed(action string, c macApprovalCaller) bool {
	if action == "status" {
		return true
	}
	return c.full && !c.readOnly && !c.filesystemACL && !c.profile && c.owner
}

// The caller holds s.mu.
func (s *Server) macOwnerCurrentLocked(o bindingOwner) bool {
	switch o.kind {
	case "managed":
		m, ok := s.managedMCP[o.id]
		return ok && m.OwnerDelegate == "" && m.ProfileID == "" && m.AccessMode == accessModeFull && s.validManagedBindingOwner(o, s.managedMCP)
	case "oauth":
		c, ok := s.oauthClients[o.id]
		return ok && oauthHasFullOwnerShape(c) && s.validOAuthBindingOwner(o, s.oauthClients)
	}
	return false
}

// admitMacApproval records the verified owner on the job or refuses it.
func (s *Server) admitMacApproval(r *http.Request, job *shellJob, args map[string]any, hasACL bool) bool {
	if job.ToolName != "macos_approval" {
		return true
	}
	action := firstString(args, "action")
	if action == "status" {
		return true
	}
	if r == nil {
		return false
	}
	s.mu.Lock()
	job.macOwner = s.bindingOwnerLocked(r, false)
	owner := s.macOwnerCurrentLocked(job.macOwner)
	s.mu.Unlock()
	return macApprovalAllowed(action, macApprovalCaller{
		full: requestAccessMode(r) == accessModeFull, readOnly: readOnlyExecRequest(r), filesystemACL: hasACL,
		profile: job.Caller == nil || job.Caller.ProfileID != "", owner: owner,
	})
}

// macOwnerPayloadLocked marks the queue payload only while the owner is still current.
func (s *Server) macOwnerPayloadLocked(job *shellJob, payload map[string]any) {
	if job.ToolName == "macos_approval" && s.macOwnerCurrentLocked(job.macOwner) && s.withBindingOwnerFenceLocked(job.macOwner, "", func() error { return nil }) == nil {
		payload["mac_owner"] = true
	}
}
