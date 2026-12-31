package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/aymanbagabas/go-pty"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/calljournal"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/hub"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/redact"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/shell"
)

// A live terminal is a pseudo terminal on this machine. The session lives here,
// so a broken link to the Hub never loses it; the Hub only forwards calls.
// Output is kept in a bounded buffer and read by offset. What is typed is never
// written anywhere: the call journal records the start and the end of a
// session, nothing in between.

const (
	terminalCallIDPrefix  = "tcall_"  // a Hub call that leaves no task record
	terminalBufferBytes   = 256 << 10 // output kept per session
	terminalMaxSessions   = 16        // per machine, finished ones are freed first
	terminalMaxWriteBytes = 64 << 10  // input per terminal_write
	terminalReadBytes     = 64 << 10  // output per terminal_read unless the caller asks for more
	terminalMaxWait       = 30 * time.Second
	terminalMaxSide       = 1000
	terminalMinIdle       = 5 * time.Second
	terminalDefaultIdle   = 15 * time.Minute
	terminalReapEvery     = 2 * time.Second
	terminalKillGrace     = 2 * time.Second
	terminalRemember      = 10 * time.Minute // a finished session stays readable this long
)

type terminalCallerKey struct{}

type terminalSession struct {
	id        string
	pty       pty.Pty
	cmd       *pty.Cmd
	startedAt time.Time
	closeOnce sync.Once

	mu       sync.Mutex
	notify   chan struct{}
	buf      []byte
	start    int64 // offset of buf[0]
	end      int64 // offset after the last byte read from the terminal
	cols     int
	rows     int
	exited   bool
	ended    bool // the journal record of its end is written
	endedAt  time.Time
	exitCode int
	reason   string
	lastUsed time.Time
	waiting  int // reads that wait for new output right now
}

func (t *terminalSession) closePTY() {
	t.closeOnce.Do(func() { _ = t.pty.Close() })
}

func (t *terminalSession) signalLocked() {
	close(t.notify)
	t.notify = make(chan struct{})
}

func (t *terminalSession) touch() {
	t.mu.Lock()
	t.lastUsed = time.Now()
	t.mu.Unlock()
}

// append keeps the last terminalBufferBytes of output and drops the rest.
func (t *terminalSession) append(data []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, data...)
	t.end += int64(len(data))
	if len(t.buf) > terminalBufferBytes {
		keep := terminalBufferBytes - terminalBufferBytes/4
		drop := len(t.buf) - keep
		t.buf = append(t.buf[:0], t.buf[drop:]...)
		t.start += int64(drop)
	}
	t.signalLocked()
}

func (t *terminalSession) readLoop() {
	chunk := make([]byte, 32<<10)
	for {
		n, err := t.pty.Read(chunk)
		if n > 0 {
			t.append(chunk[:n])
		}
		if err != nil {
			return
		}
	}
}

func (t *terminalSession) waitLoop(s *Server) {
	_ = t.cmd.Wait()
	code := 0
	if t.cmd.ProcessState != nil {
		code = t.cmd.ProcessState.ExitCode()
	}
	t.mu.Lock()
	t.exitCode = code
	t.mu.Unlock()
	s.finishTerminal(t, "exit")
	t.closePTY() // frees a reader that still waits on a pipe nobody writes to
}

// hangup closes the terminal. The kernel tells the session, and whatever
// ignores that is killed after a short grace.
func (t *terminalSession) hangup() {
	t.closePTY()
	time.AfterFunc(terminalKillGrace, func() {
		if t.cmd.Process != nil {
			_ = t.cmd.Process.Kill()
		}
	})
}

// completeRunes is the length of data without a rune cut in half at its end.
func completeRunes(data []byte) int {
	n := len(data)
	if n == 0 {
		return 0
	}
	i := n - 1
	for i > 0 && !utf8.RuneStart(data[i]) {
		i--
	}
	if utf8.FullRune(data[i:]) {
		return n
	}
	return i
}

func terminalString(args map[string]any, key string) string {
	text, _ := args[key].(string)
	return text
}

