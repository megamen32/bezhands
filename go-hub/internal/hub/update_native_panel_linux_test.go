package hub_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/megamen32/gptadmin/go-hub/internal/hub"
)

func TestManagedNativeNodeRefusesLegacyPanelUpdate(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GPTADMIN_HOME", root)
	t.Setenv("PATH", root)
	const systemctl = `#!/bin/sh
printf '%s\n' "$*" >> "$GPTADMIN_HOME/systemctl.calls"
exit 5
`
	if err := os.WriteFile(filepath.Join(root, "systemctl"), []byte(systemctl), 0700); err != nil {
		t.Fatal(err)
	}
	srv := hub.New(hub.Config{
		ConfigDir: root, ArtifactDir: root, CtlToken: "fixture-control",
		NativeUpdateOperatorManaged: true,
	})
	t.Cleanup(func() { _ = srv.Close() })

	req := httptest.NewRequest(http.MethodPost, "/admin/api/update", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer fixture-control")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	var reply struct {
		Code string
	}
	err := json.Unmarshal(rec.Body.Bytes(), &reply)
	if rec.Code != http.StatusConflict || err != nil || reply.Code != "native_update_operator_required" {
		t.Errorf("POST /admin/api/update: want HTTP 409 native_update_operator_required, got %d %s", rec.Code, rec.Body.String())
	}
	for _, name := range []string{"systemctl.calls", "update.lock", "update_state.json"} {
		if _, err := os.Stat(filepath.Join(root, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("refusal must precede legacy updater effects: %s: stat error = %v", name, err)
		}
	}
}
