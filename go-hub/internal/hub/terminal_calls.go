package hub

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"time"
)

// A live terminal call goes to the executor that polls this Hub and is answered
// by it. It leaves no task record and no history: what a caller types travels
// in memory from the caller to the terminal and is stored nowhere. The Hub
// holds a call only while it waits for the answer, so terminal traffic cannot
// make the Hub grow.

const (
	terminalCallIDPrefix   = "tcall_"
	terminalCallTimeout    = 45 * time.Second
	terminalCallsPerServer = 64
)

var terminalToolNames = map[string]bool{
	"terminal_open": true, "terminal_write": true, "terminal_read": true,
	"terminal_resize": true, "terminal_close": true, "terminal_list": true,
}

func isTerminalTool(name string) bool { return terminalToolNames[name] }

type terminalCall struct {
	id     string
	server string
	tool   string
	args   map[string]any
	origin any
	answer chan terminalAnswer
}

type terminalAnswer struct {
	result  any
	failure any
}

func terminalToolDefinitions() []map[string]any {
	session := map[string]any{"type": "string", "description": "Session id returned by terminal_open"}
	side := func(text string) map[string]any {
		return map[string]any{"type": "integer", "minimum": 1, "maximum": 1000, "description": text}
	}
	return []map[string]any{
		{"name": "terminal_open", "description": "Open a live terminal on this host and return its session_id. The session stays on the host until it is closed, its program exits, or nobody uses it for the idle time. Needs the same rights as shell_exec.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
				"argv": map[string]any{"type": "array", "minItems": 1, "maxItems": 256, "items": map[string]any{"type": "string"}, "description": "Program and literal arguments; the default is the login shell"},
				"cwd":  map[string]any{"type": []string{"string", "null"}},
				"cols": side("Width in columns; 80 when omitted"),
				"rows": side("Height in rows; 24 when omitted")},
				"additionalProperties": false}},
		{"name": "terminal_write", "description": "Type into a live terminal. Send data with \\r for Enter, \\u0003 for Ctrl-C and \\u001b for Escape. A program that asks for input answers to this.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
				"session_id": session,
				"data":       map[string]any{"type": "string", "description": "Text to type, control characters included; at most 65536 bytes"},
				"data_b64":   map[string]any{"type": "string", "description": "Raw bytes as base64, for input that is not text"}},
				"required": []string{"session_id"}, "additionalProperties": false}},
		{"name": "terminal_read", "description": "Read the output of a live terminal from an offset. Pass the next_offset of the previous read to continue; omit offset to start at the oldest kept output. With wait_ms the call returns as soon as there is new output. encoding is utf8 for text and base64 for bytes that are not text. skipped_bytes is output that was dropped from the bounded buffer before the offset. closed is true once the program has exited or the terminal was closed; a closed terminal still returns what it kept.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
				"session_id": session,
				"offset":     map[string]any{"type": "integer", "minimum": 0, "description": "Where to read from; 0 is the start of the session"},
				"wait_ms":    map[string]any{"type": "integer", "minimum": 0, "maximum": 30000, "description": "How long to wait for new output"},
				"max_bytes":  map[string]any{"type": "integer", "minimum": 1, "maximum": 262144, "description": "Most bytes to return; 65536 when omitted"}},
				"required": []string{"session_id"}, "additionalProperties": false}},
		{"name": "terminal_resize", "description": "Change the size of a live terminal. A program that draws (top, vim) follows the new size.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
				"session_id": session, "cols": side("Width in columns"), "rows": side("Height in rows")},
				"required": []string{"session_id", "cols", "rows"}, "additionalProperties": false}},
		{"name": "terminal_close", "description": "Close a live terminal and the programs in it.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"session_id": session},
				"required": []string{"session_id"}, "additionalProperties": false}},
		{"name": "terminal_list", "description": "List the live terminals of this host with their session ids, sizes and whether they have exited.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}},
	}
}

// terminalAuditArguments is what the Hub may record about a terminal call:
// the routing and size fields, never what was typed or read.
func terminalAuditArguments(args map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range args {
		if key != "data" && key != "data_b64" {
			out[key] = value
		}
	}
	return out
}

