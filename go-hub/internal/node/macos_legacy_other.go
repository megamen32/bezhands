//go:build !darwin

package node

import (
	"context"

	"github.com/megamen32/gptadmin/go-hub/internal/hub"
	shell "github.com/megamen32/gptadmin/go-shellmcp/runtime"
)

// StartLegacyClientRetirement schedules reversible cleanup for a native macOS Full.
func StartLegacyClientRetirement(context.Context, hub.Config, shell.Config, *hub.Server, *shell.Server, string) func() {
	return func() {}
}
