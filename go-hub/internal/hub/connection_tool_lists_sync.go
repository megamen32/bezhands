package hub

import (
	"errors"
	"net/http"
)

func (s *Server) storeSettingsLocked(undo func()) (error, int) {
	if err := s.saveRegistryStateLocked(); err != nil {
		undo()
		return errors.New("failed to persist settings"), http.StatusInternalServerError
	}
	return nil, http.StatusOK
}
