package hub

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestHerderCommandMarks(t *testing.T) {
	finish := make(chan struct{})
	defer func() {
		select {
		case <-finish:
		default:
			close(finish)
		}
	}()
	host := startCodeModeShellHost(t, func(_ string, args map[string]any) (any, error) {
		if args["cwd"] == "/one" {
			select {
			case <-finish:
			case <-time.After(4 * time.Second):
			}
		}
		return codeModeShellResult(map[string]any{"stdout": "ran", "returncode": 0}), nil
	})
	api := host.server
	released := make(chan string, 4)
	api.SetCommandHerder(func(ctx context.Context, name string, a map[string]any) map[string]any {
		if name == "resource_lease_release" {
			released <- fmt.Sprint(a["queue_id"])
			return nil
		}
		if name != "resource_command" || a["host"] != "fixture" || a["ttl"] != 900 || a["holder"] != "code-mode-client" {
			t.Errorf("bad call %s %v", name, a)
		}
		switch a["command"] {
		case "make check":
			return map[string]any{"content": []any{map[string]any{"type": "text", "text": `{"warnings":["check warning"]}`}}}
		case "make silent":
			<-ctx.Done()
			return nil
		case "make unknown":
			return map[string]any{"isError": true}
		case "systemctl --user restart x":
			if a["folder"] == "/two" {
				select {
				case <-released:
					t.Error("released while still running")
				default:
				}
				close(finish)
				return map[string]any{"structuredContent": map[string]any{"warnings": []string{"already marked", "second line"}}}
			}
			return map[string]any{"taken": []any{map[string]any{"resource_ref": "unit:x", "queue_id": "q"}}}
		}
		return nil
	})
	run := func(cmd, dir string, bg bool) string {
		out, status := host.server.executeMCPTool(codeModeHostRequest(t, host), "shell:fixture", "shell_exec", map[string]any{"cmd": cmd, "cwd": dir}, bg, 3*time.Second, "")
		text := fmt.Sprint(out)
		if status != 200 || (!bg && !strings.Contains(text, "ran")) {
			t.Fatalf("%d %s", status, text)
		}
		return text
	}
	const cmd = "systemctl --user restart x"
	started, status := codeModeExecRun(t, host, codeModeHostRequest(t, host), `return await mcp.tasks.start('shell:fixture','shell_exec',{cmd:'systemctl --user restart x',cwd:'/one'});`, nil)
	if status != 200 || firstString(mapValue(started["result"]), "taskId") == "" {
		t.Fatal(started)
	}
	select {
	case <-released:
		t.Fatal("released at submission")
	default:
	}
	if got := run(cmd, "/two", false); !strings.Contains(got, "already marked\nsecond line") {
		t.Fatal(got)
	}
	select {
	case id := <-released:
		if id != "q" {
			t.Fatal(id)
		}
	case <-time.After(time.Second):
		t.Fatal("no release")
	}
	for _, dir := range []string{"/tree1", "/tree2"} {
		if strings.Contains(run("make", dir, false), "already marked") {
			t.Fatal(dir)
		}
	}
	run("make unknown", "/tree", false)
	for _, code := range []string{`return await mcp.sh('fixture','make check')`, `return await mcp.shell('shell:fixture',['make','check'])`} {
		out, status := codeModeExecRun(t, host, codeModeHostRequest(t, host), code, nil)
		result := mapValue(out["result"])
		if status != 200 || result["stdout"] != "ran" || firstString(result, "stderr") != "check warning" {
			t.Fatalf("%s: %v", code, out)
		}
	}
	start := time.Now()
	run("make silent", "/tree", false)
	if time.Since(start) > time.Second {
		t.Fatal("slow observer")
	}
	api.SetCommandHerder(nil)
	run("make", "/off", false)
}
