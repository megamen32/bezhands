package hub

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"

	"github.com/megamen32/gptadmin/go-hub/internal/bitwarden"
)

// A login that an agent made for the owner. secret_request with owner_login:true
// marks the saved secret, and the sync creates it in the owner's shared
// Bitwarden folder. From then on it is an ordinary synced secret.

const nameTakenText = "another saved login already has this name; save this one under another name"

const ownerLoginNextStep = "Within a minute it is in the owner's Bitwarden: secret_status by name then says source bitwarden. Tell the owner only the address and this name."

var (
	errOwnerLoginOff    = errors.New("owner_login needs the Bitwarden sync, which is not set up on this hub")
	errOwnerLoginFields = errors.New("owner_login needs name (letters, digits, . _ -), account (the login) and scope (the site)")
	errOwnerLoginFixed  = errors.New("this saved secret cannot be sent to Bitwarden; save the login under another name")
)

// ownerLoginFieldsError tells what a login for a human lacks. The name must be
// one that the title rule keeps as it is, so the name never changes on the way.
func ownerLoginFieldsError(meta SecretRequestMeta) error {
	title := bitwarden.ToSecret(bitwarden.Login{Name: meta.Name}).Name
	if !markLabelPattern.MatchString(meta.Name) || title != meta.Name || meta.Account == "" || len(bitwardenHosts(meta.Scope)) == 0 {
		return errOwnerLoginFields
	}
	return nil
}

// bitwardenHosts are the site addresses of a scope. An app name has no dot.
func bitwardenHosts(scope []string) []string {
	out := []string{}
	for _, entry := range normalizeSecretScopes(scope) {
		if strings.Contains(entry, ".") && !strings.ContainsAny(entry, "*/ ") {
			out = append(out, entry)
		}
	}
	return out
}

func waitsForBitwarden(r persistedSecretRequest) bool {
	return r.OwnerLogin && readyRemembered(r) && r.External == ""
}

// ownerLoginsPending is true when a round has a login to create. A name that
// is taken waits for the regular full read, not for every round.
func ownerLoginsPending(requests map[string]persistedSecretRequest) bool {
	for _, r := range requests {
		if waitsForBitwarden(r) && r.SyncProblem != nameTakenText {
			return true
		}
	}
	return false
}

// ownerLoginStep is what a round does with one waiting login: link it to an
// item that already holds it, create it, or report a problem.
type ownerLoginStep struct {
	Ref      string
	External string
	Problem  string
}

// planOwnerLogins links a login whose item exists already, for example after a
// lost answer, so that no login is created twice.
func planOwnerLogins(requests map[string]persistedSecretRequest, values map[string]string, remote []bitwarden.Secret) []ownerLoginStep {
	taken := map[string]bool{}
	for _, r := range requests {
		if r.OwnerFingerprint == sharedVault && readyRemembered(r) && !waitsForBitwarden(r) {
			taken[strings.ToLower(r.Name)] = true
		}
	}
	linked := linkedItems(requests)
	out := []ownerLoginStep{}
	for _, ref := range sortedRefs(requests) {
		r := requests[ref]
		value, ok := values[ref]
		if !waitsForBitwarden(r) || !ok {
			continue
		}
		step, name := ownerLoginStep{Ref: ref}, strings.ToLower(r.Name)
		if taken[name] {
			step.Problem = nameTakenText
		}
		for _, item := range remote {
			if strings.ToLower(item.Name) != name {
				continue
			}
			if step.Problem == "" && item.Value == value && item.Account == r.Account && !linked[item.External] {
				step.External = item.External
			} else if step.External == "" {
				step.Problem = nameTakenText
			}
		}
		taken[name] = true
		out = append(out, step)
	}
	return out
}

// createOwnerLogins creates the planned logins one by one.
func (s *Server) createOwnerLogins(ctx context.Context, c bitwarden.Client, acc bitwardenAccess, vault bitwarden.Vault,
	snap bitwardenSnapshot, steps []ownerLoginStep) []ownerLoginStep {
	out := append([]ownerLoginStep(nil), steps...)
	for i, step := range out {
		if step.External != "" || step.Problem != "" {
			continue
		}
		r := snap.requests[step.Ref]
		id := ""
		folder, err := bitwarden.TargetFolder(vault.Folders)
		if err == nil {
			var body []byte
			body, err = vault.NewLoginBody(folder, bitwarden.NewLogin{Name: r.Name, Username: r.Account,
				Password: snap.values[step.Ref], Hosts: bitwardenHosts(r.Scope)}, rand.Reader)
			if err == nil {
				err = s.bitwardenCall(ctx, c, acc, func(tok bitwarden.Token) error {
					var callErr error
					id, callErr = c.CreateCipher(ctx, tok, body)
					return callErr
				})
			}
		}
		if err != nil {
			out[i].Problem = pushFailedText + ": " + err.Error()
			continue
		}
		out[i].External = "bitwarden:" + id
	}
	return out
}

