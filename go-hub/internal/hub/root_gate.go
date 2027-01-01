package hub

import (
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/operationwire"
)

const (
	// taskAwaitingRoot is a command that is accepted and not yet queued.
	taskAwaitingRoot = "awaiting_root"

	rootWaitMessage = "Root waits for the owner, who has the request on their phone. The command starts by itself once they allow it. Do not send it again and do not look for another way to root: go on with other work and read this job id later."

	rootMaxRequests  = 256
	rootShownText    = 8 << 10
	rootSilentReason = "the owner did not answer within a day"
)

var errRootInOrder = errors.New("an ordered command cannot wait for the owner; send the root command on its own")

type rootGate struct {
	mu      sync.Mutex // memory
	write   sync.Mutex // one change of the stored state at a time
	sending sync.Mutex
	memory  *rootState
	// requests is guarded by Server.mu, like the jobs it points to.
	requests map[string]rootRequest
	// news is what the chats of answered requests were not told yet.
	news map[string][]wakeNews
	// modeChanges ends idle polls, so a client learns its new mode at once. It
	// is guarded by Server.mu too.
	modeChanges int
}

// rootAsksSetting tells a client to keep files and direct calls away from root.
// It goes with every job and every idle reply.
const rootAsksSetting = "root_asks"

func (s *Server) executorSettingsLocked(name string) map[string]any {
	settings := s.shellRuntimeSettingsLocked()
	state, err := s.loadRootState()
	settings[rootAsksSetting] = err != nil || state.asks(name)
	return settings
}

// rootRequest is one waiting command. Its id is the id of the job.
type rootRequest struct {
	Job       string
	Machine   string
	Agent     string
	User      string
	Asker     rootAsker
	Command   string
	Bytes     int
	Digest    string
	Chat      string // where its agent is told about the end, see root_wake.go
	CreatedAt time.Time
	ExpiresAt time.Time
}

var rootClientNames = map[string]string{
	"chatgpt": "ChatGPT", "claude": "Claude", "claude-code": "Claude Code", "codex": "Codex",
	"opencode": "OpenCode", "zcode": "ZCode", "hermes": "Hermes", "openclaw": "OpenClaw",
}

// rootAgentName is a label for the owner. It is what the caller says about
// itself, so it decides nothing.
func rootAgentName(origin executionOrigin, actor string) string {
	name := firstNonEmpty(rootClientNames[origin.NativeHarnessHint], rootClientNames[origin.CallerClient])
	switch {
	case name != "" && origin.ConnectionName != "":
		return name + " · " + origin.ConnectionName
	case name != "" || origin.ConnectionName != "":
		return name + origin.ConnectionName
	case actor == "admin_session":
		return "Админка"
	case actor == "legacy_ctl":
		return "Управляющий ключ"
	case actor == "":
		return "BezHands"
	}
	return actor
}

// rootSessionLabel prefers the chat a client names over its MCP session, which
// one client may share between chats.
func rootSessionLabel(origin executionOrigin) string {
	if origin.CallerSession != "" {
		return origin.CallerSessionSource + ":" + origin.CallerSession
	}
	if origin.MCPSessionHash != "" {
		return "mcp:" + origin.MCPSessionHash
	}
	return ""
}

func unixTime(seconds int64) time.Time {
	if seconds <= 0 {
		return time.Time{}
	}
	return time.Unix(seconds, 0)
}

func (s *Server) rootAskerLocked(caller *taskCaller, actor string) rootAsker {
	if caller == nil {
		return rootAsker{Connection: actor}
	}
	origin := executionOriginForCaller(caller)
	asker := rootAsker{Connection: firstNonEmpty(origin.ConnectionID, caller.ConnectionID, caller.ClientID), Session: rootSessionLabel(origin)}
	if token, ok := s.managedMCP[caller.TokenID]; ok {
		asker.Since = unixTime(max(token.CreatedAt, token.IssuedAt))
	} else if client, ok := s.oauthClients[asker.Connection]; ok {
		asker.Since = unixTime(client.CreatedAt)
	}
	return asker
}

func rootRequestedUser(job *shellJob, meta map[string]any) string {
	if job.ToolName == "mcp_manage" {
		return childServerUser(job.Arguments, firstString(meta, rootRunsAsMeta))
	}
	return firstString(job.Arguments, "run_as_user", "user")
}

// rootQuestionLocked decides whether a job may be queued at once. It returns a
// request when the owner has to be asked, and an error when the rule cannot be
// read: then nothing runs as root.
func (s *Server) rootQuestionLocked(r *http.Request, job *shellJob) (*rootRequest, error) {
	if r != nil && job.Caller == nil {
		job.rootActor = s.rootActor(r)
	}
	job.rootChat = wakeAddress(clientMetaFromRequest(r))
	return s.askRootLocked(job)
}

