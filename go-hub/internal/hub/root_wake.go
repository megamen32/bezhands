package hub

import (
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// An agent whose command waited for the owner has gone on with other work or
// ended its turn. When the command is over, Agent Herder tells its chat. The
// chat is what the client says about itself: the message carries job ids only,
// and reading a job needs the connection that started it.
const (
	wakeChild  = "agent-herder"
	wakeTool   = "deliver_message"
	wakeLookup = "session_resolve"
)

// The hub looks at waiting commands this often, and holds finished ones back
// for wakeTogether so that one answer of the owner wakes a chat once.
var wakeEvery, wakeTogether = 2 * time.Second, 30 * time.Second

type wakeSource struct {
	harness, prefix string
	path            []string
}

var wakeSources = []wakeSource{
	{"claude-web", "session_", []string{"com.anthropic/session"}},
	{"opencode", "ses_", []string{"ai.opencode/sessionID"}},
	{"zcode", "", []string{"com.zcode/request-context", "session_id"}},
	{"codex", "", []string{"threadId"}},
}

var wakeSessionID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)

// wakeAddress names the calling chat as "harness:its own id". Two harnesses in
// one request name nobody.
func wakeAddress(meta map[string]any) string {
	address, named := "", 0
	for _, source := range wakeSources {
		value, present := meta[source.path[0]]
		if !present {
			continue
		}
		named++
		for _, key := range source.path[1:] {
			value = mapValue(value)[key]
		}
		id, _ := value.(string)
		if bare, cloud := strings.CutPrefix(id, "cse_"); cloud && source.harness == "claude-web" {
			id = source.prefix + bare
		}
		if strings.HasPrefix(id, source.prefix) && wakeSessionID.MatchString(id) {
			address = source.harness + ":" + id
		}
	}
	if named != 1 {
		return ""
	}
	return address
}

type wakeNews struct {
	job, machine string
	refused      bool
	doneAt       time.Time
}

// tellChatLocked is called once the owner has answered, or never will.
func (s *Server) tellChatLocked(request rootRequest, refused bool) {
	if request.Chat == "" {
		return
	}
	if s.root.news == nil {
		s.root.news = map[string][]wakeNews{}
	}
	waiting := len(s.root.news[request.Chat]) > 0
	s.root.news[request.Chat] = append(s.root.news[request.Chat], wakeNews{job: request.Job, machine: request.Machine, refused: refused})
	if !waiting {
		go s.tellChat(request.Chat)
	}
}

func (s *Server) tellChat(chat string) {
	for {
		time.Sleep(wakeEvery)
		ready, left := s.takeNews(chat)
		if len(ready) > 0 {
			if err := s.wakeChat(chat, ready); err != nil {
				log.Printf("a chat was not told about its root request: %v", err)
			}
		}
		if !left {
			return
		}
	}
}

// takeNews gives everything about one chat when all of its commands are over,
// and what is over when that has waited long enough.
func (s *Server) takeNews(chat string) (ready []wakeNews, left bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, running, late := s.now(), []wakeNews{}, false
	for _, news := range s.root.news[chat] {
		if job := s.shellJobs[news.job]; job != nil && job.DoneAt == 0 {
			running = append(running, news)
			continue
		}
		if news.doneAt.IsZero() {
			news.doneAt = now
		}
		late = late || now.Sub(news.doneAt) >= wakeTogether
		ready = append(ready, news)
	}
	if len(running) > 0 && !late {
		s.root.news[chat] = append(ready, running...)
		return nil, true
	}
	s.root.news[chat] = running
	if len(running) == 0 {
		delete(s.root.news, chat)
	}
	return ready, len(running) > 0
}

func wakeText(news []wakeNews) string {
	lines := []string{"BezHands: your root requests are answered. Read the results by job id, do not send the commands again."}
	for _, one := range news {
		state := "is over"
		if one.refused {
			state = "was not allowed and did not run"
		}
		lines = append(lines, fmt.Sprintf("- %s on %s %s", one.job, one.machine, state))
	}
	return strings.Join(lines, "\n")
}

func (s *Server) wakeChat(chat string, news []wakeNews) error {
	s.mu.Lock()
	target := ""
	for _, machine := range s.agents {
		for _, child := range childMCPAgents(*machine) {
			if child.Status == "online" && firstString(child.Meta, "child_ref") == wakeChild && firstString(child.Meta, "owner_profile_id") == "" && (target == "" || child.AgentID < target) {
				target = child.AgentID
			}
		}
	}
	s.mu.Unlock()
	if target == "" {
		return nil
	}
	session := chat
	harness, native, _ := strings.Cut(chat, ":")
	if harness != "claude-web" {
		found, err := s.callWakeChild(target, wakeLookup, map[string]any{"harness": harness, "native_session_id": native})
		if err != nil {
			return err
		}
		if session = answerField(found, "session_ref"); session == "" {
			return fmt.Errorf("%s does not know this chat", wakeChild)
		}
	}
	key := "bezhands-root-" + sha256Hex([]byte(news[0].job))[:32]
	_, err := s.callWakeChild(target, wakeTool, map[string]any{"session_ref": session, "message": wakeText(news), "mode": "current", "request_key": key})
	return err
}

func (s *Server) callWakeChild(target, tool string, args map[string]any) (map[string]any, error) {
	r := nonAgentWorkflow(requestWithAutomationProfile(nil, "root-answer", target, tool, approvalModeBoundedAutonomous))
	result, status := s.executeMCPTool(r, target, tool, args, false, time.Minute, "")
	response := mapValue(result["response"])
	if status != http.StatusOK || firstString(result, "status") == "failed" || response["isError"] == true {
		return nil, fmt.Errorf("%s of %s failed with status %d", tool, wakeChild, status)
	}
	return response, nil
}

// answerField looks through the wrappers that an executor puts around the
// answer of a child.
func answerField(answer map[string]any, key string) string {
	for range 6 {
		if value := firstString(answer, key); value != "" {
			return value
		}
		inner := mapValue(answer["structuredContent"])
		if len(inner) == 0 {
			inner = mapValue(answer["result"])
		}
		answer = inner
	}
	return ""
}
