package hub

import (
	"fmt"
	"sync"
	"time"
)

// A client that the network keeps refusing looks the same in discover as one
// that is switched off. After ten minutes its card says why.
const (
	memberTroubleShown = 10 * time.Minute
	memberTroubleFresh = 2 * time.Minute // a client silent for longer is simply away

	troubleRights = "rights" // it does not take the network's current rights
	troubleQueue  = "queue"  // it is not given its commands
)

type memberTrouble struct {
	Since, Last time.Time
	Reason      string
	// Mark tells a new trouble from the old one going on.
	Mark uint64
}

type memberTroubles struct {
	mu   sync.Mutex
	rows map[[2]string]memberTrouble
}

func (m *memberTroubles) note(target, kind, reason string, mark uint64, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := [2]string{target, kind}
	row, known := m.rows[key]
	if !known || row.Mark != mark || now.Sub(row.Last) > memberTroubleFresh {
		row = memberTrouble{Since: now, Mark: mark}
	}
	row.Last, row.Reason = now, reason
	if m.rows == nil {
		m.rows = map[[2]string]memberTrouble{}
	}
	m.rows[key] = row
}

func (m *memberTroubles) clear(target, kind string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, [2]string{target, kind})
}

// text is the line for the client's card, empty while there is nothing to say.
func (m *memberTroubles) text(target string, now time.Time) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, kind := range []string{troubleQueue, troubleRights} {
		row, known := m.rows[[2]string{target, kind}]
		if known && row.Last.Sub(row.Since) >= memberTroubleShown && now.Sub(row.Last) <= memberTroubleFresh {
			return fmt.Sprintf("for %d min: %s", int(now.Sub(row.Since).Minutes()), row.Reason)
		}
	}
	return ""
}

// noteMemberRights follows one heartbeat: a client may lag for a moment, but
// one that stays on the same generation does not take the network's rights.
func (s *Server) noteMemberRights(target string, held, current uint64) {
	if held >= current {
		s.memberTroubles.clear(target, troubleRights)
		return
	}
	s.memberTroubles.note(target, troubleRights, fmt.Sprintf(
		"the client does not take the network's current rights (it holds generation %d, the network is at %d); its log names the reason", held, current), held, s.now())
}

func memberQueueRefusal(member *nodeMember) string {
	if member.State == nodeStateJoining {
		return "the client gets no commands: it has not received the network's rights yet"
	}
	return "the client gets no commands: it does not match its enrollment, join it again"
}
