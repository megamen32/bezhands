package hub

import "errors"

type contentUsage struct {
	bytes   int64
	sources int
}

type contentQuota struct {
	principal contentUsage
	shared    contentUsage
}

type contentReclaimSource struct {
	id, principal string
	bytes         int64
}

func (u contentUsage) exceeds(limit contentUsage, incoming int64) bool {
	return u.bytes+incoming > limit.bytes || u.sources >= limit.sources
}

// planContentReclaim takes only eligible automatic sources, oldest first.
// The principal quota can only be paid down by that principal's own cache.
// The shared quota takes the oldest remaining cache entries, regardless of
// principal. On failure no entries are returned for eviction.
func planContentReclaim(principal string, incoming int64, usage, limits contentQuota, candidates []contentReclaimSource) ([]contentReclaimSource, error) {
	var reclaim []contentReclaimSource
	remove := func(source contentReclaimSource) {
		reclaim = append(reclaim, source)
		usage.shared.bytes -= source.bytes
		usage.shared.sources--
		if source.principal == principal {
			usage.principal.bytes -= source.bytes
			usage.principal.sources--
		}
	}
	var ownPrefix int
	for ownPrefix < len(candidates) && usage.principal.exceeds(limits.principal, incoming) {
		source := candidates[ownPrefix]
		if source.principal == principal {
			remove(source)
		}
		ownPrefix++
	}
	if usage.principal.bytes+incoming > limits.principal.bytes {
		return nil, errors.New("principal content byte limit reached")
	}
	if usage.principal.sources >= limits.principal.sources {
		return nil, errors.New("principal content source limit reached")
	}
	for i, source := range candidates {
		if !usage.shared.exceeds(limits.shared, incoming) {
			break
		}
		if i >= ownPrefix || source.principal != principal {
			remove(source)
		}
	}
	if usage.shared.exceeds(limits.shared, incoming) {
		return nil, errors.New("global content storage limit reached")
	}
	return reclaim, nil
}
