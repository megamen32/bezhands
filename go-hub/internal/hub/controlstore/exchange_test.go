package controlstore

import "context"

// antiEntropy exchanges only digests first, then pulls records newer than the
// local copy in both directions. A peer may be unreachable without blocking
// local writes or reads.
func antiEntropy(ctx context.Context, local, peer *OrderedLwwStore) error {
	ld, err := local.Digests(ctx)
	if err != nil {
		return err
	}
	pd, err := peer.Digests(ctx)
	if err != nil {
		return err
	}
	requestPeer := MissingDigests(ld, pd)
	requestLocal := MissingDigests(pd, ld)
	fromPeer, err := peer.Pull(ctx, requestPeer)
	if err != nil {
		return err
	}
	fromLocal, err := local.Pull(ctx, requestLocal)
	if err != nil {
		return err
	}
	if err = local.Merge(ctx, fromPeer); err != nil {
		return err
	}
	return peer.Merge(ctx, fromLocal)
}

