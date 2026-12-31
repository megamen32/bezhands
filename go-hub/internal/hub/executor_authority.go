package hub

// A reader does not own the writer’s queues.
func (s *Server) servesExecutorQueues() bool {
	return s.cfg.AuthMode != "reader"
}
