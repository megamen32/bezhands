package hub

import (
	"log"
	"sync"
	"time"
)

const defaultChildSchemaLogInterval = time.Minute

// No caller, target, correlation ID or upstream text may become a key.
// Stage and reason have fixed vocabularies and status is a bounded HTTP code.
type childSchemaLogKey struct {
	stage, reason string
	status        int
}

type childSchemaLogWindow struct {
	mu   sync.Mutex
	end  time.Time
	seen map[childSchemaLogKey]struct{}
}

func validChildSchemaLogInterval(interval time.Duration) bool {
	return interval >= time.Second && interval <= time.Hour
}

func parseChildSchemaLogInterval(raw string) (time.Duration, bool) {
	if raw == "" {
		return defaultChildSchemaLogInterval, true
	}
	interval, err := time.ParseDuration(raw)
	if err != nil || !validChildSchemaLogInterval(interval) {
		return defaultChildSchemaLogInterval, false
	}
	return interval, true
}

func childSchemaLogDecision(now, end time.Time, interval time.Duration, seen bool) (newEnd time.Time, emit bool) {
	if !now.Before(end) {
		return now.Add(interval), true
	}
	return end, !seen
}

func (s *Server) logChildSchemaFailure(now time.Time, key childSchemaLogKey, correlation string) {
	window := &s.childSchemaLog
	window.mu.Lock()
	_, seen := window.seen[key]
	end, emit := childSchemaLogDecision(now, window.end, s.cfg.ChildSchemaLogInterval, seen)
	if end != window.end {
		window.end = end
		window.seen = make(map[childSchemaLogKey]struct{})
	}
	if emit {
		window.seen[key] = struct{}{}
	}
	window.mu.Unlock()
	if emit {
		log.Printf("child_schema_failure correlation_id=%s stage=%s reason_code=%s upstream_status=%d",
			correlation, key.stage, key.reason, key.status)
	}
}
