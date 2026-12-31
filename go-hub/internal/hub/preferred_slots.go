package hub

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/megamen32/gptadmin/bezhook/edge"
)

var slotNames = [...]string{"browser_use", "computer_use", "secrets", "memory", publishSlot}
var slotDefaults = map[string]string{"browser_use": "bezbrowser", "computer_use": "agent-desktop", "secrets": "builtin", "memory": "disabled", publishSlot: ownPublishRoute}

// A desktop provider listed here is taken instead of the default on a machine
// that already has it: Nova is an application with its own macOS permissions,
// while agent-desktop borrows those of the updated node binary.
var slotAlternatives = map[string]string{"computer_use": "nova"}

// slotFirstCall is the harmless call without arguments that shows whether the
// session and the permissions are there.
var slotFirstCall = map[string]string{"bezbrowser": "browser_status", "agent-desktop": "desktop_status", "nova": "list_windows"}
var memoryProvider = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
var humanSecrets = map[string]string{
	"edge-autofill":              "Ask the user to select a saved login in Edge. Browser autofill only.",
	"windows-credential-manager": "The user manages saved credentials in Windows Credential Manager. No vault API here.",
	"windows-hello":              "Ask the user to confirm Windows Hello or a passkey when prompted. No password access.",
}

func validSlot(slot, choice string) bool {
	provider, ok := slotDefaults[slot]
	return ok && (choice == provider || choice == "disabled" || choice == "inherit" || choice != "" && choice == slotAlternatives[slot] || slot == "secrets" && humanSecrets[choice] != "" || slot == "memory" && memoryProvider.MatchString(choice) || slot == publishSlot && slices.Contains(edge.Adapters, choice))
}

func validateSlotSettings(value any) (any, error) {
	groups, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("preferred_slots requires a defaults or shell:<host> map")
	}
	for group, v := range groups {
		prefs, ok := v.(map[string]any)
		if !ok || group != "defaults" && (!strings.HasPrefix(group, "shell:") || len(group) == 6) {
			return nil, fmt.Errorf("invalid preferred_slots group")
		}
		for slot, raw := range prefs {
			p, _ := raw.(string)
			if !validSlot(slot, p) || group == "defaults" && p == "inherit" {
				return nil, fmt.Errorf("invalid preferred slot or provider")
			}
		}
	}
	return groups, nil
}

func effectiveSlot(slot, global, machine, local, fallback string) string {
	if local == "disabled" {
		return "disabled"
	}
	for _, p := range []string{machine, local, global} {
		if p == "" || p == "inherit" {
			continue
		}
		if !validSlot(slot, p) {
			return "disabled"
		}
		return p
	}
	return fallback
}

// localSlotChoice reads one slot from a machine's own comma-separated choices.
// Older machines report only the first slots; an unreadable list says nothing.
func localSlotChoice(reported, slot string) string {
	choices := strings.Split(reported, ",")
	if len(choices) < 3 || len(choices) > len(slotNames) {
		return ""
	}
	for i, choice := range choices {
		if slotNames[i] == slot {
			return choice
		}
	}
	return ""
}

// publishSlotState describes how links of one machine reach the Internet.
func publishSlotState(route, machine string, offered bool) map[string]any {
	if !offered {
		return map[string]any{"state": "unavailable"}
	}
	if route != ownPublishRoute {
		if hint, ok := edge.Installed(route); !ok {
			return map[string]any{"state": "unavailable", "provider": route, "next": "on the Server machine: " + hint}
		}
	}
	return map[string]any{"state": "ready", "provider": route, "call": fmt.Sprintf(`expose_service({action:"create",target:%q,port:3000})`, strings.TrimPrefix(machine, "shell:"))}
}

