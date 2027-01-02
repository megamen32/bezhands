package hub

import "github.com/megamen32/gptadmin/go-hub/internal/executorcutover"

// CheckStandaloneAuthority refuses former ordered state before a listener
// or a writable auth store is opened.
func (cfg Config) CheckStandaloneAuthority() error {
	return executorcutover.Check(cfg.MeshMode, cfg.ConfigDir, cfg.OrderedConfigFile)
}
