package main

import (
	"crypto/ed25519"
	"os"
	"testing"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/hub"
)

func TestSetHomeKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SHELL_IDENTITY_DIR", dir)
	public, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := connectionrights.EncodeKey(public)
	args := os.Args
	defer func() { os.Args = args }()
	os.Args = []string{"shellmcp-go", "set-home-key", key}
	main()
	if hub.OpenHome(dir).Key() != key {
		t.Fatal("recovery did not install the selected key")
	}
}
