package connectionrights

import (
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/authority/originalenvelope"
)

// A node outside home holds signed decisions and no signing key. It must not be
// able to act for a connection that never came to it. A decision can therefore
// carry commitments to the credentials of its connection. Whoever delivers a
// command shows the credential digest behind one of them, and only a node that
// received the credential itself knows that digest. A node that can lead signs
// the delivery instead, so digests never leave home.
//
// A commitment is one more permission of the signed record. An executor of the
// previous version reads such a record and ignores it.
const (
	// OfferField carries the signature of a node that can lead.
	OfferField = "connection_offer"
	// ProofField carries the digest shown by a node that cannot sign.
	ProofField = "connection_proof"

	proofTool  = "proof"
	maxProofs  = 4
	proofLabel = "bezhands/connection-proof/v1\x00"
	offerLabel = "bezhands/connection-offer/v1\x00"
	hubInfo    = "bezhands/connection-proof/hub/v1"
)

// commitment hides a digest. Token secrets are random, so it cannot be guessed.
func commitment(digest string) string {
	sum := sha256.Sum256([]byte(proofLabel + digest))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func commitments(digests []string) []originalenvelope.Permission {
	allow := make([]originalenvelope.Permission, 0, len(digests))
	for _, digest := range digests[:min(len(digests), maxProofs)] {
		allow = append(allow, originalenvelope.Permission{Tool: proofTool, Action: commitment(digest)})
	}
	return allow
}

// HubDigest stands for work that a Hub starts itself. It has no client, and a
// node without the shared secret must not be able to claim it.
func HubDigest(secret string) (string, error) {
	if secret == "" {
		return "", ErrInvalid
	}
	raw, err := hkdf.Key(sha256.New, []byte(secret), nil, hubInfo, sha256.Size)
	return hex.EncodeToString(raw), err
}

// NeedsProof reports whether a decision admits only a proven delivery.
func NeedsProof(record Record) bool {
	return slices.ContainsFunc(record.Record.Allow, func(p originalenvelope.Permission) bool { return p.Tool == proofTool })
}

// SameMachines compares two decisions apart from their credentials, version and
// end. A connection changes its credential without changing its rights.
func SameMachines(a, b Record) bool {
	rights := func(record Record) []originalenvelope.Permission {
		return slices.DeleteFunc(slices.Clone(record.Record.Allow), func(p originalenvelope.Permission) bool { return p.Tool == proofTool })
	}
	return slices.Equal(rights(a), rights(b))
}

// Proves reports whether digest belongs to a credential of this connection.
func Proves(record Record, digest string) bool {
	return digest != "" && slices.Contains(record.Record.Allow, originalenvelope.Permission{Tool: proofTool, Action: commitment(digest)})
}

func offerBytes(machine, job string) []byte {
	return []byte(offerLabel + machine + "\x00" + job)
}

// SignOffer vouches for the delivery of one job to one machine. Another machine
// refuses it, so a receiver cannot pass it on as its own.
func SignOffer(key ed25519.PrivateKey, machine, job string) string {
	if len(key) != ed25519.PrivateKeySize || machine == "" || job == "" {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, offerBytes(machine, job)))
}

func VerifyOffer(key ed25519.PublicKey, machine, job, signature string) bool {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(signature)
	return err == nil && len(raw) == ed25519.SignatureSize && len(key) == ed25519.PublicKeySize && machine != "" && job != "" &&
		ed25519.Verify(key, offerBytes(machine, job), raw)
}

const rootLabel = "bezhands-root/1\x00"

// RootField carries a root permit beside a queued command.
const RootField = "root_permit"

// SignRoot is the owner's answer for one job on one machine, for a machine
// whose root service trusts only this signature and not its own client.
func SignRoot(key ed25519.PrivateKey, machine, job string, until time.Time) string {
	if len(key) != ed25519.PrivateKeySize || machine == "" || job == "" {
		return ""
	}
	end := strconv.FormatInt(until.Unix(), 10)
	return end + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(rootLabel+machine+"\x00"+job+"\x00"+end)))
}

// VerifyRoot returns when the permit ends.
func VerifyRoot(key ed25519.PublicKey, machine, job, permit string) (time.Time, bool) {
	end, signature, _ := strings.Cut(permit, ".")
	raw, err := base64.RawURLEncoding.Strict().DecodeString(signature)
	seconds, bad := strconv.ParseInt(end, 10, 64)
	ok := err == nil && bad == nil && len(raw) == ed25519.SignatureSize && len(key) == ed25519.PublicKeySize && machine != "" && job != "" &&
		ed25519.Verify(key, []byte(rootLabel+machine+"\x00"+job+"\x00"+end), raw)
	return time.Unix(seconds, 0), ok
}
