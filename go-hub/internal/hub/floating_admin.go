package hub

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/megamen32/gptadmin/go-hub/internal/hub/floating"
	"github.com/megamen32/gptadmin/go-shellmcp/remotemcp"
)

const (
	floatingTool = "floating_mcp"
	// A former address works this long after a move; every use of it is logged.
	floatingFormerDays = 90
	floatingUpkeep     = time.Minute
)

func floatingToolDefinition() map[string]any {
	text := func(about string) map[string]any { return map[string]any{"type": "string", "description": about} }
	return map[string]any{"name": floatingTool,
		"description": "MCP servers over HTTP that belong to the network and to no machine: they keep working whichever Hub leads and whichever machine is off. Their address is mcp:net:<name>. list; set (new or replaced as a whole); move (from a machine, its address there stays valid); remove.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
			"action":           map[string]any{"type": "string", "enum": []string{"list", "set", "move", "remove"}},
			"name":             text("Small latin letters, digits, hyphens"),
			"title":            text("Name for people"),
			"url":              text("Address that every Hub can reach, not localhost"),
			"headers":          map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Request headers, kept sealed. Name a secret as <secret:NAME>, for example Bearer <secret:NAME>"},
			"owner_profile_id": text("Only this access profile may use it"),
			"allowed_tools":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Empty: all tools"},
			"from":             text("move: present target, mcp:shell:<host>:<ref>"),
		}, "required": []string{"action"}, "additionalProperties": false}}
}

func (s *Server) callFloatingTool(r *http.Request, args map[string]any) (map[string]any, int) {
	fail := func(status int, err error) (map[string]any, int) {
		return map[string]any{"status": "failed", "error": err.Error()}, status
	}
	switch {
	case !s.floatingAdministrator(r):
		return fail(http.StatusForbidden, errors.New(floatingTool+" requires an administrator or owner"))
	case s.floating == nil:
		return fail(http.StatusServiceUnavailable, errors.New("this Hub does not keep shared records, so it has no floating MCP servers"))
	}
	name := firstString(args, "name")
	switch firstString(args, "action") {
	case "list":
		return map[string]any{"servers": s.floatingSummaries()}, http.StatusOK
	case "remove":
		record, known := s.floatingAll()[name]
		if !known {
			return fail(http.StatusNotFound, fmt.Errorf("no floating MCP server is named %q", name))
		}
		if err := s.storeFloating(name, &record, nil); err != nil {
			return fail(http.StatusServiceUnavailable, err)
		}
		return map[string]any{"removed": floating.Target + name}, http.StatusOK
	case "set", "move":
		saved, err := s.changeFloating(r, args)
		if err != nil {
			return fail(http.StatusBadRequest, err)
		}
		return saved, http.StatusOK
	}
	return fail(http.StatusBadRequest, errors.New("action must be list, set, move or remove"))
}

func (s *Server) floatingAdministrator(r *http.Request) bool {
	if profile, bound := AccessProfileFromRequest(r); bound && filesystemACLActive(profile) {
		return false
	}
	operator := r != nil && s.cfg.CtlToken != "" && strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") == s.cfg.CtlToken
	return operator || s.requestHasAdminRole(r)
}

func (s *Server) floatingSummaries() []map[string]any {
	rows := []map[string]any{}
	for _, r := range s.floatingAll() {
		rows = append(rows, s.floatingSummary(r))
	}
	sort.Slice(rows, func(i, j int) bool { return firstString(rows[i], "target") < firstString(rows[j], "target") })
	return rows
}

func (s *Server) floatingSummary(r floating.Record) map[string]any {
	row := map[string]any{"target": r.Target(), "title": r.Title, "url": r.URL, "owner_profile_id": r.Owner, "allowed_tools": r.Tools, "has_headers": r.Header != nil}
	for _, former := range r.Former {
		row["former_addresses"] = append(sliceValue(row["former_addresses"]), former.Target+" until "+former.Until.UTC().Format(time.DateOnly))
	}
	if seen := s.floating.seen(r.Name); !seen.At.IsZero() {
		row["last_call"] = map[string]any{"at": seen.At.UTC().Format(time.RFC3339), "node": seen.Node, "problem": seen.Problem}
	}
	return row
}

