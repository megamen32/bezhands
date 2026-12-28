package hub

import (
	"encoding/json"
	"fmt"
	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
	"os"
	"path/filepath"
	"sync"
)

type Home struct {
	mu       sync.Mutex
	dir, key string
}

func (h *Home) reload() (string, error) {
	path := filepath.Join(h.dir, "connection-home.pub")
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) && h.key == "" {
		if _, statErr := os.Lstat(path); os.IsNotExist(statErr) {
			return "", nil
		}
	}
	if err != nil {
		return "", err
	}
	if _, err := connectionrights.DecodeKey(string(b)); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	h.key = string(b)
	return h.key, nil
}
func OpenHome(dir string) *Home          { h := &Home{dir: dir}; _, _ = h.reload(); return h }
func (h *Home) pollKey() (string, error) { h.mu.Lock(); defer h.mu.Unlock(); return h.reload() }
func (h *Home) Key() string              { h.mu.Lock(); defer h.mu.Unlock(); return h.key }

func SetHome(dir, key string) error {
	if _, err := connectionrights.DecodeKey(key); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".home-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(key)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, "connection-home.pub"))
}
func (h *Home) accept(next, proof string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, err := connectionrights.DecodeKey(next); err != nil {
		return err
	}
	if _, err := h.reload(); err != nil {
		return err
	}
	if next == h.key {
		return nil
	}
	if h.key != "" {
		var chain []connectionrights.Transition
		if json.Unmarshal([]byte(proof), &chain) != nil || !connectionrights.HasPath(h.key, next, chain) {
			return fmt.Errorf("home key changed; verify the new public key locally before running: shellmcp-go set-home-key %s", next)
		}
	}
	if err := SetHome(h.dir, next); err != nil {
		return err
	}
	h.key = next
	return nil
}
