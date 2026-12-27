package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// authorityRecords are the domains that one role transfer carries, with the key
// of each image.
var authorityRecords = map[string]string{
	"auth":                     "bundle",
	"membership":               "writer",
	"registry":                 "current",
	"virtual_mcp":              "current",
	"instruction_sets_named":   "current",
	"instruction_sets_default": "current",
	"secret_ingress":           "current",
	"webhooks":                 "current",
	"webhook_routes":           "current",
	"security":                 "settings",
	"webauthn":                 "credentials",
}

// confirmAuthorityImage lets a second member agree to a change of owner-managed
// state before its owner writes the local file.
func (s *Server) confirmAuthorityImage(domain string, value any) error {
	if s.ordered == nil {
		return nil
	}
	return s.ordered.confirmImage(domain, value)
}

// confirmAuthMutation does the same for application tokens and OAuth clients.
// Profile changes already vote on their ordered policy batch.
func (s *Server) confirmAuthMutation(tokens *managedMCPTokenState, clients *oauthClientsState) error {
	if s.ordered == nil || tokens == nil && clients == nil {
		return nil
	}
	return s.ordered.confirmImage("auth", []any{tokens, clients})
}

func (s *Server) effectiveAuthMode() string {
	var owner string
	if s.ordered != nil && s.authContinuityEnabled() {
		owner = s.ordered.view().Roles["coordinator"].Owner
	}
	return s.authModeForOwner(owner)
}

func (s *Server) authModeForOwner(owner string) string {
	if s.ordered != nil && s.authContinuityEnabled() {
		// Ordered authority comes from the signed mesh coordinator view. A
		// static reader setting must not keep the elected coordinator read-only,
		// and a stale writer setting must not keep a non-coordinator writable.
		if owner == s.ordered.id && s.authInitialized && !s.authState.ReadOnly && !s.rightsUnconfirmed.Load() {
			return "writer"
		}
		if s.ordered.statusFile != "" || s.ordered.mesh != nil {
			return "reader"
		}
	}
	return s.cfg.AuthMode
}

func (s *Server) materializeInstructionSets(values map[string]json.RawMessage) error {
	instructionSetsProcessMu.Lock()
	defer instructionSetsProcessMu.Unlock()
	s.instructionWriteMu.Lock()
	defer s.instructionWriteMu.Unlock()
	var named instructionSetsState
	if err := json.Unmarshal(values["instruction_sets_named/current"], &named); err != nil {
		return fmt.Errorf("decode named instruction state: %w", err)
	}
	if named.Sets == nil {
		return errors.New("named instruction snapshot is empty")
	}
	for id, set := range named.Sets {
		if err := validateNamedInstructionSetID(id); err != nil || set.ID != id || set.Version != instructionSetVersion(set.Content) {
			return fmt.Errorf("invalid committed instruction set %q", id)
		}
		if err := validateInstructionContent(set.Content); err != nil {
			return err
		}
	}
	if err := writeInstructionSetsStateAtomic(s.instructionSetsStatePath(), named.Sets); err != nil {
		return fmt.Errorf("materialize named instructions: %w", err)
	}
	s.instructionSetsMu.Lock()
	s.instructionSets = cloneInstructionSets(named.Sets)
	s.instructionSetsMu.Unlock()

	var defaultSet InstructionSet
	if err := json.Unmarshal(values["instruction_sets_default/current"], &defaultSet); err != nil {
		return fmt.Errorf("decode default instruction state: %w", err)
	}
	if defaultSet.ID != defaultInstructionSetID || defaultSet.Version != instructionSetVersion(defaultSet.Content) {
		return errors.New("invalid committed default instruction set")
	}
	if err := validateInstructionContent(defaultSet.Content); err != nil {
		return err
	}
	if inline, configured := effectiveInlineStartupInstructions(s.cfg.StartupInstructions); configured {
		if instructionSetVersion(inline) != defaultSet.Version {
			return errors.New("local inline startup instructions conflict with committed authority")
		}
	} else {
		result, err := writeInstructionContentAtomic(s.cfg.StartupInstructionsFile, defaultSet.Content)
		if err != nil && !result.Committed {
			return fmt.Errorf("materialize default instructions: %w", err)
		}
		if result.UpdatedAt != nil {
			defaultSet.UpdatedAt = result.UpdatedAt
		}
	}
	s.instructionMu.Lock()
	s.instructionSet = cloneInstructionSet(defaultSet)
	s.instructionMu.Unlock()
	return nil
}