// applyOwnerLogins links the created logins and makes them shared, as every
// login of the folder is. It returns a new map and the counts by kind.
func applyOwnerLogins(requests map[string]persistedSecretRequest, steps []ownerLoginStep, hashes map[string]string) (map[string]persistedSecretRequest, map[string]int) {
	out := make(map[string]persistedSecretRequest, len(requests))
	for ref, r := range requests {
		out[ref] = r
	}
	counts := map[string]int{}
	for _, step := range steps {
		r, ok := out[step.Ref]
		if !ok || !waitsForBitwarden(r) {
			continue
		}
		if step.External == "" {
			if r.SyncProblem != step.Problem {
				counts["create_failed"]++
			}
			r.SyncProblem = step.Problem
		} else {
			r.OwnerLogin, r.SyncProblem = false, ""
			r.External, r.ExternalHash, r.OwnerFingerprint = step.External, hashes[step.Ref], sharedVault
			counts["create"]++
		}
		out[step.Ref] = r
	}
	return out, counts
}

// ownerLoginHashes hashes the values that the round sent.
func ownerLoginHashes(key []byte, steps []ownerLoginStep, values map[string]string) map[string]string {
	out := map[string]string{}
	for _, step := range steps {
		out[step.Ref] = bitwarden.ValueHash(key, values[step.Ref])
	}
	return out
}

// sendToBitwarden marks a saved secret of this caller, or a shared one, as a
// login for the owner. A secret that is in Bitwarden already stays as it is.
func (s *SecretStore) sendToBitwarden(ref, owner string, meta SecretRequestMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.requests[ref]
	if ok && r.External != "" {
		return nil
	}
	if !ok || !readyRemembered(r) || (r.OwnerFingerprint != owner && r.OwnerFingerprint != sharedVault) {
		return errOwnerLoginFixed
	}
	next := r
	next.OwnerLogin, next.SyncProblem = true, ""
	if meta.Account != "" {
		next.Account = meta.Account
	}
	if scope := normalizeSecretScopes(meta.Scope); len(scope) > 0 {
		next.Scope = scope
	}
	if err := ownerLoginFieldsError(SecretRequestMeta{Name: next.Name, Account: next.Account, Scope: next.Scope}); err != nil {
		return err
	}
	s.requests[ref] = next
	if err := s.saveStateLocked(); err != nil {
		s.requests[ref] = r
		return err
	}
	return nil
}

func (s *Server) kickForOwnerLogins() {
	s.secretStore.mu.Lock()
	waiting := ownerLoginsPending(s.secretStore.requests)
	s.secretStore.mu.Unlock()
	if waiting {
		s.kickBitwardenSync()
	}
}

// ownerLoginAnswer marks the secret and adds what happens next to the answer.
func (s *Server) ownerLoginAnswer(owner, ref string, meta SecretRequestMeta, answer map[string]any) map[string]any {
	if err := s.secretStore.sendToBitwarden(ref, owner, meta); err != nil {
		return failedSecretResult(err)
	}
	s.kickBitwardenSync()
	step := ownerLoginNextStep
	if answer["found"] == true {
		step = "Saved before, no new password made. " + step
	}
	answer["next_step"] = firstString(answer, "next_step") + " " + step
	return answer
}

// ownerLoginInput is the answer to an agent whose login has no value yet. It
// tells how to hand over a password that lies on a server without seeing it,
// and stays short enough to be shown whole.
func ownerLoginInput(out map[string]any) map[string]any {
	return map[string]any{"status": out["status"], "found": false, "input_url": out["input_url"], "secret_ref": out["secret_ref"], "expires_at": out["expires_at"],
		"next_step": "Not saved yet. Password on a server: READ_COMMAND | tr -d '\\n' | curl -fsS --data-urlencode value@- INPUT_URL. " +
			"New password: repeat with generate:true. Else show input_url to the human. " + ownerLoginNextStep}
}
