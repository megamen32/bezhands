package hub

import (
	"crypto/ed25519"
	"encoding/base64"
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

func readHome(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "connection-home.pub"))
	if err != nil {
		return ""
	}
	if _, err := connectionrights.DecodeKey(string(b)); err != nil {
		return ""
	}
	return string(b)
}
func OpenHome(dir string) *Home { return &Home{dir: dir, key: readHome(dir)} }
func (h *Home) Key() string     { h.mu.Lock(); defer h.mu.Unlock(); return h.key }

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
	if next == h.key {
		return nil
	}
	if h.key != "" && readHome(h.dir) != next {
		old, err := connectionrights.DecodeKey(h.key)
		sig, e := base64.RawURLEncoding.DecodeString(proof)
		if err != nil || e != nil || !ed25519.Verify(old, []byte(connectionrights.RotationDomain+next), sig) {
			return fmt.Errorf("home key changed; verify the new public key locally before running: shellmcp-go set-home-key %s", next)
		}
	}
	if err := SetHome(h.dir, next); err != nil {
		return err
	}
	h.key = next
	return nil
}