// callTerminal queues one terminal call for the executor of a shell target and
// waits for its answer.
func (s *Server) callTerminal(r *http.Request, target, tool string, args map[string]any) (map[string]any, int) {
	server := canonicalShellQueueName(strings.TrimPrefix(target, "shell:"))
	if server == "" {
		return map[string]any{"server_id": target, "status": "failed", "error": "a live terminal needs a shell target"}, http.StatusBadRequest
	}
	var seed [12]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return map[string]any{"server_id": target, "status": "failed", "error": "terminal call identity is unavailable", "executed": false}, http.StatusInternalServerError
	}
	var caller *taskCaller
	if r != nil {
		caller = taskCallerFromRequest(r)
	}
	call := &terminalCall{id: terminalCallIDPrefix + hex.EncodeToString(seed[:]), server: server, tool: tool, args: args,
		origin: executionOriginForCaller(caller), answer: make(chan terminalAnswer, 1)}
	s.mu.Lock()
	if s.terminalCalls == nil {
		s.terminalCalls, s.terminalQueues = map[string]*terminalCall{}, map[string][]string{}
	}
	waiting := 0
	for _, id := range s.terminalQueues[server] {
		if s.terminalCalls[id] != nil {
			waiting++
		}
	}
	if waiting >= terminalCallsPerServer {
		s.mu.Unlock()
		return map[string]any{"server_id": target, "status": "failed", "error": "too many terminal calls are waiting for this machine", "executed": false}, http.StatusTooManyRequests
	}
	s.terminalCalls[call.id] = call
	s.terminalQueues[server] = append(s.terminalQueues[server], call.id)
	s.cond.Broadcast()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.terminalCalls, call.id)
		s.terminalQueues[server] = slices.DeleteFunc(s.terminalQueues[server], func(id string) bool { return id == call.id })
		s.mu.Unlock()
	}()
	var cancelled <-chan struct{}
	if r != nil {
		cancelled = r.Context().Done()
	}
	select {
	case answer := <-call.answer:
		if answer.failure != nil {
			return map[string]any{"server_id": target, "status": "failed", "error": answer.failure}, http.StatusOK
		}
		return map[string]any{"server_id": target, "status": "completed", "response": answer.result}, http.StatusOK
	case <-time.After(terminalCallTimeout):
		return map[string]any{"server_id": target, "status": "failed", "outcome": "unknown",
			"error": "the machine did not answer this terminal call in time; read the terminal output before trying again"}, http.StatusGatewayTimeout
	case <-cancelled:
		return map[string]any{"server_id": target, "status": "failed", "error": "the caller went away before the machine answered"}, http.StatusGatewayTimeout
	}
}

// offerTerminalCallLocked hands one waiting terminal call to a polling
// executor. The caller holds s.mu.
func (s *Server) offerTerminalCallLocked(w http.ResponseWriter, name string) bool {
	server := canonicalShellQueueName(name)
	queue := s.terminalQueues[server]
	for len(queue) > 0 {
		call := s.terminalCalls[queue[0]]
		queue = queue[1:]
		if call == nil {
			continue // its caller gave up before the executor came back
		}
		s.terminalQueues[server] = queue
		writeJSON(w, http.StatusOK, map[string]any{"id": call.id, "server": server, "tool_name": call.tool, "arguments": call.args, "execution_origin": call.origin})
		return true
	}
	s.terminalQueues[server] = queue
	return false
}

// terminalQueueResult hands the answer of an executor to the waiting caller.
func (s *Server) terminalQueueResult(w http.ResponseWriter, r *http.Request, name, id string, result, failure any) {
	s.mu.Lock()
	call := s.terminalCalls[id]
	owned := call != nil && call.server == canonicalShellQueueName(name) && s.executorOwnsQueueCredentialLocked(r, call.server)
	s.mu.Unlock()
	if !owned {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": "unknown terminal call"})
		return
	}
	select {
	case call.answer <- terminalAnswer{result: result, failure: failure}:
	default:
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
