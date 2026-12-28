package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

type commandInputKey struct{}
type commandInput struct{ command, folder string }
type commandMark struct {
	warnings []string
	release  func()
}

func originalCommand(args map[string]any) commandInput {
	cmd, _ := args["cmd"].(string)
	if cmd == "" {
		cmd, _ = args["command"].(string)
	}
	if isMCPShHelperArgv(args["argv"]) {
		cmd, _ = args["stdin"].(string)
	} else if cmd == "" {
		cmd = strings.Join(stringSlice(args["argv"]), " ")
	}
	cwd, _ := args["cwd"].(string)
	return commandInput{cmd, cwd}
}

// SetCommandHerder binds only the in-process client's private MCP connection.
func (s *Server) SetCommandHerder(call func(context.Context, string, map[string]any) map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commandHerder = call
}

type markReply struct {
	Taken []struct {
		Ref   string `json:"resource_ref"`
		Queue any    `json:"queue_id"`
	} `json:"taken"`
	Warnings []string `json:"warnings"`
}

func decodeCommandMark(result map[string]any) markReply {
	if result == nil || result["isError"] == true {
		return markReply{}
	}
	value := result["structuredContent"]
	if value == nil {
		value = result
	}
	data, _ := json.Marshal(value)
	if valueText := outputRows(result["content"]); result["structuredContent"] == nil && len(valueText) > 0 {
		data = []byte(firstString(mapValue(valueText[0]), "text"))
	}
	var reply markReply
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.UseNumber()
	if decoder.Decode(&reply) != nil {
		return markReply{}
	}
	return reply
}

func (s *Server) takeCommandMark(r *http.Request, job *shellJob) *commandMark {
	if r == nil || job.ToolName != "shell_exec" {
		return nil
	}
	input, _ := r.Context().Value(commandInputKey{}).(commandInput)
	if input.command == "" {
		return nil
	}
	s.mu.Lock()
	call := s.commandHerder
	s.mu.Unlock()
	if call == nil {
		return nil
	}
	holder := s.actorForRequest(r)
	args := map[string]any{"command": input.command, "host": job.Server, "folder": input.folder, "repo": "", "holder": holder, "ttl": 900}
	ctx, cancel := context.WithTimeout(r.Context(), 850*time.Millisecond)
	defer cancel()
	done := make(chan markReply)
	release := func(reply markReply) {
		for _, lease := range reply.Taken {
			if lease.Ref == "" || lease.Queue == nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			call(ctx, "resource_lease_release", map[string]any{"resource_ref": lease.Ref, "holder": holder, "queue_id": lease.Queue})
			cancel()
		}
	}
	go func() {
		reply := decodeCommandMark(call(ctx, "resource_command", args))
		select {
		case done <- reply:
		case <-ctx.Done():
			release(reply)
		}
	}()
	select {
	case <-ctx.Done():
		return nil
	case reply := <-done:
		if len(reply.Warnings)+len(reply.Taken) == 0 {
			return nil
		}
		return &commandMark{reply.Warnings, func() { release(reply) }}
	}
}

func withCommandWarnings(result any, mark *commandMark) any {
	if mark == nil || len(mark.warnings) == 0 {
		return result
	}
	out := mapValue(result)
	if out == nil {
		out = map[string]any{"result": result}
	}
	target := out
	if inner, ok := out["structuredContent"].(map[string]any); ok {
		target = inner
	}
	stderr, _ := target["stderr"].(string)
	if stderr != "" && !strings.HasSuffix(stderr, "\n") {
		stderr += "\n"
	}
	target["stderr"] = stderr + strings.Join(mark.warnings, "\n") + "\n"
	return out
}
