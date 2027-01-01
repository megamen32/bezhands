package supervisor

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
)

// AdoptLegacy adds a batch without replacing existing definitions. The caller
// serializes registry mutations until the returned callback commits or rolls back.
func (m *Manager) AdoptLegacy(additions []Agent) (func(bool) error, error) {
	if len(additions) == 0 {
		return func(bool) error { return nil }, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.configPath == "" {
		return nil, errors.New("full has no durable MCP registry")
	}
	normalized := make(map[string]Agent, len(additions))
	for _, agent := range additions {
		agent = normalizeAgent(agent)
		_, existing := m.agents[agent.Ref]
		_, duplicate := normalized[agent.Ref]
		if existing || duplicate || validateAgent(agent) != nil {
			return nil, fmt.Errorf("cannot adopt MCP %q in full", agent.Ref)
		}
		normalized[agent.Ref] = cloneAgent(agent)
	}
	prior, err := os.Lstat(m.configPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var saved string
	if prior != nil {
		if !prior.Mode().IsRegular() {
			return nil, errors.New("full MCP registry is not a regular file")
		}
		if _, err := LoadAgents(m.configPath); err != nil {
			return nil, errors.New("full MCP registry cannot be read")
		}
		stage, err := os.MkdirTemp(filepath.Dir(m.configPath), ".legacy-registry-")
		if err != nil {
			return nil, err
		}
		saved = filepath.Join(stage, "registry")
		if err := os.Link(m.configPath, saved); err != nil {
			os.Remove(stage)
			return nil, err
		}
	}
	revisions := func() map[string]string {
		result := make(map[string]string, len(m.agents))
		for ref, agent := range m.agents {
			result[ref] = ConfigRevision(agent)
		}
		return result
	}
	before := revisions()
	removeAdded := func() {
		for ref := range normalized {
			delete(m.agents, ref)
		}
	}
	for ref, agent := range normalized {
		m.agents[ref] = agent
	}
	if err := m.persistLocked(); err != nil {
		removeAdded()
		discardLegacyRegistry(saved)
		return nil, err
	}
	return func(commit bool) error {
		if commit {
			discardLegacyRegistry(saved)
			return nil
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		// Restore only this transaction's adopted definitions. Independent
		// registry writes may already have been acknowledged during retirement.
		removed := make(map[string]Agent, len(normalized))
		for ref := range normalized {
			if agent, ok := m.agents[ref]; ok {
				removed[ref] = agent
			}
		}
		removeAdded()
		var err error
		switch {
		case !maps.Equal(before, revisions()):
			err = m.persistLocked()
		case saved != "":
			err = os.Rename(saved, m.configPath)
		default:
			err = os.Remove(m.configPath)
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
		}
		if err != nil {
			for ref, agent := range removed {
				m.agents[ref] = agent
			}
			return err
		}
		discardLegacyRegistry(saved)
		return nil
	}, nil
}

func discardLegacyRegistry(saved string) {
	if saved != "" {
		_ = os.Remove(saved)
		_ = os.Remove(filepath.Dir(saved))
	}
}
