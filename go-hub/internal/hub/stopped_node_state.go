package hub

import (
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
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gofrs/flock"
)

// Reading and writing the files of a stopped node: the sequence tools work
// beside the service, so they never start a hub.

const stateFileBudget = 64 << 20

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func readStateJSON(path string, dst any, optional bool, limit int) error {
	info, err := os.Lstat(path)
	if optional && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > int64(limit) {
		return fmt.Errorf("invalid bounded state file %s", filepath.Base(path))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("decode %s: %w", filepath.Base(path), err)
	}
	return nil
}

func sequenceRuntimeLock(cfg Config) (*flock.Flock, error) {
	path := filepath.Join(cfg.ConfigDir, "auth-continuity", "runtime.lock")
	if err := regularAuthPath(path, false); err != nil {
		return nil, err
	}
	lock := flock.New(path)
	held, err := lock.TryLock()
	if err != nil {
		return nil, err
	}
	if !held {
		_ = lock.Close()
		return nil, errors.New("authority runtime is active; stop and fence it before handoff")
	}
	return lock, nil
}

func pinnedLocalExecutor(cfg Config, target, expectedLocalID string, physicalPaths ...string) (map[string]string, string, error) {
	var state persistentRegistryState
	if err := readStateJSON(cfg.RegistryStateFile, &state, false, 16<<20); err != nil {
		return nil, "", err
	}
	agent, ok := state.Agents[target]
	if !ok || truthy(agent.Meta["self_enrolled"]) {
		return nil, "", errors.New("target is not a pinned physical local executor")
	}
	identity := map[string]string{}
	for _, name := range []string{"server_id", "public_key", "fingerprint"} {
		value, ok := agent.Meta[name].(string)
		if !ok || value == "" {
			return nil, "", errors.New("target executor identity is incomplete")
		}
		identity[name] = value
	}
	if expectedLocalID == "" || identity["server_id"] != expectedLocalID {
		return nil, "", errors.New("target physical local identity changed")
	}
	physical := ""
	if len(physicalPaths) > 0 {
		physical = physicalPaths[0]
	}
	if physical != "" {
		// Local registration flags can be replaced by an ordinary heartbeat.
		// Bind to the configured on-disk executor identity and its actual key,
		// not to an incidental runtime metadata flag in the shared registry.
		if !filepath.IsAbs(physical) || filepath.Base(physical) != "shellmcp_identity.json" {
			return nil, "", errors.New("physical identity path is not canonical")
		}
		var disk struct {
			Name        string `json:"name"`
			ServerID    string `json:"server_id"`
			PublicKey   string `json:"public_key"`
			Fingerprint string `json:"fingerprint"`
		}
		if err := readStateJSON(physical, &disk, false, 16<<10); err != nil {
			return nil, "", err
		}
		if disk.Name != strings.TrimPrefix(target, "shell:") || disk.ServerID != expectedLocalID || disk.PublicKey != identity["public_key"] || disk.Fingerprint != identity["fingerprint"] {
			return nil, "", errors.New("configured physical identity differs from registry and reviewed target")
		}
		keyPath := filepath.Join(filepath.Dir(physical), "shellmcp_ed25519")
		if err := regularAuthPath(keyPath, false); err != nil {
			return nil, "", err
		}
		raw, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, "", err
		}
		defer zeroBytes(raw)
		block, _ := pem.Decode(raw)
		if block == nil {
			return nil, "", errors.New("physical executor private key is invalid")
		}
		defer zeroBytes(block.Bytes)
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, "", errors.New("physical executor key is not PKCS8")
		}
		private, ok := parsed.(ed25519.PrivateKey)
		if !ok {
			return nil, "", errors.New("physical executor key is not ed25519")
		}
		defer zeroBytes(private)
		public := private.Public().(ed25519.PublicKey)
		fingerprint := sha256.Sum256(public)
		if base64.RawURLEncoding.EncodeToString(public) != disk.PublicKey || "SHA256:"+base64.RawURLEncoding.EncodeToString(fingerprint[:]) != disk.Fingerprint {
			return nil, "", errors.New("physical executor key does not match its persisted public identity")
		}
	} else {
		// The direct library fixture path can use an explicitly registered
		// in-process identity. The runtime CLI always supplies a disk proof.
		if !truthy(agent.Meta["local_executor"]) {
			return nil, "", errors.New("physical identity proof is required")
		}
		for id, entry := range state.Agents {
			if id != target && truthy(entry.Meta["local_executor"]) && !truthy(entry.Meta["self_enrolled"]) {
				return nil, "", errors.New("handoff requires one unambiguous physical local executor")
			}
		}
	}
	// New/InitializeAuthContinuity needs an in-process registration only in the
	// private stage. This random token is never exported or installed.
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, "", err
	}
	token := hex.EncodeToString(key)
	zeroBytes(key)
	return identity, token, nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".gptadmin-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
