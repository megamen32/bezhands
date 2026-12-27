package security

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Identity struct {
	Name        string             `json:"name"`
	ServerID    string             `json:"server_id"`
	PublicKey   string             `json:"public_key"`
	Fingerprint string             `json:"fingerprint"`
	PrivateKey  ed25519.PrivateKey `json:"-"`
}

const (
	identityKeyFile    = "shellmcp_ed25519"
	identityPublicFile = "shellmcp_ed25519.pub"
	identityFile       = "shellmcp_identity.json"
)

// identityReadWait bounds the wait for a complete identity file: 1278 and older
// rewrite it in place for every command, so it can be empty for a moment.
const identityReadWait = time.Second

type storedIdentity struct {
	Identity
	CreatedAt int64 `json:"created_at"`
}

// LoadIdentity returns the identity of this device and creates what is missing.
// known, if given, returns the name and server_id under which the containing Hub
// already knows a key: a file that lost its own gets them back.
func LoadIdentity(dir, name string, known func(fingerprint string) (name, serverID string)) (*Identity, error) {
	if name == "" {
		if h, err := os.Hostname(); err == nil {
			name = h
		}
	}
	if dir == "" {
		return nil, fmt.Errorf("identity dir is empty")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	priv, err := readIdentityKey(dir)
	// Only a missing key is replaced. A key that cannot be read now is still the
	// device's key.
	if errors.Is(err, fs.ErrNotExist) {
		priv, err = createIdentityKey(dir)
	}
	if err != nil {
		return nil, err
	}
	stored, err := readIdentityFile(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("identity file is damaged and will be written again: %v", err)
	}
	if stored.CreatedAt == 0 {
		stored.CreatedAt = time.Now().Unix()
	}
	ident := stored.Identity
	ident.setKey(priv)
	if known != nil {
		if knownName, id := known(ident.Fingerprint); id != "" && id != ident.ServerID {
			log.Printf("identity file had server_id %q, the Hub knows this key as %q: restored", ident.ServerID, id)
			ident.ServerID = id
			if ident.Name == "" {
				ident.Name = knownName
			}
		}
	}
	if ident.Name == "" {
		ident.Name = name
	}
	if ident.ServerID == "" {
		ident.ServerID = "go-shellmcp-" + randomHex(8)
	}

	identJSON, _ := json.MarshalIndent(map[string]any{
		"created_at":  stored.CreatedAt,
		"fingerprint": ident.Fingerprint,
		"name":        ident.Name,
		"public_key":  ident.PublicKey,
		"server_id":   ident.ServerID,
	}, "", "  ")
	if err := errors.Join(
		replaceIfChanged(filepath.Join(dir, identityPublicFile), []byte(ident.PublicKey+"\n"), 0o644),
		replaceIfChanged(filepath.Join(dir, identityFile), append(identJSON, '\n'), 0o600),
	); err != nil {
		log.Printf("identity file not saved: %v", err)
	}
	return &ident, nil
}

// ReadIdentity returns the existing identity and never writes. A command worker
// uses it: many of them start at once, beside the process that owns the file.
func ReadIdentity(dir string) (*Identity, error) {
	priv, err := readIdentityKey(dir)
	if err != nil {
		return nil, err
	}
	stored, err := readIdentityFile(dir)
	if err != nil {
		return nil, err
	}
	stored.Identity.setKey(priv)
	return &stored.Identity, nil
}

func (i *Identity) setKey(priv ed25519.PrivateKey) {
	i.PrivateKey = priv
	i.PublicKey = B64(priv.Public().(ed25519.PublicKey))
	i.Fingerprint = Fingerprint(i.PublicKey)
}

func readIdentityKey(dir string) (ed25519.PrivateKey, error) {
	path := filepath.Join(dir, identityKeyFile)
	pemBytes, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("invalid PEM private key %s", path)
	}
	keyAny, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	priv, ok := keyAny.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("private key is %T, not ed25519", keyAny)
	}
	return priv, nil
}