// materializeAuthorityValues shares domain validation with the offline role transfer.
// The caller owns the auth generation gate and provides an explicit membership transition.
func (s *Server) materializeAuthorityValues(values map[string]json.RawMessage, promote func(*nodeMembershipState) error) error {
	if err := s.materializeInstructionSets(values); err != nil {
		return err
	}
	registryKey := "registry/current"
	var registry persistentRegistryState
	if err := json.Unmarshal(values[registryKey], &registry); err != nil {
		return fmt.Errorf("decode committed registry state: %w", err)
	}
	if err := s.materializeRegistry(registry); err != nil {
		return err
	}
	var virtual virtualMCPState
	if err := json.Unmarshal(values["virtual_mcp/current"], &virtual); err != nil {
		return fmt.Errorf("decode virtual MCP state: %w", err)
	}
	s.mu.Lock()
	s.virtualMCP = map[string]bool{}
	for id, enabled := range virtual.Enabled {
		if _, ok := virtualMCPDefinitions[id]; !ok && enabled {
			s.mu.Unlock()
			return fmt.Errorf("unknown committed virtual MCP %q", id)
		}
		s.virtualMCP[id] = enabled
	}
	if err := writeVirtualMCPState(s.virtualMCPStatePath(), virtual); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("materialize virtual MCP state: %w", err)
	}
	s.mu.Unlock()

	var routes map[string]WebhookRoute
	if err := json.Unmarshal(values["webhook_routes/current"], &routes); err != nil {
		return fmt.Errorf("decode webhook routes: %w", err)
	}
	if err := s.materializeWebhookRoutes(routes); err != nil {
		return err
	}
	var webhookState persistedWebhookState
	if err := json.Unmarshal(values["webhooks/current"], &webhookState); err != nil {
		return fmt.Errorf("decode webhook receipts: %w", err)
	}
	if err := s.materializeWebhooks(webhookState); err != nil {
		return err
	}
	var security securitySettings
	if err := json.Unmarshal(values["security/settings"], &security); err != nil {
		return fmt.Errorf("decode security state: %w", err)
	}
	s.mu.Lock()
	if err := saveSecuritySettings(s.securityPath, security, s.securityKey()); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("materialize security state: %w", err)
	}
	s.security = security
	s.mu.Unlock()

	var webauthn webAuthnState
	if err := json.Unmarshal(values["webauthn/credentials"], &webauthn); err != nil {
		return fmt.Errorf("decode WebAuthn state: %w", err)
	}
	s.mu.Lock()
	if err := saveWebAuthnState(s.webauthnPath, webauthn); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("materialize WebAuthn state: %w", err)
	}
	s.webauthnState = webauthn
	s.mu.Unlock()

	var secretState secretIngressState
	if err := json.Unmarshal(values["secret_ingress/current"], &secretState); err != nil {
		return fmt.Errorf("decode secret ingress state: %w", err)
	}
	if s.secretStore == nil {
		return errors.New("local secret store is unavailable")
	}
	if err := s.secretStore.restoreAuthorityState(secretState); err != nil {
		return fmt.Errorf("materialize secret ingress state: %w", err)
	}
	var authBundle authSnapshot
	if err := json.Unmarshal(values["auth/bundle"], &authBundle); err != nil {
		return fmt.Errorf("decode auth bundle: %w", err)
	}
	var membership *nodeMembershipState
	if err := json.Unmarshal(values["membership/writer"], &membership); err != nil {
		return fmt.Errorf("decode membership state: %w", err)
	}
	if s.authLocalID == "" {
		return errors.New("local auth identity is unavailable")
	}
	if authBundle.WriterID != s.authLocalID || s.authState.ReadOnly || s.authState.Digest != authSnapshotDigest(authBundle) {
		if authBundle.Generation < s.authState.Generation {
			authBundle.Generation = s.authState.Generation
		}
		if authBundle.Generation == math.MaxUint64 {
			return errors.New("auth generation is exhausted")
		}
		authBundle.Generation++
		authBundle.WriterID = s.authLocalID
	}
	// The caller holds authMu exclusively across reading and applying the image.
	s.mu.Lock()
	if err := s.validateAuthSnapshot(authBundle); err != nil {
		s.mu.Unlock()
		return err
	}
	if err := s.writeAuthSnapshotLocked(authBundle, false); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("materialize auth state: %w", err)
	}
	s.mu.Unlock()

	if err := promote(membership); err != nil {
		return err
	}
	return nil
}

