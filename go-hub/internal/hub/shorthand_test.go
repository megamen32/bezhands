package hub

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"time"
)

// Short forms of production calls, used only by the tests of this package.

func readAccessProfilesState(statePath string) (map[string]AccessProfile, error) {
	return loadAccessProfilesFile(&accessFileCache{}, statePath, time.Time{})
}

func (s *Server) childSchemaForRequest(r *http.Request, child Agent) map[string]any {
	if !agentOwnerConnectionAllowed(r, child) {
		return map[string]any{"server_id": child.AgentID, "status": "failed", "error": connectionOwnerRPCError()}
	}
	s.mu.Lock()
	id, createdAt := s.newOwnerTaskID(s.localReadbackOwnerIDLocked())
	receipt := &relayJob{ID: id, AgentID: child.AgentID, Caller: taskCallerFromRequest(r), CreatedAt: createdAt, TraceID: requestTraceID(r), TraceParent: requestTraceParent(r)}
	if err := s.dispatchChildSchemaLocked(r, child, receipt); err != nil {
		s.mu.Unlock()
		return taskPersistenceFailure(err)
	}
	s.mu.Unlock()
	// A schema facade has a bounded synchronous window, then returns the same
	// durable receipt. Reading it neither resubmits nor allocates another job.
	deadline := time.Now().Add(minDuration(s.cfg.DefaultTimeout, 3*time.Second))
	for {
		response, _ := s.childSchemaJobForRequest(r, id)
		status := firstString(response, "status")
		if status == "completed" || status == "failed" || status == "cancelled" {
			return response
		}
		if time.Now().After(deadline) {
			response["background"] = true
			return response
		}
		if r != nil && r.Context().Err() != nil {
			return response
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// dispatch mirrors the ordinary execute path for one nested call, in the same
// order, so authorization can never be weaker than a direct call.
func (b *codeModeBridge) dispatch(callRequest *http.Request, target, tool string, callArgs, contract map[string]any, timeout time.Duration, idempotencyKey string) (map[string]any, int) {
	return b.dispatchMode(callRequest, target, tool, callArgs, contract, timeout, idempotencyKey, false)
}

func resolveCodeModeLimits(args map[string]any) (codeModeLimits, error) {
	return resolveCodeModeLimitsWithOutput(args, codeModeDefaultOutBytes, codeModeMaxOutBytes)
}

// resetCodexCallerBanCache drops the cached rule so a test or an operator
// action takes effect immediately.
func resetCodexCallerBanCache() {
	codexCallerBanState.Lock()
	codexCallerBanState.loadedAt = time.Time{}
	codexCallerBanState.Unlock()
}

// health reports the decision inputs behind the write gate so ingress and
// update admission can tell a fenced reader from a node without an observer.
func (o *orderedControl) health() map[string]any {
	return o.healthContext(context.Background())
}

// rewriteShellMarks turns each mark in script into a reference to an
// environment variable GPTADMIN_MARK_n, by quoting context. env maps the
// variable names to the mark keys. Marks that stay text are listed in leftAsText.
func rewriteShellMarks(script string) (out string, env map[string]string, leftAsText []string) {
	scan := scanShellMarks(script, script, 1, true)
	return scan.out, scan.env, scan.left
}

// NewSecretStore loads or creates the AES-256-GCM key and persistent request state.
func NewSecretStore(configDir, storeDir, keyFile string, now func() time.Time) (*SecretStore, error) {
	return newSecretStore(configDir, storeDir, keyFile, filepath.Join(storeDir, "requests.json"), now)
}

func (s *Server) resolveSecretEnvForRequest(r *http.Request, target string, args map[string]any) (map[string]any, []string, error) {
	marked, err := s.markShellArgs(r, target, args)
	if err != nil {
		return nil, nil, err
	}
	return s.resolveSecretEnvForMarked(r, target, marked)
}

func (s *Server) enqueueRelay(agentID, method string, params map[string]any) string {
	return s.enqueueRelayWithTraceParentForRequest(nil, agentID, method, params, "", "")
}

func (s *Server) issueManagedMCPToken(clientID string, ttlDays int, origin, resource string) (string, managedMCPToken, error) {
	return s.issueManagedMCPTokenWithMode(clientID, ttlDays, origin, resource, accessModeFull, "")
}

func (s *Server) issueOAuthAccessToken(clientID, resource, scope string) (string, error) {
	return s.issueOAuthConnectionToken(managedMCPToken{ClientID: clientID, Audience: resource, Scope: scope})
}

func (s *Server) issueOAuthRefreshToken(clientID, resource, scope string) (string, managedMCPToken, error) {
	return s.issueOAuthRefreshGrant(clientID, resource, scope, "", nil)
}

func (s *Server) issueOAuthRefreshGrant(clientID, resource, scope, redirect string, replacement *oauthRefreshReplacement) (string, managedMCPToken, error) {
	token, record, err := newOAuthRefreshToken(clientID, resource, scope, s.now())
	if err != nil {
		return "", managedMCPToken{}, err
	}
	s.mu.Lock()
	if redirect != "" && slices.Contains(s.oauthClients[clientID].RedirectURIs, redirect) {
		record.OAuthRedirectDigest = oauthRefreshRedirectDigest(redirect)
	}
	err = s.saveOAuthRefreshGrantLocked(record, replacement)
	s.mu.Unlock()
	if err != nil {
		return "", managedMCPToken{}, err
	}
	return token, record, nil
}

func (s *Server) oauthRefreshTokenRecord(token, clientID, resource string) (managedMCPToken, bool) {
	record, err := s.lookupOAuthRefresh(token, clientID, resource)
	return record, err == nil
}

func (s *Server) rotateOAuthRefreshToken(token string, oldRecord, newRecord managedMCPToken) bool {
	return s.commitOAuthRefresh(token, oldRecord, &newRecord) == nil
}

func loadStartupInstructions(cfg Config) string {
	instructions, _ := loadStartupInstructionsWithUpdatedAt(cfg)
	return instructions
}

// readTaskState is a full export/test read; startup and normal saves never
// load or serialize unrelated completed results.
func (s *Server) readTaskState() (persistedTaskState, error) { return s.readTaskRecords() }

func (s *Server) mcpTaskCancel(taskID, owner string) (any, any) {
	return s.mcpTaskCancelAtRevision(taskID, owner, nil)
}

func persistableShellResult(j *shellJob) any {
	return compactPersistedOutput(redactSecretValues(j.Result, j.SecretValues))
}

func boundPersistedResult(value any) (any, error) {
	return boundPersistedResultWithLimit(value, persistedResultLimit)
}

func boundPersistedMapResult(value map[string]any) (map[string]any, error) {
	return boundPersistedMapResultWithLimit(value, persistedResultLimit)
}

func (e *telemetryExporter) flush(timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = time.Second
	}
	done := make(chan struct{})
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case e.queue <- telemetryExportItem{Done: done}:
	case <-timer.C:
		return false
	}
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

func (s *Server) flushTelemetry(timeout time.Duration) bool {
	if s.telemetryExporter == nil {
		return true
	}
	return s.telemetryExporter.flush(timeout)
}

// compactDiscovery lists every target with its state. Offline, stale and
// failed machines stay visible by default: "the machine is gone" must not
// really mean "offline and hidden". Rows collapse to machine cards (name,
// label, address, state, last seen); the status filter narrows. Devices
// waiting for approval are always named: that is the one actionable state,
// and approve_pending_server needs their exact server_id.
func compactDiscovery(raw, args map[string]any) map[string]any {
	return discoveryView(raw, args, false, nil)
}

func oauthProfileDescription(profile AccessProfile, agents map[string]Agent) string {
	return `<table class="rights">` + oauthProfileRows(browserRussian, profile, agents) + `</table>`
}