func createIdentityKey(dir string) (ed25519.PrivateKey, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	return priv, replaceIfChanged(filepath.Join(dir, identityKeyFile), pemBytes, 0o600)
}

func readIdentityFile(dir string) (storedIdentity, error) {
	for deadline := time.Now().Add(identityReadWait); ; time.Sleep(20 * time.Millisecond) {
		raw, err := os.ReadFile(filepath.Join(dir, identityFile))
		if err != nil {
			return storedIdentity{}, err
		}
		var stored storedIdentity
		if err = json.Unmarshal(raw, &stored); err == nil {
			return stored, nil
		}
		if time.Now().After(deadline) {
			return storedIdentity{}, err
		}
	}
}

// replaceIfChanged leaves a reader with either the old or the new content.
func replaceIfChanged(path string, data []byte, mode os.FileMode) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".identity-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Chmod(f.Name(), mode)
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

func LoadPublicKey(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func B64(b []byte) string { return strings.TrimRight(base64.URLEncoding.EncodeToString(b), "=") }
func B64Decode(s string) ([]byte, error) {
	if m := len(s) % 4; m != 0 {
		s += strings.Repeat("=", 4-m)
	}
	return base64.URLEncoding.DecodeString(s)
}
func Fingerprint(publicKeyB64 string) string {
	b, _ := B64Decode(publicKeyB64)
	h := sha256.Sum256(b)
	return "SHA256:" + B64(h[:])
}
func Canonical(method, path, ts, nonce string, body []byte) []byte {
	h := sha256.Sum256(body)
	return []byte(fmt.Sprintf("%s\n%s\n%s\n%s\n%s", strings.ToUpper(method), path, ts, nonce, hex.EncodeToString(h[:])))
}
func (i *Identity) Sign(method, path string, body []byte) map[string]string {
	ts := fmt.Sprintf("%d", time.Now().Unix())
	nonce := B64(randomBytes(18))
	sig := ed25519.Sign(i.PrivateKey, Canonical(method, path, ts, nonce, body))
	return map[string]string{"X-GPTAdmin-Timestamp": ts, "X-GPTAdmin-Nonce": nonce, "X-GPTAdmin-Signature": B64(sig), "X-GPTAdmin-Server": i.Name, "X-GPTAdmin-Server-ID": i.ServerID}
}

// Verify checks the cryptographic signature and timestamp skew of a signed
// request. TODO: integrate NonceCache (internal/security/nonce.go) here to
// reject replayed nonces within the configured TTL window.
func Verify(publicKeyB64, method, path, ts, nonce string, body []byte, sigB64 string, maxSkew time.Duration) error {
	if publicKeyB64 == "" || ts == "" || nonce == "" || sigB64 == "" {
		return fmt.Errorf("missing signed request fields")
	}
	tsInt, err := strconvParseInt(ts)
	if err != nil {
		return fmt.Errorf("bad timestamp: %w", err)
	}
	if maxSkew > 0 && time.Since(time.Unix(tsInt, 0)) > maxSkew || maxSkew > 0 && time.Until(time.Unix(tsInt, 0)) > maxSkew {
		return fmt.Errorf("signature timestamp outside allowed skew")
	}
	pubBytes, err := B64Decode(publicKeyB64)
	if err != nil {
		return err
	}
	sig, err := B64Decode(sigB64)
	if err != nil {
		return err
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), Canonical(method, path, ts, nonce, body), sig) {
		return fmt.Errorf("invalid signature")
	}
	return nil
}

func strconvParseInt(s string) (int64, error) {
	var n int64
	_, err := fmt.Sscan(s, &n)
	return n, err
}

func randomBytes(n int) []byte { b := make([]byte, n); _, _ = rand.Read(b); return b }
func randomHex(n int) string   { return hex.EncodeToString(randomBytes(n)) }
