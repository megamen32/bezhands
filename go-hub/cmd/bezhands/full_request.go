package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	fullRequestPath = "/admin/api/nodes/full-admission"
	// Same ceiling as the admission endpoint. The receipt contains a few scalar fields.
	fullRequestWireBytes = 4096
)

var fullRequestName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

type stagedFullIdentity struct {
	Schema  string    `json:"schema"`
	NodeID  string    `json:"node_id"`
	NodeKey string    `json:"node_key"`
	Created time.Time `json:"created"`
	Origin  string    `json:"enrollment_origin"`
	Name    string    `json:"enrollment_name"`
}

type fullRequestBody struct {
	NodeID      string `json:"node_id"`
	NodeKey     string `json:"node_key"`
	Name        string `json:"name"`
	Fingerprint string `json:"ordered_node_id"`
	Role        string `json:"ordered_role"`
}

type fullRequestReceipt struct {
	RequestID   string `json:"request_id"`
	Fingerprint string `json:"fingerprint"`
	Status      string `json:"status"`
	Domain      string `json:"ordered_domain_pubkey"`
}

func fullRequestOrigin(value string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || (u.EscapedPath() != "" && u.EscapedPath() != "/") ||
		strings.Contains(value, "#") {
		return "", errors.New("Full --join needs an HTTPS origin (--hub-url), without credentials, path, query or fragment")
	}
	return "https://" + strings.ToLower(u.Host), nil
}

func newFullIdentity(origin, name string, now time.Time, id, key string) stagedFullIdentity {
	return stagedFullIdentity{
		Schema: "gptadmin.node-identity/v1", Created: now.UTC(), NodeID: id, NodeKey: key, Origin: origin, Name: name,
	}
}

func fullHex(s string, size int) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == size && s == strings.ToLower(s)
}

func readFullIdentity(data []byte, origin, name string) (stagedFullIdentity, error) {
	var id stagedFullIdentity
	if json.Unmarshal(data, &id) != nil || id.Schema != "gptadmin.node-identity/v1" ||
		!fullHex(id.NodeID, 16) || !fullHex(id.NodeKey, 32) || id.Created.IsZero() {
		return id, errors.New("staged Full request identity is invalid; refusing to replace it")
	}
	if id.Origin != origin || id.Name != name {
		return id, errors.New("this staged Full request belongs to a different Server or name; retry with the original arguments")
	}
	return id, nil
}

func fullRequestFor(id stagedFullIdentity, seed []byte) (fullRequestBody, error) {
	if len(seed) != ed25519.SeedSize {
		return fullRequestBody{}, errors.New("staged mesh node key must be a 32-byte Ed25519 seed")
	}
	key := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	return fullRequestBody{
		NodeID: id.NodeID, NodeKey: id.NodeKey, Name: "shell:" + id.Name,
		Fingerprint: hex.EncodeToString(key), Role: "candidate",
	}, nil
}

func parseFullReceipt(data []byte, sent fullRequestBody) (fullRequestReceipt, error) {
	var r fullRequestReceipt
	if len(data) > fullRequestWireBytes || json.Unmarshal(data, &r) != nil ||
		r.RequestID != sent.NodeID || r.Fingerprint != sent.Fingerprint || !fullHex(r.Domain, ed25519.PublicKeySize) ||
		(r.Status != "pending" && r.Status != "approved") {
		return r, errors.New("Full admission receipt is invalid or belongs to a different request")
	}
	return r, nil
}

// privateDir protects the staging directory without changing a live Server's
// config or reusing its identity.
func privateDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 {
		return errors.New("Full admission staging directory must be a private (0700) directory")
	}
	return nil
}

// readOrCreateFullFile publishes a complete file without replacing it. A
// competing retry reads the winner before doing any network write.
func readOrCreateFullFile(path string, initial func() []byte) ([]byte, error) {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		tmp, err := os.CreateTemp(filepath.Dir(path), ".full-request-*")
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp.Name())
		_, err = tmp.Write(initial())
		if err == nil {
			err = tmp.Sync()
		}
		closeErr := tmp.Close()
		if err = errors.Join(err, closeErr); err != nil {
			return nil, err
		}
		if err := os.Link(tmp.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	return readFullFile(path)
}

func syncFullDirectories(dirs ...string) error {
	for _, path := range dirs {
		dir, err := os.Open(path)
		if err != nil {
			return err
		}
		if err := errors.Join(dir.Sync(), dir.Close()); err != nil {
			return err
		}
	}
	return nil
}

func readFullFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() > fullRequestWireBytes {
		return nil, errors.New("Full admission state must be a bounded private regular file")
	}
	return os.ReadFile(path)
}

func postFullRequest(origin string, body fullRequestBody, client *http.Client) (fullRequestReceipt, error) {
	var empty fullRequestReceipt
	payload, err := json.Marshal(body)
	if err != nil {
		return empty, err
	}
	req, err := http.NewRequest(http.MethodPost, origin+fullRequestPath, bytes.NewReader(payload))
	if err != nil {
		return empty, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return empty, errors.New("Full admission did not confirm the request; check HTTPS and retry with the same arguments")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return empty, fmt.Errorf("Full admission did not confirm the request: HTTP %d; retry with the same arguments", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, fullRequestWireBytes+1))
	if err != nil {
		return empty, errors.New("Full admission receipt could not be read; retry with the same arguments")
	}
	return parseFullReceipt(data, body)
}

func sendFullRequest(l layout, origin, name string, stdout io.Writer) error {
	stage := filepath.Join(l.configDir, "full-admission")
	if err := privateDir(stage); err != nil {
		return err
	}
	raw, err := readOrCreateFullFile(filepath.Join(stage, "identity.json"), func() []byte {
		b, _ := json.Marshal(newFullIdentity(origin, name, time.Now(), randomHex(16), randomHex(32)))
		return b
	})
	if err != nil {
		return err
	}
	id, err := readFullIdentity(raw, origin, name)
	if err != nil {
		return err
	}
	ordered := filepath.Join(stage, "ordered-mesh")
	if err := privateDir(ordered); err != nil {
		return err
	}
	// MeshD and mesh-roster both consume the raw seed. Creating it with the
	// standard library also works in bundles without the mesh-roster binary.
	seed, err := readOrCreateFullFile(filepath.Join(ordered, "node.key"), func() []byte {
		data, _ := hex.DecodeString(randomHex(ed25519.SeedSize))
		return data
	})
	if err != nil {
		return err
	}
	body, err := fullRequestFor(id, seed)
	if err != nil {
		return err
	}
	// Make the operation key and its identity durable before sending a write.
	if err := syncFullDirectories(ordered, stage, l.configDir, filepath.Dir(l.configDir)); err != nil {
		return err
	}
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	receipt, err := postFullRequest(origin, body, client)
	if err != nil {
		return err
	}
	pin, err := readOrCreateFullFile(filepath.Join(ordered, "domain.key.pub"), func() []byte {
		return []byte(receipt.Domain + "\n")
	})
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(pin)) != receipt.Domain {
		return errors.New("Full admission receipt differs from the staged network pin")
	}
	if err := syncFullDirectories(ordered); err != nil {
		return err
	}
	next := "Передайте владельцу сети request_id и fingerprint; после подтверждения повторите команду для проверки статуса."
	if receipt.Status == "approved" {
		next = "Владелец одобрил заявку. Server не установлен и не подключён этой командой."
	}
	return json.NewEncoder(stdout).Encode(map[string]string{
		"status": receipt.Status, "request_id": receipt.RequestID, "fingerprint": receipt.Fingerprint, "next_step": next,
	})
}
