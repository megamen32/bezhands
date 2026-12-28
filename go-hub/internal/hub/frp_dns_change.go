package hub

import (
	"context"
	"errors"
	"slices"
	"time"
)

// ChangeFRPDNS changes one IPv4 address at the locally configured pool name.
// The caller coordinates writers on different nodes. No join invokes removal.
func ChangeFRPDNS(ctx context.Context, action, address string) (string, error) {
	if (action != "remove_a" && action != "append_a") || !validFRPRelayIPv4(address) {
		return "unknown", errors.New("invalid DNS address operation")
	}
	provider, err := frpDNSPublisherFromEnv(nil)
	if err != nil {
		return "unknown", err
	}
	p, ok := provider.(frpDNSHelper)
	if !ok {
		return "unknown", errors.New("provider requires whole RRset replacement")
	}
	ctx, cancel := context.WithTimeout(ctx, 150*time.Second)
	defer cancel()
	select {
	case frpDNSPublication <- struct{}{}:
		defer func() { <-frpDNSPublication }()
	case <-ctx.Done():
		return "unknown", ctx.Err()
	}
	read := func() ([]string, bool) {
		readCtx, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		r, e := p.callLocked(readCtx, "read_a_pool", "")
		if e != nil || !r.OK || r.Values == nil {
			return nil, false
		}
		for _, ip := range r.Values {
			if !validFRPRelayIPv4(ip) {
				return nil, false
			}
		}
		return r.Values, true
	}
	before, ok := read()
	if !ok {
		return "unknown", nil
	}
	remove := action == "remove_a"
	if slices.Contains(before, address) != remove {
		return "already", nil
	}
	if remove {
		if !slices.ContainsFunc(before, func(ip string) bool { return ip != address }) {
			return "last_address", nil
		}
		p.env = append(p.env, "GPTADMIN_FRP_DNS_ALLOW_REMOVE=1")
	}
	writeCtx, stop := context.WithTimeout(ctx, 90*time.Second)
	reply, writeErr := p.callLocked(writeCtx, action, address)
	stop()
	after, ok := read()
	if !ok || len(after) == 0 || slices.Contains(after, address) == remove {
		return "unknown", nil
	}
	for _, ip := range before {
		if ip != address && !slices.Contains(after, ip) {
			return "unknown", nil
		}
	}
	if writeErr == nil {
		if !reply.OK || reply.Value != address {
			return "unknown", nil
		}
		if reply.Changed != nil && !*reply.Changed {
			return "already", nil
		}
	}
	return "done", nil
}