func (s *Server) askRootLocked(job *shellJob) (*rootRequest, error) {
	if job.ToolName == "mcp_manage" && childServerConfigIsAmbiguous(job.Arguments) {
		if state, err := s.loadRootState(); err != nil || state.asks(job.Server) {
			return nil, errAmbiguousChildServer
		}
	}
	var meta map[string]any
	if agent := s.agents["shell:"+job.Server]; agent != nil {
		meta = agent.Meta
	}
	ordinary, user := firstString(meta, "default_user"), rootRequestedUser(job, meta)
	needs := needsRoot(job.ToolName, user, ordinary)
	state, err := s.loadRootState()
	if err != nil && !needs {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !state.asks(job.Server) {
		return nil, nil
	}
	// Windows has no sudo that could be answered.
	if !needs && job.ToolName == "shell_exec" && firstString(meta, "os") != "windows" && usesSudo(job.Cmd, job.Arguments["argv"]) {
		needs, user = true, "root"
	}
	now, asker := s.now(), s.rootAskerLocked(job.Caller, job.rootActor)
	if state.allows(job.Server, asker, now) {
		// Also without the word sudo: a script may hold it.
		job.RootAllowed = true
		return nil, nil
	}
	if !needs {
		return nil, nil
	}
	return &rootRequest{Job: job.ID, Machine: job.Server, Agent: rootAgentName(executionOriginForCaller(job.Caller), job.rootActor),
		User: firstNonEmpty(user, ordinary), Asker: asker, Chat: job.rootChat, CreatedAt: now, ExpiresAt: now.Add(rootRequestTTL)}, nil
}

// stopClosedRootLocked asks the rule again right before a machine gets a job:
// the owner may have closed the permission, or begun to be asked, while the
// job waited for its machine. Such a job waits for the owner once more. It is
// true when the job left the queue.
func (s *Server) stopClosedRootLocked(job *shellJob) (bool, error) {
	if job.Status != "queued" || job.rootOnce {
		return false, nil
	}
	job.RootAllowed = false
	question, err := s.askRootLocked(job)
	if err == nil && question == nil {
		return false, nil
	}
	if err == nil && strings.HasPrefix(job.RequestKey, operationwire.Prefix) {
		err = errRootInOrder
	}
	change := s.beginTaskMutationLocked(job.ID)
	if job.Status = taskAwaitingRoot; err != nil {
		job.Status, job.DoneAt = "failed", nowFloat()
		job.Error = map[string]any{"code": "root_closed", "message": err.Error() + "; the command did not run"}
	}
	if saveErr := change.commit(); saveErr != nil {
		return false, saveErr
	}
	if err == nil {
		s.holdForRootLocked(job, *question)
	}
	s.cond.Broadcast()
	return true, nil
}

// rootActor names a caller without a connection of its own.
func (s *Server) rootActor(r *http.Request) string {
	if s.cfg.CtlToken != "" && tokenMatches(r, s.cfg.CtlToken) {
		return "legacy_ctl"
	}
	if s.authenticatedAdminCookie(r) {
		return "admin_session"
	}
	return ""
}

// rootCommandText is the command as its caller wrote it: saved secrets appear
// as marks. The owner sees the beginning and the full size.
func (s *Server) rootCommandText(job *shellJob) (string, int) {
	arguments, _ := shellCallText(job)
	masked, err := s.maskCallText(redactSecretValues(arguments, job.SecretValues))
	if err != nil {
		return "Команду нельзя показать: хранилище секретов не отвечает.", 0
	}
	shown := mapValue(masked)
	if job.ToolName == "mcp_manage" {
		text := childServerText(shown)
		return fmt.Sprint(headOfTexts(text, rootShownText)), len(text)
	}
	parts := []string{}
	if argv := outputRows(shown["argv"]); len(argv) > 0 {
		words := make([]string, len(argv))
		for i, word := range argv {
			words[i] = fmt.Sprintf("%q", fmt.Sprint(word))
		}
		parts = append(parts, strings.Join(words, " "))
	} else {
		parts = append(parts, firstString(shown, "cmd", "command"))
	}
	if cwd := firstString(shown, "cwd"); cwd != "" {
		parts = append(parts, "Папка: "+cwd)
	}
	env := mapValue(shown["env"])
	names := make([]string, 0, len(env))
	for name := range env {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		parts = append(parts, name+"="+fmt.Sprint(env[name]))
	}
	if stdin := firstString(shown, "stdin"); stdin != "" {
		parts = append(parts, "На вход:\n"+stdin)
	}
	text := strings.Join(parts, "\n")
	return fmt.Sprint(headOfTexts(text, rootShownText)), len(text)
}

// childServerText tells what would run. Values of its environment may be keys,
// so only their names are shown.
func childServerText(arguments map[string]any) string {
	config := mapValue(arguments["config"])
	ref := firstNonEmpty(firstString(config, "ref"), firstString(arguments, "ref"))
	if firstString(arguments, "action") == "enable" {
		return "Включить дочерний сервер " + ref
	}
	words := []string{firstString(config, "command")}
	for _, word := range sliceValue(config["args"]) {
		words = append(words, fmt.Sprintf("%q", fmt.Sprint(word)))
	}
	parts := []string{"Подключить дочерний сервер " + ref, strings.Join(words, " ")}
	if cwd := firstString(config, "cwd"); cwd != "" {
		parts = append(parts, "Папка: "+cwd)
	}
	names := slices.Sorted(maps.Keys(mapValue(config["env"])))
	names = append(names, slices.Sorted(maps.Keys(mapValue(config["protected_env"])))...)
	if len(names) > 0 {
		parts = append(parts, "Переменные: "+strings.Join(names, ", "))
	}
	return strings.Join(append(parts, "", "Потом он работает с этими правами без вопросов."), "\n")
}

// holdForRootLocked keeps an accepted job out of the queue until the owner
// answers. The caller has already stored the job as awaiting_root.
func (s *Server) holdForRootLocked(job *shellJob, request rootRequest) {
	request.Command, request.Bytes = s.rootCommandText(job)
	request.Digest = sha256Hex([]byte(job.ID + "\x00" + request.Machine + "\x00" + request.User + "\x00" + request.Command))
	if err := s.storeRootRequest(job, request); err != nil {
		log.Printf("root request %s will not outlive this process: %v", job.ID, err)
	} else {
		job.rootStored = true
	}
	s.waitForRootLocked(request)
	s.addAuditLocked("root_requested", rootAuditFields(request))
	s.notifyRoot(request)
}

func (s *Server) waitForRootLocked(request rootRequest) {
	if s.root.requests == nil {
		s.root.requests = map[string]rootRequest{}
	}
	s.root.requests[request.Job] = request
	time.AfterFunc(request.ExpiresAt.Sub(s.now()), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.failRootLocked(request.Job, "root_not_answered", rootSilentReason); err != nil {
			log.Printf("root request %s was not closed: %v", request.Job, err)
		}
	})
}

