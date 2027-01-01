package node

import (
	"context"
	"net"

	"github.com/megamen32/gptadmin/go-hub/internal/hub"
	shell "github.com/megamen32/gptadmin/go-shellmcp/runtime"
)

func Run(ctx context.Context, listener net.Listener, cfg hub.Config, executorConfig shell.Config) error {
	return RunWithDirect(ctx, listener, false, cfg, executorConfig, nil, nil)
}
