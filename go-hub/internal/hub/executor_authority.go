package hub

// servesExecutorQueues says whether this Hub owns the durable executor queues
// that members poll. In a mesh that is the coordinator alone: a node without a
// view that names it stays silent even when its write gate happens to be open.
func (s *Server) servesExecutorQueues() bool {
	if s.ordered != nil {
		return s.ordered.coordinator()
	}
	return s.cfg.AuthMode != "reader"
}

// localExecutorSharesQueue says whether a locally registered executor may keep
// its queue name while a member row owns the same name: only when this hub is
// that member, or when the row is the one a nonvoter auto-created for the
// executor's own UUID.
func localExecutorSharesQueue(localID, ownerNodeID, executorID string, voter bool) bool {
	return ownerNodeID == localID || (!voter && ownerNodeID == executorID)
}

// localExecutorAuthorityID is the mesh identity under which this hub's own
// executor is enrolled. It is empty for a Hub outside a mesh.
func (s *Server) localExecutorAuthorityID() string {
	if s.ordered != nil {
		return s.ordered.id
	}
	return ""
}