func (s *Server) materializeRegistry(state persistentRegistryState) error {
	path := s.registryStatePath()
	if path == "" {
		return errors.New("registry state path is unavailable")
	}
	s.mu.Lock()
	localTokens := make(map[string]string, len(s.localExecutorTokens))
	for id, token := range s.localExecutorTokens {
		localTokens[id] = token
	}
	if state.Agents == nil {
		state.Agents = make(map[string]Agent)
	}
	for id, identity := range s.localExecutors {
		// Pending self-enrollment also uses localExecutors with an empty
		// identity; it must never become an approved pinned executor here.
		if identity["server_id"] == "" || identity["public_key"] == "" || identity["fingerprint"] == "" {
			continue
		}
		if committed, exists := state.Agents[id]; exists {
			if committed.Status == "disabled" {
				continue
			}
			if approved, recorded := committed.Meta["approved"]; recorded && !truthy(approved) {
				continue
			}
			conflicting := false
			for key, value := range identity {
				raw, recorded := committed.Meta[key]
				old, valid := raw.(string)
				if recorded && (!valid || (old != "" && old != value)) {
					conflicting = true
					break
				}
			}
			if conflicting {
				continue
			}
		}
		local := state.Agents[id]
		meta := make(map[string]any, len(local.Meta)+len(identity)+2)
		for key, value := range local.Meta {
			meta[key] = value
		}
		meta["approved"], meta["local_executor"] = true, true
		for key, value := range identity {
			meta[key] = value
		}
		local.AgentID = id
		if local.Name == "" {
			local.Name = "Shell: " + strings.TrimPrefix(id, "shell:")
		}
		local.Kind, local.Transport, local.Status = "virtual_shell", "long_poll", "online"
		local.LastSeen, local.OfflineSince, local.StaleSince = nowFloat(), 0, 0
		if len(local.Capabilities) == 0 {
			local.Capabilities = []string{"shell", "system", "tasks", "logs"}
		}
		local.Meta = meta
		state.Agents[id] = local
	}
	state.LocalExecutorTokens = localTokens
	err := withStateFileLock(path, func() error { return writeAccessStateJSON(path, state, 16<<20) })
	if err != nil {
		s.mu.Unlock()
		return fmt.Errorf("materialize registry state file: %w", err)
	}
	s.agents = map[string]*Agent{}
	s.relayCredentials = map[string]string{}
	s.relayEnrollments = map[string]relayEnrollment{}
	s.localExecutorTokens = localTokens
	s.settings = defaultHubSettings()
	s.settingsRevision = 0
	s.settingsHistory = nil
	s.agentPolicies = map[string]agentCleanupPolicy{}
	s.tombstones = nil
	if err := s.loadRegistryState(); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("load materialized registry state: %w", err)
	}
	s.mu.Unlock()
	return nil
}

func (s *Server) materializeWebhookRoutes(routes map[string]WebhookRoute) error {
	items := make([]WebhookRoute, 0, len(routes))
	for id, route := range routes {
		if id == "" || route.ID != id {
			return errors.New("invalid committed webhook route identity")
		}
		items = append(items, route)
	}
	if err := validateWebhookRoutes(items); err != nil {
		return fmt.Errorf("invalid committed webhook routes: %w", err)
	}
	s.mu.Lock()
	s.webhookRoutes = webhookRouteMap(items)
	s.mu.Unlock()
	return nil
}

func (s *Server) materializeWebhooks(state persistedWebhookState) error {
	path := s.webhookStatePath()
	if path == "" {
		return errors.New("webhook state path is unavailable")
	}
	s.mu.Lock()
	s.webhookStateWriteMu.Lock()
	if err := writeAccessStateJSON(path, state, 16<<20); err != nil {
		s.webhookStateWriteMu.Unlock()
		s.mu.Unlock()
		return fmt.Errorf("write committed webhook state: %w", err)
	}
	s.webhookJobs = map[string]*webhookJob{}
	s.webhookDeliveries = map[string]*webhookDelivery{}
	err := s.loadWebhookState()
	s.webhookStateWriteMu.Unlock()
	s.mu.Unlock()
	if err != nil {
		return fmt.Errorf("load committed webhook state: %w", err)
	}
	return nil
}
