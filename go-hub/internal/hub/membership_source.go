package hub

// machineNetwork scopes the computer numbers that the panel groups machines by.
func (s *Server) machineNetwork() string {

	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case !s.authContinuityEnabled() && s.nodeIdentity == nil:
		return s.localReadbackOwnerIDLocked()
	case s.authState.Generation != 0 && !s.authState.ReadOnly && s.authState.WriterID == s.authLocalID:
		return s.authLocalID
	}
	return ""
}

// authSource is the writer explicitly configured for this installation.
func (s *Server) authSource() string {

	return s.cfg.AuthSourceID
}

func (s *Server) acceptsSnapshotSource(writer string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	enrolled := ""
	if s.nodeIdentity != nil {
		enrolled = s.nodeIdentity.WriterID
	}
	source := s.authSource()
	return writer != "" && (enrolled == "" || enrolled == writer) && (source == "" || source == writer)
}