// floatingPrints asks every other voting Hub whether it knows floating servers
// and which header key it uses. One that is silent makes the answer an error:
// it could lead tomorrow, and the server would be gone.
func (s *Server) floatingPrints(ctx context.Context) ([]string, error) {
	if s.ordered.mesh == nil && len(s.ordered.RosterState().Members) > 1 {
		return nil, errors.New("meshd is required to verify the secret on every voting Hub")
	}
	ctx, stop := context.WithTimeout(ctx, 2*orderedWitnessTimeout)
	defer stop()
	others, _, err := s.floatingVoters(ctx)
	if err != nil {
		return nil, err
	}
	var prints, silent []string
	for _, peer := range others {
		reply, err := s.askFloating(ctx, peer, floatingAsk{Hello: true})
		if err != nil {
			silent = append(silent, peer)
			continue
		}
		prints = append(prints, reply.Print)
	}
	if len(silent) > 0 {
		return nil, fmt.Errorf("every voting Hub must answer and run 1.2.8.0 or newer before a server can belong to the network; no answer from: %s", strings.Join(silent, ", "))
	}
	if len(others) > 0 {
		current, _, err := s.floatingVoters(ctx)
		if err != nil {
			return nil, err
		}
		slices.Sort(others)
		slices.Sort(current)
		if !slices.Equal(others, current) {
			return nil, errors.New("the voting Hubs changed; retry when the roster has settled")
		}
	}
	return prints, nil
}

func floatingSharedSecret(local string, voters []string) error {
	if local == "" {
		return errors.New("OAUTH_CLIENT_SECRET is required before a server can belong to the network")
	}
	if slices.ContainsFunc(voters, func(print string) bool { return print == "" }) {
		return errors.New("every voting Hub needs OAUTH_CLIENT_SECRET before a server can belong to the network")
	}
	if slices.ContainsFunc(voters, func(print string) bool { return print != local }) {
		return errors.New("the voting Hubs hold different OAUTH_CLIENT_SECRET values; make the values equal first")
	}
	return nil
}

func (s *Server) changeFloating(r *http.Request, args map[string]any) (map[string]any, error) {
	from := firstString(args, "from")
	record := floating.Record{Name: firstString(args, "name"), Title: firstString(args, "title"), URL: firstString(args, "url"),
		Owner: firstString(args, "owner_profile_id"), Tools: stringSlice(args["allowed_tools"])}
	headers, err := s.floatingHeaders(r, args)
	if err != nil {
		return nil, err
	}
	moving := firstString(args, "action") == "move"
	previous, replaced := s.floatingAll()[record.Name]
	if moving {
		if replaced {
			return nil, fmt.Errorf("%s exists already; choose another name or remove it first", previous.Target())
		}
		if record, from, err = s.floatingFromMachine(r, record, from, headers); err != nil {
			return nil, err
		}
	}
	var before *floating.Record
	if replaced {
		before, record.Former = &previous, previous.Former
	}
	if err := record.Valid(); err != nil {
		return nil, err
	}
	if s.floatingOwnerUnknown(record.Owner) {
		return nil, fmt.Errorf("there is no access profile %q", record.Owner)
	}
	prints, err := s.floatingPrints(r.Context())
	if err == nil {
		err = floatingSharedSecret(floating.KeyPrint(s.cfg.OAuthClientSecret), prints)
	}
	if err != nil {
		log.Printf("floating MCP placement inactive: %v; keeping existing registrations", err)
		return nil, err
	}
	if record, err = record.Seal(headers, s.cfg.OAuthClientSecret); err != nil {
		return nil, err
	}
	if err := s.storeFloating(record.Name, before, &record); err != nil {
		return nil, err
	}
	saved := s.floatingSummary(record)
	// The machine gives the server up only after it answered at the new address.
	problem := s.tryFloating(r.Context(), record)
	if !moving {
		if problem != "" {
			saved["problem"] = "saved, but it does not answer yet: " + problem
		}
		return saved, nil
	}
	if problem != "" {
		if err := s.storeFloating(record.Name, &record, nil); err != nil {
			problem += "; the new record could not be taken back: " + err.Error()
		}
		return nil, fmt.Errorf("not moved, %s stays as it was: the server does not answer at its new address: %s", from, problem)
	}
	return s.finishFloatingMove(r, record, from)
}