// childSlotState tells how to use a registered browser or desktop provider.
// A stopped stdio child is normal: the client starts it on the first call.
func childSlotState(machine, provider string, child Agent) map[string]any {
	health := mapValue(child.Meta["health"])
	protocol := mapValue(health["protocol"])
	process := firstString(mapValue(health["process"]), "state")
	idle := child.Transport == "stdio" && (process == "stopped" || process == "exited")
	target, first := child.AgentID, slotFirstCall[provider]
	state := ""
	switch {
	case idle:
		state = "starts_on_call"
	case firstString(protocol, "state") == "auth_required" || firstString(protocol, "state") == "permission_required":
		return map[string]any{"state": "permission_required"}
	case firstString(protocol, "state") == "failed":
		return map[string]any{"state": "unavailable", "provider": provider, "reason": "health_check_failed",
			"next": fmt.Sprintf(`exec: return await mcp.call(%q,"mcp_manage",{action:"restart",ref:%q})`, "control:"+strings.TrimPrefix(machine, "shell:"), provider)}
	case child.Status != "online":
		return map[string]any{"state": "unavailable"}
	case firstString(protocol, "state") == "ready":
		if count, known := protocol["tools_count"]; known && intFromAny(count) == 0 {
			return map[string]any{"state": "unavailable", "provider": provider, "reason": "no_tools"}
		}
		state = "protocol_ready"
	case child.Transport == "stdio":
		state = "starts_on_call"
	default:
		return map[string]any{"state": "unavailable"}
	}
	return map[string]any{"state": state, "provider": provider, "target": target,
		"next": fmt.Sprintf(`exec: return await mcp.call(%q,%q,{}); it shows the session and permissions; schema({target:%q}) lists the other tools`, target, first, target)}
}

// Only caller-visible agents enter this projection. Never copy provider metadata,
// free-form errors, arguments or credentials into model instructions.
func (s *Server) preferredSlots(r *http.Request) map[string]any {
	publishing := s.exposeOffered(r) && s.requestHasAdminRole(r) && authorizeFacadeCall(r, exposeToolName, nil) == nil
	s.mu.Lock()
	defer s.mu.Unlock()
	settings := mapValue(s.settings.Values["preferred_slots"])
	defaults := mapValue(settings["defaults"])
	agents := s.publicAgentsLocked(r)
	visible := map[string]Agent{}
	for _, a := range agents {
		if profileAllowsTarget(r, a.AgentID) && agentOwnerProfileAllowed(r, a) {
			visible[a.AgentID] = a
		}
	}
	rows := []map[string]any{}
	for _, a := range agents {
		id := a.AgentID
		if !strings.HasPrefix(id, "shell:") || visible[id].AgentID == "" || a.Status != "online" {
			continue
		}
		reported := firstString(a.Meta, "slot_choices")
		row := map[string]any{"machine": id}
		for _, slot := range slotNames {
			fallback := slotDefaults[slot]
			if other := slotAlternatives[slot]; other != "" && visible["mcp:"+id+":"+other].AgentID != "" {
				fallback = other
			}
			p := effectiveSlot(slot, firstString(defaults, slot), firstString(mapValue(settings[id]), slot), localSlotChoice(reported, slot), fallback)
			item := map[string]any{"state": "unavailable"}
			row[slot] = item
			switch {
			case p == "disabled":
				item["state"] = "disabled"
			case slot == publishSlot:
				row[slot] = publishSlotState(p, id, publishing)
			case p == "builtin":
				if authorizeToolCall(r, "hub", "secret_request") == nil {
					item["state"] = "ready"
					item["provider"] = p
					item["call"] = secretRequestExample
				}
			case humanSecrets[p] != "":
				if strings.EqualFold(firstString(a.Meta, "os"), "windows") {
					item["state"] = "human_required"
					item["provider"] = p
					item["next"] = humanSecrets[p]
				}
			default:
				target := "mcp:" + id + ":" + p
				child, ok := visible[target]
				if !ok || !isChildMCPAgent(child) || authorizeToolCall(r, "hub", "exec") != nil || authorizeToolCall(r, "hub", "schema") != nil {
					continue
				}
				if first := slotFirstCall[p]; first != "" {
					if authorizeToolCall(r, target, first) == nil {
						row[slot] = childSlotState(id, p, child)
					}
					continue
				}
				switch firstString(mapValue(mapValue(child.Meta["health"])["protocol"]), "state") {
				case "auth_required", "permission_required":
					item["state"] = "permission_required"
				case "unknown", "", "ready":
					if child.Status == "online" {
						item["state"] = "not_probed"
						item["next"] = fmt.Sprintf(`schema({target:%q}); check listed tools and permissions before use`, target)
					}
				}
			}
		}
		rows = append(rows, row)
	}
	return map[string]any{"slots": rows}
}
