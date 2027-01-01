//go:build darwin

package server

import (
	"errors"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/supervisor"
)

// AdoptLegacyChildren is only called by the embedded macOS Full. It is not
// registered on any MCP or HTTP surface.
func (s *Server) AdoptLegacyChildren(plan func([]supervisor.Agent) ([]supervisor.Agent, error), retire func() error) error {
	s.mcpManageMu.Lock()
	defer s.mcpManageMu.Unlock()
	existing := s.supervisor.Agents()
	for i := range existing {
		agent := &existing[i]
		// The planning function needs presence, never the secret value.
		if agent.EnvCredential != "" {
			binding, err := supervisor.ProtectedEnvironmentBinding(*agent)
			if err == nil {
				_, err = s.oauthManager.Environment(agent.EnvCredential, agent.Ref, binding)
			}
			if err != nil {
				agent.EnvCredential = ""
			}
		}
		if agent.HeaderCredential != "" {
			if _, err := s.oauthManager.Headers(agent.HeaderCredential, agent.Ref, agent.URL); err != nil {
				agent.HeaderCredential = ""
			}
		}
	}
	additions, err := plan(existing)
	if err != nil {
		return err
	}
	finish, err := s.supervisor.AdoptLegacy(additions)
	if err != nil {
		return err
	}
	if err = retire(); err != nil {
		return errors.Join(err, finish(false))
	}
	return finish(true)
}
