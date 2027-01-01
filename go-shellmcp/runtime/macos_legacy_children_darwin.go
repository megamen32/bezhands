//go:build darwin

package runtime

import "github.com/megamen32/gptadmin/go-shellmcp/internal/supervisor"

type LegacyChild = supervisor.Agent

func LoadLegacyChildren(path string) ([]LegacyChild, error) {
	return supervisor.LoadAgents(path)
}