func rootAuditFields(request rootRequest) map[string]any {
	return map[string]any{"job_id": request.Job, "server": request.Machine, "agent": request.Agent, "user": request.User, "connection_id": request.Asker.Connection}
}

func rootWaitResponse(target string, job *shellJob) map[string]any {
	return map[string]any{"server_id": target, "status": taskAwaitingRoot, "background": true, "job_id": job.ID, "task_id": job.ID, "message": rootWaitMessage}
}

// waitingRootLocked drops requests whose job was cancelled or replaced.
func (s *Server) waitingRootLocked() []rootRequest {
	out := make([]rootRequest, 0, len(s.root.requests))
	now := s.now()
	for id, request := range s.root.requests {
		job := s.shellJobs[id]
		if job == nil || job.Status != taskAwaitingRoot {
			delete(s.root.requests, id)
			continue
		}
		if now.Before(request.ExpiresAt) {
			out = append(out, request)
		}
	}
	slices.SortFunc(out, func(a, b rootRequest) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out
}

// releaseRootLocked queues one waiting job. The Hub starts it itself: the
// agent does not have to come back.
// once means that the owner answered for this very command, not for a permission
// that they may close again.
func (s *Server) releaseRootLocked(id string, once bool) error {
	job := s.shellJobs[id]
	if job == nil || job.Status != taskAwaitingRoot {
		return errRootGone
	}
	request := s.root.requests[id]
	if !s.claimRootRequestLocked(job) {
		delete(s.shellJobs, id)
		return errRootGone
	}
	change := s.beginTaskMutationLocked(id)
	job.Status, job.RootAllowed, job.rootOnce, job.ReleasedAt = "queued", true, once, nowFloat()
	if err := change.commit(); err != nil {
		s.root.requests[id] = request
		return err
	}
	s.shellQueues[job.Server] = append(s.shellQueues[job.Server], id)
	s.tellChatLocked(request, false)
	s.cond.Broadcast()
	return nil
}

func (s *Server) failRootLocked(id, code, reason string) error {
	job := s.shellJobs[id]
	if job == nil || job.Status != taskAwaitingRoot {
		return nil
	}
	request := s.root.requests[id]
	s.claimRootRequestLocked(job)
	change := s.beginTaskMutationLocked(id)
	job.Status, job.DoneAt = "failed", nowFloat()
	job.Error = map[string]any{"code": code, "message": "root was not allowed: " + reason + "; the command did not run"}
	if err := change.commit(); err != nil {
		return err
	}
	s.tellChatLocked(request, true)
	s.cond.Broadcast()
	return nil
}

// releaseCoveredLocked starts every other command that a new permission
// answers as well, so one tap is enough for one chat.
func (s *Server) releaseCoveredLocked(state rootState) error {
	now := s.now()
	for _, request := range s.waitingRootLocked() {
		if !state.allows(request.Machine, request.Asker, now) {
			continue
		}
		if err := s.releaseRootLocked(request.Job, false); err != nil {
			return err
		}
	}
	return nil
}
