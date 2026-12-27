package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const notesTestChild = "mcp:shell:member-a:notes"

// A mark works in the tools of a child MCP on a node without the vault just as
// it does in shell_exec there and in a child MCP on the writer.
func TestChildOfANodeWithoutTheVaultGetsASecret(t *testing.T) {
	_, member, caller := browserSecretNodes(t)
	for name, tc := range map[string]struct{ args, want map[string]any }{
		"mark":             {map[string]any{"text": "<secret:no-site>"}, map[string]any{"text": "synthetic-no-site-value"}},
		"reference":        {map[string]any{"text": map[string]any{"$secret": "no-site"}}, map[string]any{"text": "synthetic-no-site-value"}},
		"mark with prefix": {map[string]any{"auth": "Bearer <secret:no-site>"}, map[string]any{"auth": "Bearer synthetic-no-site-value"}},
		"two secrets, one nested": {map[string]any{"a": "<secret:no-site>", "b": []any{map[string]any{"c": "<secret:router-admin>"}}, "d": "plain"},
			map[string]any{"a": "synthetic-no-site-value", "b": []any{map[string]any{"c": browserSecretValue}}, "d": "plain"}},
		"secret on its own site": {map[string]any{"url": "https://router.example/login", "p": "<secret:router-admin>"},
			map[string]any{"url": "https://router.example/login", "p": browserSecretValue}},
	} {
		t.Run(name, func(t *testing.T) {
			result, _ := member.executeMCPTool(caller, notesTestChild, "open", tc.args, true, time.Second, "")
			if sent := childCallArguments(t, member, result); !reflect.DeepEqual(sent, tc.want) {
				t.Error("the child did not get the expected arguments")
			}
			if shown, _ := json.Marshal(result); strings.Contains(string(shown), "synthetic-") {
				t.Error("the answer carries a value")
			}
		})
	}
	// The child may show the value in a later answer that carries no secret.
	later, _ := json.Marshal(member.maskOutput(caller, map[string]any{"value": "screen shows synthetic-no-site-value"}, false))
	if strings.Contains(string(later), "synthetic-no-site-value") {
		t.Errorf("later output shows %s", later)
	}
}

func TestChildSecretIsRefusedOutsideItsRule(t *testing.T) {
	_, member, caller := browserSecretNodes(t)
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"foreign secret":     {map[string]any{"p": "<secret:foreign>"}, "<secret:foreign> is not a saved secret you can use"},
		"unknown secret":     {map[string]any{"p": "<secret:nothing>"}, "<secret:nothing> is not a saved secret you can use"},
		"good, then unknown": {map[string]any{"p": []any{"<secret:no-site>", "<secret:nothing>"}}, "<secret:nothing> is not a saved secret you can use"},
		"unknown reference":  {map[string]any{"p": map[string]any{"$secret": "nothing"}}, "pass the name or secret_ref"},
		"another site":       {map[string]any{"url": "https://other.example/", "p": "<secret:router-admin>"}, "belongs to router.example"},
	} {
		result, status := member.executeMCPTool(caller, notesTestChild, "open", tc.args, true, time.Second, "")
		if status != http.StatusForbidden || !strings.Contains(firstString(result, "error"), tc.want) || result["job_id"] != nil {
			t.Errorf("%s: status %d, %v", name, status, result)
		}
	}
}

func TestChildSecretAllowed(t *testing.T) {
	good := nodeSecretResolveRequest{Target: "shell:a", Child: "mcp:shell:a:notes", Tool: "open", Ref: "k",
		Args: map[string]any{"list": []any{map[string]any{"$secret": "<secret:k>"}}}}
	for name, tc := range map[string]struct {
		change func(*nodeSecretResolveRequest)
		want   bool
	}{
		"own child":               {func(*nodeSecretResolveRequest) {}, true},
		"child of another node":   {func(i *nodeSecretResolveRequest) { i.Child = "mcp:shell:b:notes" }, false},
		"node with a longer name": {func(i *nodeSecretResolveRequest) { i.Child = "mcp:shell:ab:notes" }, false},
		"no child name":           {func(i *nodeSecretResolveRequest) { i.Child = "mcp:shell:a:" }, false},
		"no tool":                 {func(i *nodeSecretResolveRequest) { i.Tool = "" }, false},
		"secret not in the call":  {func(i *nodeSecretResolveRequest) { i.Ref = "other" }, false},
		"browser field": {func(i *nodeSecretResolveRequest) {
			i.Child, i.Tool, i.Args = "mcp:shell:a:bezbrowser", "browser_login", map[string]any{"password": map[string]any{"$secret": "k"}}
		}, true},
		"browser, any other": {func(i *nodeSecretResolveRequest) { i.Child = "mcp:shell:a:bezbrowser" }, false},
	} {
		input := good
		tc.change(&input)
		if got := childSecretAllowed(input); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestPlaceholderSecretKeys(t *testing.T) {
	args := map[string]any{"a": map[string]any{"$secret": " one "}, "b": []any{map[string]any{"$secret": "<secret:two>", "prefix": "Bearer "}}, "c": "<secret:text>"}
	got := placeholderSecretKeys(args)
	slices.Sort(got)
	if !reflect.DeepEqual(got, []string{"one", "two"}) {
		t.Errorf("%q", got)
	}
}

// The writer keeps its own rule for the caller: a child tool outside the
// profile gives no value even when the node asks for it.
func TestWriterRefusesAChildSecretForAToolTheCallerMayNotUse(t *testing.T) {
	writer, member, caller := browserSecretNodes(t)
	ask := func(tool string) int {
		body, _ := json.Marshal(nodeSecretResolveRequest{Token: strings.TrimPrefix(caller.Header.Get("Authorization"), "Bearer "), Target: "shell:member-a",
			Child: notesTestChild, Tool: tool, Ref: "no-site", Args: map[string]any{"p": map[string]any{"$secret": "no-site"}}})
		server := httptest.NewServer(writer.Handler())
		defer server.Close()
		request, _ := http.NewRequest(http.MethodPost, server.URL+nodeSecretResolvePath, strings.NewReader(string(body)))
		request.Header.Set("Authorization", "Bearer "+member.nodeIdentity.NodeKey)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		return response.StatusCode
	}
	if got := ask("open"); got != http.StatusOK {
		t.Errorf("allowed tool: %d", got)
	}
	if got := ask("erase"); got != http.StatusForbidden {
		t.Errorf("tool outside the profile: %d", got)
	}
}
