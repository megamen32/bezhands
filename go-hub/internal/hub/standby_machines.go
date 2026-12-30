package hub

import (
	"crypto/ed25519"
	"crypto/hmac"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

// The owner approves machines at home only. Home signs the approved machines,
// each with its device key, and hands the list to a standby with the signed
// decisions. A standby approves exactly the machines on that list that report
// the same device key; the shared shell token and a name prove nothing.
// The format is connectionrights.MachineList.

// approvedMachines are the machines the owner approved that report a device
// key. A machine without one cannot be told from another holder of the token.
func approvedMachines(agents map[string]*Agent) []connectionrights.Machine {
	var machines []connectionrights.Machine
	for _, id := range slices.Sorted(maps.Keys(agents)) {
		a := agents[id]
		name, shell := strings.CutPrefix(id, "shell:")
		if !shell || a == nil || a.Kind != "virtual_shell" || a.Status == "disabled" || a.Status == "awaiting_approval" || !truthyAny(a.Meta["approved"]) {
			continue
		}
		m := connectionrights.Machine{Name: name, ServerID: firstString(a.Meta, "server_id"),
			PublicKey: firstString(a.Meta, "public_key"), Fingerprint: firstString(a.Meta, "fingerprint")}
		if m.ServerID != "" && m.Fingerprint != "" && connectionrights.Fingerprint(m.PublicKey) == m.Fingerprint {
			machines = append(machines, m)
		}
	}
	return machines
}

// signedMachines signs the approved machines with the key of the decisions
// key, if this node holds it.
func (s *Server) signedMachines(key string) *connectionrights.MachineList {
	signer, err := connectionrights.SigningKey(s.cfg.OAuthClientSecret)
	if err != nil || connectionrights.EncodeKey(signer.Public().(ed25519.PublicKey)) != key {
		return nil
	}
	s.mu.Lock()
	machines := approvedMachines(s.agents)
	for i, m := range machines {
		hash := firstString(s.agents["shell:"+m.Name].Meta, shellTokenHashMetaKey)
		if hash == "" && s.cfg.ShellToken != "" {
			hash = shellTokenHash(s.cfg.ShellToken)
		}
		machines[i].ShellTokenHash = hash
	}
	s.mu.Unlock()
	list, err := connectionrights.SignMachines(signer, machines)
	if err != nil {
		return nil
	}
	return &list
}

// standbyShellAuthenticated accepts the node's own executor by the credential
// made at start, and any other machine by the hash home signed. The node's
// generated SHELL_TOKEN opens nothing here.
func (s *Server) standbyShellAuthenticated(r *http.Request) bool {
	target, err := executorTarget(r)
	token := bearerToken(r)
	if err != nil || target == "" || token == "" {
		return false
	}
	s.mu.Lock()
	local := s.localExecutorTokens[target]
	s.mu.Unlock()
	if local != "" {
		return tokenMatches(r, local)
	}
	c := &s.connectionRights
	c.mu.RLock()
	list, key := c.bundle.Machines, c.key
	c.mu.RUnlock()
	if list == nil || connectionrights.VerifyMachines(key, *list) != nil {
		return false
	}
	for _, m := range list.Machines {
		if target == "shell:"+m.Name {
			return hmac.Equal([]byte(m.ShellTokenHash), []byte(shellTokenHash(token)))
		}
	}
	return false
}

// standbyMachineApproved is the approval of a machine on a standby: home's
// signed list names it with the device key it reports now.
func (s *Server) standbyMachineApproved(agentID string, identity map[string]string) bool {
	c := &s.connectionRights
	c.mu.RLock()
	list, key := c.bundle.Machines, c.key
	c.mu.RUnlock()
	return list != nil && connectionrights.VerifyMachines(key, *list) == nil &&
		list.Approves(strings.TrimPrefix(agentID, "shell:"), identity["server_id"], identity["public_key"], identity["fingerprint"])
}

// standbyTargetRefusal refuses at once a call a standby must not queue, also
// for a machine it never saw: a machine at home never polls a standby.
func (s *Server) standbyTargetRefusal(target string) string {
	for _, prefix := range []string{"shell:", "file:", "control:"} {
		if name, found := strings.CutPrefix(target, prefix); found && name != "hub" {
			return s.standbyShellRefusal(canonicalShellQueueName(name), false)
		}
	}
	return ""
}
