//go:build darwin

package server

import (
	"errors"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/supervisor"
)

// AdoptLegacyChildren is only called by the embedded macOS Full. It is not
// registered on any MCP or HTTP surface.
func (s *Server) AdoptLegacyChildren(plan func([]supervisor.Agent, map[string]bool) ([]supervisor.Agent, error), retire func() error) error {
	s.mcpManageMu.Lock()
	defer s.mcpManageMu.Unlock()
	existing := s.supervisor.Agents()
	unavailable := make(map[string]bool)
	for _, agent := range existing {
		// Record usability separately from the configuration. The planner
		// needs presence, never the secret value, and must distinguish an
		// unavailable credential from a definition that does not need one.
		if agent.EnvCredential != "" {
			binding, err := supervisor.ProtectedEnvironmentBinding(agent)
			if err == nil && s.oauthManager != nil {
				_, err = s.oauthManager.Environment(agent.EnvCredential, agent.Ref, binding)
			}
			if err != nil || s.oauthManager == nil {
				unavailable[agent.Ref] = true
			}
		}
		if agent.HeaderCredential != "" {
			if s.oauthManager == nil {
				unavailable[agent.Ref] = true
			} else if _, err := s.oauthManager.Headers(agent.HeaderCredential, agent.Ref, agent.URL); err != nil {
				unavailable[agent.Ref] = true
			}
		}
		if agent.OAuth != nil && (s.oauthManager == nil ||
			!s.oauthManager.HasUsableLegacyAuthorization(agent.Ref, agent.URL, *agent.OAuth)) {
			unavailable[agent.Ref] = true
		}
	}
	additions, err := plan(existing, unavailable)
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