func terminalArgv(args map[string]any) ([]string, error) {
	raw, given := args["argv"]
	if !given || raw == nil {
		if runtime.GOOS == "windows" {
			return []string{"cmd.exe"}, nil
		}
		if program := strings.TrimSpace(os.Getenv("SHELL")); program != "" {
			return []string{program}, nil
		}
		return []string{"/bin/sh"}, nil
	}
	items, ok := raw.([]any)
	if !ok || len(items) == 0 || len(items) > 256 {
		return nil, errors.New("terminal argv must be an array of 1 to 256 strings")
	}
	argv := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok || text == "" || strings.ContainsRune(text, 0) {
			return nil, errors.New("terminal argv entries must be non-empty strings without NUL")
		}
		argv = append(argv, text)
	}
	return argv, nil
}

func terminalSide(args map[string]any, key string, fallback int) int {
	if n := intAny(args[key]); n > 0 {
		return min(n, terminalMaxSide)
	}
	return fallback
}

func (s *Server) findTerminal(args map[string]any) (*terminalSession, error) {
	id := terminalString(args, "session_id")
	s.terminalMu.Lock()
	session := s.terminals[id]
	s.terminalMu.Unlock()
	if session == nil {
		return nil, fmt.Errorf("unknown terminal session %q; open one with terminal_open or look at terminal_list", id)
	}
	return session, nil
}

func (s *Server) terminalOpen(ctx context.Context, args map[string]any) (map[string]any, error) {
	argv, err := terminalArgv(args)
	if err != nil {
		return nil, err
	}
	if err := shell.ImplicitRootExecutionError(shell.Request{DefaultUser: s.cfg.DefaultUser}); err != nil {
		return nil, err
	}
	// An executor that runs as root hands the terminal to its default user,
	// exactly like it does for an ordinary command.
	if user := s.cfg.DefaultUser; runtime.GOOS != "windows" && user != "" && user != "root" && os.Geteuid() == 0 {
		argv = append([]string{"sudo", "-H", "-u", user, "--"}, argv...)
	}
	cols, rows := terminalSide(args, "cols", 80), terminalSide(args, "rows", 24)
	cwd := terminalString(args, "cwd")
	if cwd == "" {
		cwd = s.cfg.DefaultCwd
	}
	if err := s.reserveTerminalSlot(); err != nil {
		return nil, err
	}
	handle, err := pty.New()
	if err != nil {
		return nil, fmt.Errorf("terminal: %w", err)
	}
	if err := handle.Resize(cols, rows); err != nil {
		_ = handle.Close()
		return nil, fmt.Errorf("terminal size: %w", err)
	}
	cmd := handle.Command(argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	if err := cmd.Start(); err != nil {
		_ = handle.Close()
		return nil, fmt.Errorf("terminal start: %w", err)
	}
	session := &terminalSession{id: newTerminalID(), pty: handle, cmd: cmd, startedAt: time.Now(),
		notify: make(chan struct{}), cols: cols, rows: rows, lastUsed: time.Now()}
	s.terminalMu.Lock()
	s.terminals[session.id] = session
	s.terminalMu.Unlock()
	go session.readLoop()
	go session.waitLoop(s)
	if s.calls.Enabled() {
		caller, _ := ctx.Value(terminalCallerKey{}).(calljournal.Caller)
		kept, cut := calljournal.Trim(redact.Arguments(withoutRouting(args)), s.callRequestBytes())
		s.calls.Start(calljournal.Call{ID: session.id, At: time.Now().UnixMilli(), Tool: "terminal_open", Caller: caller, Args: calljournal.EncodeArgs(kept), Cut: cut})
	}
	return map[string]any{"session_id": session.id, "cols": cols, "rows": rows, "idle_seconds": s.terminalIdle.Load()}, nil
}

// reserveTerminalSlot frees the oldest finished session when the machine is
// full, and refuses when every session is still running.
func (s *Server) reserveTerminalSlot() error {
	s.terminalMu.Lock()
	full := len(s.terminals) >= terminalMaxSessions
	var finished *terminalSession
	if full {
		for _, candidate := range s.terminals {
			candidate.mu.Lock()
			ended, started := candidate.ended, candidate.startedAt
			candidate.mu.Unlock()
			if ended && (finished == nil || started.Before(finished.startedAt)) {
				finished = candidate
			}
		}
	}
	s.terminalMu.Unlock()
	if !full {
		return nil
	}
	if finished == nil {
		return fmt.Errorf("this machine already has %d terminals; close one first", terminalMaxSessions)
	}
	s.dropTerminal(finished)
	return nil
}

func (s *Server) terminalWrite(args map[string]any) (map[string]any, error) {
	session, err := s.findTerminal(args)
	if err != nil {
		return nil, err
	}
	var data []byte
	if encoded := terminalString(args, "data_b64"); encoded != "" {
		if data, err = base64.StdEncoding.DecodeString(encoded); err != nil {
			return nil, errors.New("terminal data_b64 is not base64")
		}
	} else {
		data = []byte(terminalString(args, "data"))
	}
	if len(data) == 0 {
		return nil, errors.New("terminal_write needs data or data_b64")
	}
	if len(data) > terminalMaxWriteBytes {
		return nil, fmt.Errorf("terminal_write takes at most %d bytes per call", terminalMaxWriteBytes)
	}
	session.touch()
	if _, err := session.pty.Write(data); err != nil {
		return nil, fmt.Errorf("terminal write: %w", err)
	}
	return map[string]any{"session_id": session.id, "written": len(data)}, nil
}

func (s *Server) terminalRead(ctx context.Context, args map[string]any) (map[string]any, error) {
	session, err := s.findTerminal(args)
	if err != nil {
		return nil, err
	}
	wait := time.Duration(min(max(intAny(args["wait_ms"]), 0), int(terminalMaxWait/time.Millisecond))) * time.Millisecond
	limit := terminalReadBytes
	if n := intAny(args["max_bytes"]); n > 0 {
		limit = min(n, terminalBufferBytes)
	}
	offset := int64(max(intAny(args["offset"]), 0))
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		session.mu.Lock()
		session.lastUsed = time.Now()
		from := max(offset, session.start)
		available := session.end - from
		if available > 0 || session.exited || wait == 0 {
			response := map[string]any{"session_id": session.id, "cols": session.cols, "rows": session.rows,
				"next_offset": from, "skipped_bytes": from - offset, "closed": session.exited}
			if session.exited {
				response["exit_code"], response["close_reason"] = session.exitCode, session.reason
			}
			if available > 0 {
				n := min(available, int64(limit))
				data := session.buf[from-session.start : from-session.start+n]
				if n < available || !session.exited {
					data = data[:completeRunes(data)]
				}
				response["next_offset"] = from + int64(len(data))
				if utf8.Valid(data) {
					response["data"], response["encoding"] = string(data), "utf8"
				} else {
					response["data"], response["encoding"] = base64.StdEncoding.EncodeToString(data), "base64"
				}
			} else {
				response["data"], response["encoding"] = "", "utf8"
			}
			session.mu.Unlock()
			return response, nil
		}
		notify := session.notify
		session.waiting++
		session.mu.Unlock()
		select {
		case <-notify:
		case <-deadline.C:
			wait = 0 // answer with what there is: nothing new
		case <-ctx.Done():
			session.mu.Lock()
			session.waiting--
			session.mu.Unlock()
			return nil, ctx.Err()
		}
		session.mu.Lock()
		session.waiting--
		session.mu.Unlock()
	}
}

