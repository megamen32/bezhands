package hub

import (
	"context"
	"time"

	meshcore "github.com/megamen32/mesh-core/bindings/go"
)

// vouchForNode tells the mesh daemon, for as long as this process runs, that it
// does. It writes no log: a journal on a stopped disk would silence it.
func vouchForNode(ctx context.Context, mesh *meshcore.Client) {
	ticker := time.NewTicker(orderedReadyEvery)
	defer ticker.Stop()
	for {
		call, cancel := context.WithTimeout(ctx, orderedReadyEvery)
		_ = mesh.Ready(call, orderedYieldAfter, orderedHangRestart)
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
