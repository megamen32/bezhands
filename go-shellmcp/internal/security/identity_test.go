package security

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestReloadPreservesPublishedDeviceIdentity(t *testing.T) {
	root := t.TempDir()
	device, err := LoadIdentity(root, "node", nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "shellmcp_identity.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]any
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	stored["created_at"] = 42
	raw, err = json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}

	reloaded, err := LoadIdentity(root, "node", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var after struct {
		CreatedAt int64 `json:"created_at"`
	}
	if err := json.Unmarshal(raw, &after); err != nil {
		t.Fatal(err)
	}
	if reloaded.PublicKey != device.PublicKey || reloaded.ServerID != device.ServerID || after.CreatedAt != 42 {
		t.Fatal("reloading changed the device identity or its creation time")
	}
}

// Every command starts a worker that loads the identity. They used to rewrite
// the file in place, so one of them could read it empty and store a new ID; the
// node then refused its own executor at the next start.
func TestConcurrentLoadsKeepTheServerID(t *testing.T) {
	root := t.TempDir()
	device, err := LoadIdentity(root, "node", nil)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 200 {
				loaded, err := LoadIdentity(root, "node", nil)
				if err != nil || loaded.ServerID != device.ServerID || loaded.PublicKey != device.PublicKey {
					t.Errorf("identity changed: %+v %v", loaded, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestWorkerOnlyReadsTheIdentity(t *testing.T) {
	root := t.TempDir()
	if _, err := ReadIdentity(root); err == nil {
		t.Fatal("a worker got an identity that does not exist")
	}
	if files, _ := os.ReadDir(root); len(files) != 0 {
		t.Fatalf("a worker created %v", files)
	}
	device, err := LoadIdentity(root, "node", nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, identityFile)
	full, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// A worker of 1278 is writing the file right now.
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(100*time.Millisecond, func() { _ = os.WriteFile(path, full, 0600) })
	read, err := ReadIdentity(root)
	if err != nil || read.ServerID != device.ServerID || !read.PrivateKey.Equal(device.PrivateKey) {
		t.Fatalf("read %+v %v", read, err)
	}
	// Damaged for good: an error, and the file stays for the node to repair.
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadIdentity(root); err == nil {
		t.Fatal("a damaged identity was accepted")
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatalf("a worker wrote the identity: %v %v", info, err)
	}
	loaded, err := LoadIdentity(root, "renamed", func(fingerprint string) (string, string) {
		if fingerprint == device.Fingerprint {
			return device.Name, device.ServerID
		}
		return "", ""
	})
	if err != nil || loaded.ServerID != device.ServerID || loaded.Name != device.Name {
		t.Fatalf("the known ID was not restored: %+v %v", loaded, err)
	}
	if read, err = ReadIdentity(root); err != nil || read.ServerID != device.ServerID {
		t.Fatalf("the known ID was not saved: %+v %v", read, err)
	}
}

func TestUnreadableKeyIsNotReplaced(t *testing.T) {
	root := t.TempDir()
	if _, err := LoadIdentity(root, "node", nil); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(root, identityKeyFile)
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	// Reading a directory fails like any other read error, also for root.
	if err := os.Mkdir(key, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadIdentity(root, "node", nil); err == nil {
		t.Fatal("an unreadable key was replaced")
	}
}
