package hub

import (
	"fmt"
	"sync"
	"time"
)

// A client that the network keeps refusing looks the same in discover as one
// that is switched off. After ten minutes its card says why.
const (
	troubleLogin       = "login"
	troubleShell       = "shell"
	refusedIdentity    = "Хаб не подтвердил личность клиента. Проверьте регистрацию и повторите подключение."
	refusedAccess      = "Хаб отклонил вход. Проверьте права и регистрацию клиента."
	refusedWriter      = "Ведущий хаб изменился. Проверьте адрес ведущего и подключитесь заново."
	refusedRights      = "Клиент не получил действующие права. Проверьте связь с ведущим хабом и обновите права."
	memberTroubleShown = 10 * time.Minute
	memberTroubleFresh = 2 * time.Minute // a client silent for longer is simply away

	troubleRights = "rights" // it does not take the network's current rights
	troubleQueue  = "queue"  // it is not given its commands

	troubleChildren = "children" // some of its MCP servers are hidden; shown at once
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

// note reports whether this is a new trouble rather than the old one going on.
func (m *memberTroubles) note(target, kind, reason string, mark uint64, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := [2]string{target, kind}
	row, known := m.rows[key]
	begun := !known || row.Mark != mark || now.Sub(row.Last) > memberTroubleFresh
	if begun {
		row = memberTrouble{Since: now, Mark: mark}
	}
	row.Last, row.Reason = now, reason
	if m.rows == nil {
		m.rows = map[[2]string]memberTrouble{}
	}
	m.rows[key] = row
	return begun
}

func (m *memberTroubles) lasts(target, kind string, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, known := m.rows[[2]string{target, kind}]
	return known && row.Last.Sub(row.Since) >= memberTroubleShown && now.Sub(row.Last) <= memberTroubleFresh
}

func (m *memberTroubles) clear(target, kind string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, [2]string{target, kind})
}

// Only the authenticated target and fixed messages reach the inventory.
func (m *memberTroubles) showRefusal(row map[string]any, target string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, kind := range []string{troubleLogin, troubleShell, troubleQueue, troubleRights} {
		issue, ok := m.rows[[2]string{target, kind}]
		if !ok || issue.Last.Sub(issue.Since) < memberTroubleShown || now.Sub(issue.Last) > memberTroubleFresh {
			continue
		}
		reason := issue.Reason
		if kind == troubleRights {
			reason = refusedRights
		}
		if kind == troubleQueue {
			reason = refusedAccess
		}
		row["status"] = "отказано"
		row["status_reason"] = reason
		row["refused_since"] = issue.Since.UTC().Format(time.RFC3339)
		return
	}
}

// An enrolled node can lose its lease before the warning threshold. Only
// inventory administrators see this display-only row; never add a route.
func (m *memberTroubles) includeUnrouted(servers []map[string]any, now time.Time) []map[string]any {
	m.mu.Lock()
	var targets []string
	for key, issue := range m.rows {
		if key[1] == troubleLogin && key[0] != "" && now.Sub(issue.Last) <= memberTroubleFresh {
			targets = append(targets, key[0])
		}
	}
	m.mu.Unlock()
next:
	for _, target := range targets {
		for _, server := range servers {
			if server["server_id"] == target {
				continue next
			}
		}
		row := map[string]any{"server_id": target, "kind": "virtual_shell", "name": target}
		m.showRefusal(row, target, now)
		if row["refused_since"] != nil {
			servers = append(servers, row)
		}
	}
	return servers
}

// text is the line for the client's card, empty while there is nothing to say.
func (m *memberTroubles) text(target string, now time.Time) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, kind := range []string{troubleQueue, troubleRights, troubleSigning} {
		row, known := m.rows[[2]string{target, kind}]
		if known && row.Last.Sub(row.Since) >= memberTroubleShown && now.Sub(row.Last) <= memberTroubleFresh {
			return fmt.Sprintf("for %d min: %s", int(now.Sub(row.Since).Minutes()), row.Reason)
		}
	}
	if row, known := m.rows[[2]string{target, troubleChildren}]; known && now.Sub(row.Last) <= memberTroubleFresh {
		return row.Reason
	}
	return ""
}

// A machine asks for commands every few seconds. One refusal can be a change of
// coordinator; a machine refused for longer would only pile commands up and run
// them all at once later.
const (
	queueRefusedAfter = 10 * time.Second
	queueRefusedFresh = 30 * time.Second
)

// queueRefusedNow says why this machine is not given its commands at present.
func (m *memberTroubles) queueRefusedNow(target string, now time.Time) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, known := m.rows[[2]string{target, troubleQueue}]
	if !known || row.Last.Sub(row.Since) < queueRefusedAfter || now.Sub(row.Last) > queueRefusedFresh {
		return ""
	}
	return row.Reason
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