func (s *Server) tryFloating(ctx context.Context, r floating.Record) string {
	outcome := s.sendFloatingFrom(ctx, floatingRun{ID: newID(), Name: r.Name, Revision: r.Revision()}, []string{s.ordered.id})
	if outcome.State != string(remotemcp.Answered) || outcome.Problem != "" {
		return outcome.Problem
	}
	return ""
}

func (s *Server) finishFloatingMove(r *http.Request, record floating.Record, from string) (map[string]any, error) {
	before := record
	record.Former = []floating.Former{{Target: from, Until: s.now().Add(floatingFormerDays * 24 * time.Hour)}}
	if err := s.storeFloating(record.Name, &before, &record); err != nil {
		return nil, err
	}
	saved := s.floatingSummary(record)
	if err := s.moveProfileTarget(from, record.Target()); err != nil {
		return nil, fmt.Errorf("%s works, but the access profiles that name %s were not changed, so the machine keeps its record: %w", record.Target(), from, err)
	}
	host, ref := machineChild(from)
	result, status := s.executeMCPTool(nonAgentWorkflow(r), "control:"+host, "mcp_manage", map[string]any{"action": "remove", "ref": ref}, false, s.cfg.DefaultTimeout, "")
	if status != http.StatusOK || firstString(result, "status") != "completed" {
		saved["problem"] = "it works at the new address, but the machine did not remove its own record; remove " + from + " there: " + mcpManageFailureDetail(result)
	}
	return saved, nil
}

func (s *Server) floatingHeaders(r *http.Request, args map[string]any) (map[string]string, error) {
	given := mapValue(args["headers"])
	if len(given) == 0 {
		return nil, nil
	}
	if containsSecretPlaceholder(given) {
		filled, _, err := s.substituteSecretArgsForRequest(r, given)
		if err != nil {
			return nil, err
		}
		given = filled
	}
	headers := make(map[string]string, len(given))
	for name, raw := range given {
		value, ok := raw.(string)
		if !ok || value == "" || strings.ContainsAny(name+value, "\r\n") || strings.Contains(value, "<redacted") {
			return nil, fmt.Errorf("header %q needs a plain value or <secret:NAME>", name)
		}
		headers[name] = value
	}
	return headers, nil
}

func (s *Server) floatingOwnerUnknown(owner string) bool {
	if owner == "" {
		return false
	}
	profiles, err := s.accessProfilesSnapshot()
	_, known := profiles[owner]
	return err != nil || !known
}

func machineChild(target string) (host, ref string) {
	host, ref, _ = strings.Cut(strings.TrimPrefix(target, "mcp:shell:"), ":")
	return host, ref
}

// floatingFromMachine reads what a machine keeps about its server. Secrets do
// not leave the machine, so a server with headers needs them named again.
func (s *Server) floatingFromMachine(r *http.Request, record floating.Record, target string, headers map[string]string) (floating.Record, string, error) {
	from, err := s.canonicalPublicTarget(target)
	if err != nil {
		return record, from, err
	}
	host, ref := machineChild(from)
	if !strings.HasPrefix(from, "mcp:shell:") || host == "" || ref == "" {
		return record, from, errors.New("from must be a server on a machine: mcp:shell:<host>:<ref>")
	}
	result, _ := s.executeMCPTool(nonAgentWorkflow(r), "control:"+host, "mcp_manage", map[string]any{"action": "list"}, false, s.cfg.DefaultTimeout, "")
	rows, err := extractMCPManageAgents(result)
	if err != nil {
		return record, from, fmt.Errorf("%s did not show its servers: %w", host, err)
	}
	i := slices.IndexFunc(rows, func(row map[string]any) bool { return firstString(row, "ref") == ref })
	if i < 0 {
		return record, from, fmt.Errorf("%s has no server %q", host, ref)
	}
	row := rows[i]
	switch {
	case firstString(row, "transport") != "streamable-http" || firstString(row, "protocol_adapter") != "":
		return record, from, errors.New("only a server reached over streamable HTTP can leave its machine; this one runs on it")
	case len(mapValue(row["oauth"])) > 0:
		return record, from, errors.New("this server signs in with OAuth and its tokens stay on the machine, so it cannot be moved")
	case len(headers) == 0 && (len(mapValue(row["headers"])) > 0 || row["has_protected_headers"] == true):
		return record, from, errors.New("this server needs request headers, and the machine does not show them; pass headers with <secret:NAME> values")
	}
	if record.URL == "" {
		record.URL = firstString(row, "url")
	}
	if strings.Contains(record.URL, "redacted") {
		return record, from, errors.New("the address of this server holds a secret that the machine does not show; pass url yourself")
	}
	if record.Title == "" {
		record.Title = firstString(row, "name")
	}
	if len(record.Tools) == 0 {
		record.Tools = stringSlice(row["tool_allowlist"])
	}
	if owner := firstString(row, "owner_profile_id"); record.Owner == "" {
		record.Owner = owner
	} else if record.Owner != owner {
		return record, from, errors.New("a move keeps the owner of the server; change the owner afterwards")
	}
	return record, from, nil
}

