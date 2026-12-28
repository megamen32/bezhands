package hub

// confirmAuthorityImage lets a second member agree to a change of owner-managed
// state before its owner writes the local file.
func (s *Server) confirmAuthorityImage(domain string, value any) error {
	if s.ordered == nil {
		return nil
	}
	return s.ordered.confirmImage(domain, value)
}

// confirmAuthMutation does the same for application tokens and OAuth clients.
// Profile changes already vote on their ordered policy batch.
func (s *Server) confirmAuthMutation(tokens *managedMCPTokenState, clients *oauthClientsState) error {
	if s.ordered == nil || tokens == nil && clients == nil {
		return nil
	}
	return s.ordered.confirmImage("auth", []any{tokens, clients})
}

func (s *Server) effectiveAuthMode() string {
	var owner string
	if s.ordered != nil && s.authContinuityEnabled() {
		owner = s.ordered.view().Roles["coordinator"].Owner
	}
	return s.authModeForOwner(owner)
}

func (s *Server) authModeForOwner(owner string) string {
	if s.ordered != nil && s.authContinuityEnabled() {
		// Ordered authority comes from the signed mesh coordinator view. A
		// static reader setting must not keep the elected coordinator read-only,
		// and a stale writer setting must not keep a non-coordinator writable.
		if owner == s.ordered.id && s.authInitialized && !s.authState.ReadOnly && !s.rightsUnconfirmed.Load() {
			return "writer"
		}
		if s.ordered.statusFile != "" || s.ordered.mesh != nil {
			return "reader"
		}
	}
	return s.cfg.AuthMode
}
