package floating

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Target names a server that belongs to no machine: mcp:net:<name>.
const Target = "mcp:net:"

// Record is everything the network keeps about one server. Only a person's
// change or a move writes it; what happens to the server stays in memory.
type Record struct {
	Name   string   `json:"name"`
	Title  string   `json:"title,omitempty"`
	URL    string   `json:"url"`
	Owner  string   `json:"owner_profile_id,omitempty"`
	Tools  []string `json:"allowed_tools,omitempty"` // empty: every tool
	Header *Sealed  `json:"headers,omitempty"`
	Former []Former `json:"former,omitempty"`
}

// Former is an address that led here before a move and still does for a while.
type Former struct {
	Target string    `json:"target"`
	Until  time.Time `json:"until"`
}

// Sealed holds the request headers. Print names the key without revealing it,
// so a Hub knows which of its two secrets to try.
type Sealed struct {
	Print string `json:"key"`
	Data  []byte `json:"data"`
}

var (
	nameRule   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	ErrNoKey   = errors.New("this Hub does not hold the key that the headers of this server were sealed with; give every voting Hub the same OAUTH_CLIENT_SECRET, or set the old one as OAUTH_CLIENT_SECRET_PREVIOUS")
	ErrLocal   = errors.New("the address points at the calling machine itself, so it would mean another server on every Hub; use the machine's network name, or keep this server on its machine")
	errRecord  = errors.New("invalid floating MCP record")
	errAddress = errors.New("url must be http or https, without a user name or a fragment")
)

func (r Record) Target() string { return Target + r.Name }

// Revision changes with anything a call depends on.
func (r Record) Revision() string {
	raw, _ := json.Marshal(r)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

func (r Record) Allows(tool string) bool { return len(r.Tools) == 0 || slices.Contains(r.Tools, tool) }

// Leads tells whether an address of the past still leads to this server.
func (r Record) Leads(target string, now time.Time) bool {
	return slices.ContainsFunc(r.Former, func(f Former) bool { return f.Target == target && now.Before(f.Until) })
}

func (r Record) Valid() error {
	if !nameRule.MatchString(r.Name) {
		return errors.New("name must be 1 to 63 small latin letters, digits or hyphens")
	}
	if len(r.Title) > 200 || len(r.Tools) > 512 || len(r.Former) > 16 {
		return errRecord
	}
	return ValidAddress(r.URL)
}

// ValidAddress refuses what means a different server on every Hub.
func ValidAddress(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(raw) > 2048 {
		return errAddress
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ErrLocal
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		return ErrLocal
	}
	return nil
}

func cipherFor(secret string) (cipher.AEAD, string, error) {
	if secret == "" {
		return nil, "", ErrNoKey
	}
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, "bezhands floating mcp headers v1", 32)
	if err != nil {
		return nil, "", err
	}
	name, err := hkdf.Key(sha256.New, []byte(secret), nil, "bezhands floating mcp key name v1", 8)
	if err != nil {
		return nil, "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, "", err
	}
	aead, err := cipher.NewGCM(block)
	return aead, hex.EncodeToString(name), err
}

// KeyPrint names the key that a secret gives, empty without a secret.
func KeyPrint(secret string) string {
	_, print, err := cipherFor(secret)
	if err != nil {
		return ""
	}
	return print
}

// The seal covers the name and the address, so a changed record can never send
// the old headers to a new address.
func (r Record) bound() []byte { return []byte(r.Name + "\x00" + r.URL) }

func (r Record) Seal(headers map[string]string, secret string) (Record, error) {
	if len(headers) == 0 {
		r.Header = nil
		return r, nil
	}
	aead, print, err := cipherFor(secret)
	if err != nil {
		return r, err
	}
	plain, err := json.Marshal(headers)
	if err != nil {
		return r, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return r, err
	}
	r.Header = &Sealed{Print: print, Data: aead.Seal(nonce, nonce, plain, r.bound())}
	return r, nil
}

// Headers opens the seal with whichever of the secrets made it.
func (r Record) Headers(secrets ...string) (map[string]string, error) {
	if r.Header == nil {
		return nil, nil
	}
	for _, secret := range secrets {
		aead, print, err := cipherFor(secret)
		if err != nil || print != r.Header.Print || len(r.Header.Data) < aead.NonceSize() {
			continue
		}
		nonce, data := r.Header.Data[:aead.NonceSize()], r.Header.Data[aead.NonceSize():]
		plain, err := aead.Open(nil, nonce, data, r.bound())
		if err != nil {
			return nil, errRecord
		}
		var headers map[string]string
		if json.Unmarshal(plain, &headers) != nil {
			return nil, errRecord
		}
		return headers, nil
	}
	return nil, ErrNoKey
}

// Reseal moves the headers to the current secret. moved is false while there
// is nothing to do or some voter does not hold the current secret yet.
func (r Record) Reseal(current, previous string, voterPrints []string) (next Record, moved bool, err error) {
	print := KeyPrint(current)
	if r.Header == nil || print == "" || r.Header.Print == print {
		return r, false, nil
	}
	for _, held := range voterPrints {
		if held != print {
			return r, false, nil
		}
	}
	headers, err := r.Headers(previous)
	if err != nil {
		return r, false, err
	}
	next, err = r.Seal(headers, current)
	return next, err == nil, err
}
