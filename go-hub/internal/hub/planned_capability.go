package hub

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const plannedCapabilityPath = "/admin/api/node/planned-capability"

var plannedShortHex = regexp.MustCompile("^[0-9a-f]{32}$")
var plannedCommitHex = regexp.MustCompile("^[0-9a-f]{40}$")
var plannedReleaseBuild = regexp.MustCompile("^[0-9]{1,9}$")

type plannedCapabilityIdentity struct {
	PID         int    `json:"pid"`
	Invocation  string `json:"invocation"`
	Build       string `json:"build_version"`
	Commit      string `json:"git_commit"`
	Node        string `json:"member_node_id"`
	Coordinator string `json:"coordinator_id"`
	Generation  uint64 `json:"authority_generation"`
}

type plannedCapabilityChallenge struct {
	Nonce    string                    `json:"nonce"`
	Expires  int64                     `json:"expires_unix"`
	Expected plannedCapabilityIdentity `json:"expected"`
}

type plannedCapabilityProof struct {
	Schema          string                    `json:"schema"`
	Nonce           string                    `json:"nonce"`
	Expires         int64                     `json:"expires_unix"`
	Identity        plannedCapabilityIdentity `json:"identity"`
	ExactReceipt    bool                      `json:"exact_local_completed_receipt"`
	LocalWriteFence bool                      `json:"local_write_admission_fence"`
}

func plannedCapabilityLocal(r *http.Request) bool {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(peer).IsLoopback() {
		return false
	}
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP"} {
		if r.Header.Get(name) != "" {
			return false
		}
	}
	return true
}

func (id plannedCapabilityIdentity) valid() bool {
	return id.PID > 0 && plannedShortHex.MatchString(id.Invocation) && plannedCommitHex.MatchString(id.Commit) && plannedReleaseBuild.MatchString(id.Build) &&
		validOwnerID(id.Node) && validOwnerID(id.Coordinator) && id.Generation > 0
}

// This is a read-only echo, not a fencing token, and keeps no replay state.
// The caller generates a fresh challenge and consumes its outstanding request
// at most once. Neither a proof nor its nonce grants any subsequent access.
func plannedCapabilityProbe(ctl string, now func() time.Time,
	current func(context.Context) (plannedCapabilityIdentity, bool)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		no := func(status int, detail string) { writeJSON(w, status, map[string]string{"code": detail}) }
		bearer, hasBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if ctl == "" || !hasBearer || subtle.ConstantTimeCompare([]byte(ctl), []byte(bearer)) != 1 {
			no(http.StatusUnauthorized, "local_ctl_required")
			return
		}
		if !plannedCapabilityLocal(r) {
			no(http.StatusForbidden, "direct_loopback_required")
			return
		}
		if r.Method != http.MethodPost {
			no(http.StatusMethodNotAllowed, "post_required")
			return
		}
		var c plannedCapabilityChallenge
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&c) != nil || decoder.Decode(new(any)) != io.EOF {
			no(http.StatusBadRequest, "invalid_capability_challenge")
			return
		}
		n := now().Unix()
		if !plannedShortHex.MatchString(c.Nonce) || c.Expires <= n || c.Expires > n+10 || !c.Expected.valid() {
			no(http.StatusPreconditionFailed, "capability_challenge_mismatch")
			return
		}
		actual, ok := current(r.Context())
		if !ok || !actual.valid() || c.Expected != actual || c.Expires <= now().Unix() {
			no(http.StatusPreconditionFailed, "capability_challenge_mismatch")
			return
		}
		writeJSON(w, http.StatusOK, plannedCapabilityProof{Schema: "gptadmin.planned-capability/v1",
			Nonce: c.Nonce, Expires: c.Expires, Identity: actual, ExactReceipt: true, LocalWriteFence: true})
	}
}

func (s *Server) plannedCapabilityHTTP(w http.ResponseWriter, r *http.Request) {
	plannedCapabilityProbe(s.cfg.CtlToken, s.now, s.servingPlannedCapability)(w, r)
}

func (s *Server) servingPlannedCapability(ctx context.Context) (plannedCapabilityIdentity, bool) {
	id := plannedCapabilityIdentity{PID: os.Getpid(), Invocation: os.Getenv("INVOCATION_ID"), Commit: GitCommit, Build: BuildVersion}

	return id, false

	// No fallback to a cached file for this proof: the status must come from
	// the current local observer over the existing authenticated mesh daemon.

	// Ordered mode always requires its live verified daemon above plus
	// the authenticated membership pin and lease below. Deployments with
	// the additional route verifier must also pass that verifier.

}
