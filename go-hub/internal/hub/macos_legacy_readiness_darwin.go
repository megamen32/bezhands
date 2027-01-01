//go:build darwin

package hub

import (
	"strings"
	"time"
)

// LegacyClientReplacementReady requires an authenticated queue poll by the
// current embedded executor. An enrolled Full also needs a fresh authenticated
// heartbeat to the writer, not merely an HTTP health response from the seed.
func (s *Server) LegacyClientReplacementReady(name string, started, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	agent := s.agents["shell:"+name]
	member := s.membershipModeLocked() == "member"
	remoteSeed := s.cfg.NodeSeedURL != "" && strings.TrimRight(s.cfg.NodeSeedURL, "/") != strings.TrimRight(s.cfg.PublicOrigin, "/")
	if s.drainingPolls || s.stoppingPolls || agent == nil || agent.Status != "online" ||
		s.localCommandPollAt < started.UnixNano() ||
		now.Sub(time.Unix(0, s.localCommandPollAt)) > time.Duration(s.hubSettingIntLocked("mcp_offline_after_seconds"))*time.Second {
		return false
	}
	if !member && !remoteSeed {
		return s.ordered == nil || s.ordered.coordinator()
	}
	at := s.memberReadyHeartbeat.Load()
	return at != 0 && at >= started.UnixNano() && now.Sub(time.Unix(0, at)) < 2*s.memberHeartbeatInterval() && s.memberProblem.Load() == nil
}