func (s *Server) terminalResize(args map[string]any) (map[string]any, error) {
	session, err := s.findTerminal(args)
	if err != nil {
		return nil, err
	}
	if intAny(args["cols"]) <= 0 || intAny(args["rows"]) <= 0 {
		return nil, errors.New("terminal_resize needs cols and rows")
	}
	cols, rows := terminalSide(args, "cols", 80), terminalSide(args, "rows", 24)
	session.touch()
	if err := session.pty.Resize(cols, rows); err != nil {
		return nil, fmt.Errorf("terminal resize: %w", err)
	}
	session.mu.Lock()
	session.cols, session.rows = cols, rows
	session.mu.Unlock()
	return map[string]any{"session_id": session.id, "cols": cols, "rows": rows}, nil
}

func (s *Server) terminalClose(args map[string]any) (map[string]any, error) {
	session, err := s.findTerminal(args)
	if err != nil {
		return nil, err
	}
	s.finishTerminal(session, "closed")
	return map[string]any{"session_id": session.id, "closed": true}, nil
}

func (s *Server) terminalList() map[string]any {
	s.terminalMu.Lock()
	open := make([]*terminalSession, 0, len(s.terminals))
	for _, session := range s.terminals {
		open = append(open, session)
	}
	s.terminalMu.Unlock()
	sessions := make([]map[string]any, 0, len(open))
	for _, session := range open {
		session.mu.Lock()
		sessions = append(sessions, map[string]any{"session_id": session.id, "cols": session.cols, "rows": session.rows,
			"started_at": session.startedAt.Unix(), "exited": session.exited})
		session.mu.Unlock()
	}
	return map[string]any{"sessions": sessions}
}