// moveProfileTarget lets every profile that names the old address go on.
func (s *Server) moveProfileTarget(from, to string) error {
	s.mu.Lock()
	identity := approvedTargetIdentity(from, targetAgentMap(s.publicAgentsLocked(nil)))
	s.mu.Unlock()
	named := func(p AccessProfile) bool {
		_, changed := profileWithMovedTarget(p, from, identity, to)
		return changed
	}
	profiles, err := s.accessProfilesSnapshot()
	if err != nil {
		return err
	}
	touched := false
	for _, p := range profiles {
		touched = touched || named(p)
	}
	if !touched {
		return nil
	}
	_, err = s.updateAccessProfiles(func(profiles map[string]AccessProfile) error {
		for id, p := range profiles {
			if next, changed := profileWithMovedTarget(p, from, identity, to); changed {
				next.Version, next.UpdatedAt = p.Version+1, s.now().UTC()
				profiles[id] = next
			}
		}
		return nil
	})
	return err
}

func profileWithMovedTarget(p AccessProfile, from, identity, to string) (AccessProfile, bool) {
	p, changed := cloneAccessProfile(p), false
	moved := func(target string) string {
		if target != from && (identity == "" || p.TargetIdentities[target] != identity) {
			return target
		}
		changed = true
		return to
	}
	pair := func(entry string) string {
		if target, tool, paired := strings.Cut(entry, "/"); paired {
			return moved(target) + "/" + tool
		}
		return entry
	}
	for i := range p.AllowedTargets {
		p.AllowedTargets[i] = moved(p.AllowedTargets[i])
	}
	for i := range p.AllowedTools {
		p.AllowedTools[i] = pair(p.AllowedTools[i])
	}
	for i := range p.DeniedTools {
		p.DeniedTools[i] = pair(p.DeniedTools[i])
	}
	for i := range p.ToolRules {
		p.ToolRules[i].Target = moved(p.ToolRules[i].Target)
	}
	return p, changed
}

// keepFloatingSealed moves the headers to a new OAUTH_CLIENT_SECRET as soon as
// every voting Hub has it. Until then all of them open the old seal with
// OAUTH_CLIENT_SECRET_PREVIOUS.
func (s *Server) keepFloatingSealed(ctx context.Context) {
	tick := time.NewTicker(floatingUpkeep)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.resealFloating(ctx)
		}
	}
}

func (s *Server) resealFloating(ctx context.Context) {
	print := floating.KeyPrint(s.cfg.OAuthClientSecret)
	old := func(r floating.Record) bool { return r.Header != nil && r.Header.Print != print }
	var stale []floating.Record
	for _, r := range s.floatingAll() {
		if old(r) {
			stale = append(stale, r)
		}
	}
	if len(stale) == 0 || print == "" || s.ordered.mesh != nil && !s.leads(s.ordered.id) {
		return
	}
	prints, err := s.floatingPrints(ctx)
	if err != nil {
		return
	}
	for _, r := range stale {
		next, moved, err := r.Reseal(s.cfg.OAuthClientSecret, s.cfg.PreviousSecret, prints)
		if err == nil && moved {
			err = s.storeFloating(r.Name, &r, &next)
		}
		if err != nil {
			log.Printf("floating MCP headers were not sealed again name=%s: %v", r.Name, err)
		}
	}
}
