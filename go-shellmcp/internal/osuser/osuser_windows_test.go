package osuser

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// signedIn is the real user of the machine. The run is a system task, as the
// client is: see tests/e2e/windows_signed_in.ps1.
func signedIn(t *testing.T) Account {
	t.Helper()
	if os.Getenv("BEZHANDS_TEST_SIGNED_IN") == "" {
		t.Skip("needs a system task and a signed-in user")
	}
	account, err := Lookup(SignedIn)
	if err != nil {
		t.Fatal(err)
	}
	return account
}

func systemFile(t *testing.T) string {
	path := filepath.Join(os.Getenv("SystemRoot"), "System32", "bezhands-root-test")
	t.Cleanup(func() { _ = os.Remove(path) })
	return path
}

func TestAStepHasNoAdministrator(t *testing.T) {
	account, path := signedIn(t), systemFile(t)
	mine := filepath.Join(account.Home, "bezhands-step-test")
	defer os.Remove(mine)
	var system, own error
	if err := Do(account, func() {
		system = os.WriteFile(path, []byte("x"), 0o600)
		own = os.WriteFile(mine, []byte("x"), 0o600)
	}); err != nil {
		t.Fatal(err)
	}
	if system == nil || own != nil {
		t.Fatalf("in the system folder: %v, at home: %v", system, own)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatalf("the process lost its own rights: %v", err)
	}
}

func TestACommandHasNoAdministrator(t *testing.T) {
	account, path := signedIn(t), systemFile(t)
	t.Setenv("BEZHANDS_TEST_KEY", "key-of-the-client")
	cmd := exec.Command("cmd", "/C", "set & whoami & whoami /groups & echo x > "+path)
	if err := Prepare(cmd, account); err != nil {
		t.Fatal(err)
	}
	out, _ := cmd.CombinedOutput()
	text := string(out)
	// S-1-16-8192 is the medium level of an ordinary program.
	if !strings.Contains(text, "S-1-16-8192") || strings.Contains(text, "key-of-the-client") || !strings.Contains(strings.ToLower(text), "userprofile="+strings.ToLower(account.Home)) || !strings.Contains(strings.ToLower(text), strings.ToLower(account.Name)) {
		t.Fatalf("not an ordinary command:\n%s", text)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the command wrote to the system folder")
	}
}

func TestAClosedFolderIsClosedForTheUser(t *testing.T) {
	account := signedIn(t)
	dir, err := os.MkdirTemp(account.Home, "bezhands-closed")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	key := filepath.Join(dir, "sub", "key")
	_ = os.Mkdir(filepath.Dir(key), 0o700)
	if err := os.WriteFile(key, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	system, err := os.ReadFile(filepath.Join(os.Getenv("SystemRoot"), "System32", "whoami.exe"))
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	program := filepath.Join(bin, "adapter.exe")
	_ = os.Mkdir(bin, 0o700)
	if err := os.WriteFile(program, system, 0o700); err != nil {
		t.Fatal(err)
	}
	read := func() (err error) {
		if failed := Do(account, func() { _, err = os.ReadFile(key) }); failed != nil {
			t.Fatal(failed)
		}
		return err
	}
	if err := read(); err != nil {
		t.Fatalf("before: %v", err)
	}
	// A key with an owner and rights of its own does not follow its folder.
	own := filepath.Join(dir, "sub", "own")
	who := userSID(t, account)
	if failed := Do(account, func() {
		if err = os.WriteFile(own, []byte("key"), 0o600); err == nil {
			err = setRights(own, "O:"+who+"D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;"+who+")", windows.PROTECTED_DACL_SECURITY_INFORMATION)
		}
	}); failed != nil || err != nil {
		t.Fatal(failed, err)
	}
	if err := CanCloseFolder(dir, bin); err != nil {
		t.Fatal(err)
	}
	if err := CloseFolder(dir, bin); err != nil {
		t.Fatal(err)
	}
	if err := Do(account, func() {
		if _, err := os.ReadFile(own); err == nil {
			t.Error("the user still reads a key with rights of its own")
		}
		if err := setRights(own, "O:"+who+"D:(A;;FA;;;"+who+")", 0); err == nil {
			t.Error("the user gives the rights back")
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := read(); err == nil {
		t.Fatal("the user still reads the key")
	}
	if _, err := os.ReadFile(key); err != nil {
		t.Fatalf("the client lost its key: %v", err)
	}
	if err := Do(account, func() {
		if _, err := os.ReadFile(program); err != nil {
			t.Errorf("the user lost read access to a program in bin: %v", err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(program)
	if err := Prepare(cmd, account); err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the user cannot start a program of the client: %v %s", err, out)
	}
	var changed error
	if err := Do(account, func() { changed = os.WriteFile(program, system, 0o700) }); err != nil {
		t.Fatal(err)
	}
	if changed == nil {
		t.Fatal("the user replaces a program of the client")
	}
}

func TestNobodySignedInIsSaidPlainly(t *testing.T) {
	old := sessions
	defer func() { sessions = old }()
	sessions = func() ([]uint32, error) { return nil, nil }
	if _, err := Lookup(SignedIn); err != errNobody {
		t.Fatal(err)
	}
}

// A folder that refuses the client is never called closed.
func TestAFolderThatCannotBeClosedIsAnError(t *testing.T) {
	account := signedIn(t)
	var dir, bin string
	var err error
	who := userSID(t, account)
	if failed := Do(account, func() {
		if dir, err = os.MkdirTemp(account.Home, "bezhands-refused"); err != nil {
			return
		}
		bin = filepath.Join(dir, "bin")
		if err = os.Mkdir(bin, 0o700); err != nil {
			return
		}
		err = setRights(dir, "O:"+who+"D:P(D;;WDWO;;;SY)(D;;WDWO;;;BA)(A;OICI;FA;;;"+who+")", windows.PROTECTED_DACL_SECURITY_INFORMATION)
	}); failed != nil || err != nil {
		t.Fatal(failed, err)
	}
	defer func() { _ = Do(account, func() { _ = os.RemoveAll(dir) }) }()
	if err := CanCloseFolder(dir, bin); err == nil {
		t.Error("the client promises to close a folder that refuses it")
	}
	if err := CloseFolder(dir, bin); err == nil {
		t.Error("a folder that refused the client is called closed")
	}
	if err := CloseFolder(dir, filepath.Join(dir, "missing")); err == nil {
		t.Error("a folder without its programs is called closed")
	}
}

func userSID(t *testing.T, account Account) string {
	t.Helper()
	token, err := ordinaryToken(account.Session)
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	who, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	return who.User.Sid.String()
}