// finishTerminal ends a session and writes the journal record of its end,
// once. A finished session stays readable, so a reader still learns why it
// ended and can take the output it kept.
func (s *Server) finishTerminal(session *terminalSession, reason string) {
	session.mu.Lock()
	if session.reason == "" {
		session.reason = reason
	}
	running, first := !session.exited, !session.ended
	if running {
		// A reader that waits right now learns at once that the terminal is
		// closed; the real exit code replaces -1 when the program is gone.
		session.exited, session.exitCode = true, -1
	}
	code, why, out := session.exitCode, session.reason, session.end
	session.ended, session.endedAt = true, time.Now()
	session.signalLocked()
	session.mu.Unlock()
	if !first {
		return
	}
	if running {
		session.hangup()
	}
	if s.calls.Enabled() {
		end := calljournal.Outcome{ID: session.id, At: time.Now().UnixMilli(), MS: time.Since(session.startedAt).Milliseconds(), Out: out}
		if why == "exit" {
			end.Code = &code
		} else {
			end.Error = why
		}
		s.calls.End(end)
	}
}

// dropTerminal forgets a finished session and frees what it kept.
func (s *Server) dropTerminal(session *terminalSession) {
	s.terminalMu.Lock()
	delete(s.terminals, session.id)
	s.terminalMu.Unlock()
	session.mu.Lock()
	session.buf, session.start = nil, session.end
	session.mu.Unlock()
}

func (s *Server) reapIdleTerminals() {
	ticker := time.NewTicker(terminalReapEvery)
	defer ticker.Stop()
	for {
		select {
		case <-s.terminalStop:
			return
		case <-ticker.C:
			idle := time.Duration(s.terminalIdle.Load()) * time.Second
			now := time.Now()
			s.terminalMu.Lock()
			var unused, forgotten []*terminalSession
			for _, session := range s.terminals {
				session.mu.Lock()
				ended := session.ended
				quiet := session.waiting == 0 && now.Sub(session.lastUsed) > idle
				old := ended && now.Sub(session.endedAt) > terminalRemember
				session.mu.Unlock()
				switch {
				case old:
					forgotten = append(forgotten, session)
				case !ended && quiet:
					unused = append(unused, session)
				}
			}
			s.terminalMu.Unlock()
			for _, session := range unused {
				s.finishTerminal(session, "idle")
			}
			for _, session := range forgotten {
				s.dropTerminal(session)
			}
		}
	}
}

func (s *Server) closeTerminals() {
	if s.terminalStop != nil {
		s.terminalStopOnce.Do(func() { close(s.terminalStop) })
	}
	s.terminalMu.Lock()
	open := make([]*terminalSession, 0, len(s.terminals))
	for _, session := range s.terminals {
		open = append(open, session)
	}
	s.terminalMu.Unlock()
	for _, session := range open {
		s.finishTerminal(session, "closed")
		s.dropTerminal(session)
	}
}

func newTerminalID() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	return "term_" + hex.EncodeToString(raw[:])
}

// answerTerminalCall runs a terminal call of the Hub and answers it. The
// answer is sent once: a lost answer is never repeated, because repeating a
// write would type it twice.
func (s *Server) answerTerminalCall(ctx context.Context, q hub.QueueJob) {
	ctx = context.WithValue(ctx, terminalCallerKey{}, callerOf(q.ExecutionOrigin))
	result, err := s.callHubTool(ctx, q.ToolName, q.Arguments)
	body := map[string]any{"id": q.ID}
	if err != nil {
		body["error"] = map[string]any{"message": err.Error()}
	} else {
		body["result"] = result
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return
	}
	if _, err := s.hub.PostResultJSON(ctx, s.cfg.Name, q.ID, raw); err != nil {
		log.Printf("terminal answer for %s was not delivered: %v", q.ID, err)
	}
}
