package hub

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// restart ends the Hub process and starts the next one on the same folder.
func (f *rootFixture) restart() {
	f.t.Helper()
	dir := f.hub.cfg.ConfigDir
	f.web.Close()
	if err := f.hub.Close(); err != nil {
		f.t.Fatal(err)
	}
	next := newRootFixture(f.t, dir)
	f.hub, f.web = next.hub, next.web
}

func TestRootRequestOutlivesTheHub(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	token := f.connect("claude-client")
	o := readyOwner(f, "window")
	args := map[string]any{"cmd": "echo stored-canary", "run_as_user": "root"}
	first, second := f.mustWait("first", token, "chat", args), f.mustWait("second", token, "chat", args)
	before := o.request(first)

	f.hub.EnableNodeDrain("update")
	if status := f.hub.NodeDrainStatus(); !status.ReadyToStop {
		t.Fatalf("a question to the owner holds back an update: %+v", status)
	}
	files := f.waitingFiles()
	if len(files) != 2 {
		t.Fatalf("%d of 2 commands are stored", len(files))
	}
	for _, path := range files {
		info, _ := os.Stat(path)
		if raw, err := os.ReadFile(path); err != nil || info.Mode().Perm() != 0o600 || strings.Contains(string(raw), "stored-canary") {
			t.Fatalf("a waiting command lies readable on the disk: %v %v", info.Mode(), err)
		}
	}
	if status, _ := o.begin(o.allow(first, "once")); status == http.StatusOK {
		t.Fatal("a stopping Hub took an answer it cannot carry out")
	}

	f.restart()
	o.password()
	if after := o.request(first); after["command"] != before["command"] || after["user"] != "root" || after["agent"] != before["agent"] || after["expires_at"] != before["expires_at"] {
		t.Fatalf("the owner reads another question: %v, was %v", after, before)
	}
	o.mustConfirm(o.allow(first, "once"))
	job := f.poll()
	if job["id"] != first || job["root_allowed"] != true || mapValue(job["arguments"])["cmd"] != args["cmd"] {
		t.Fatalf("the allowed command did not reach the machine: %v", job)
	}
	if job := f.poll(); job != nil {
		t.Fatalf("one answer started two commands: %v", job)
	}

	// A denied and a cancelled command do not come back.
	f.restart()
	o.password()
	if status, _ := o.http(o.browser, http.MethodPost, "/admin/root/deny", "", map[string]any{"request": second}); status != http.StatusOK {
		t.Fatalf("deny: HTTP %d", status)
	}
	token = f.connect("claude-client")
	third := f.mustWait("third", token, "chat", args)
	f.hub.mu.Lock()
	f.hub.cancelTaskLocked(third)
	f.hub.mu.Unlock()
	if files := f.waitingFiles(); len(files) != 0 {
		t.Fatalf("closed questions stayed on the disk: %v", files)
	}
}

func (f *rootFixture) waitingFiles() []string {
	files, err := filepath.Glob(filepath.Join(f.hub.cfg.ConfigDir, rootWaitingFolder, "*"))
	if err != nil {
		f.t.Fatal(err)
	}
	return files
}

// Two processes may share a folder while one replaces the other.
func TestRootAnswerStartsACommandOnce(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	token := f.connect("claude-client")
	o := readyOwner(f, "window")
	id := f.mustWait("root", token, "chat", map[string]any{"cmd": "id", "run_as_user": "root"})
	twin := newRootFixture(t, f.hub.cfg.ConfigDir)
	o.mustConfirm(o.allow(id, "once"))
	twin.hub.mu.Lock()
	err := twin.hub.releaseRootLocked(id, true)
	twin.hub.mu.Unlock()
	if !errors.Is(err, errRootGone) {
		t.Fatalf("the second process starts the command again: %v", err)
	}
}

func TestRootRequestWaitsADayAndNotLonger(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	token := f.connect("claude-client")
	o := readyOwner(f, "window")
	args := map[string]any{"cmd": "id", "run_as_user": "root"}
	age := func(id string, by time.Duration) {
		f.hub.mu.Lock()
		defer f.hub.mu.Unlock()
		f.hub.shellJobs[id].CreatedAt -= by.Seconds()
		if _, err := f.hub.maintainTaskStateLocked(); err != nil {
			t.Fatal(err)
		}
	}

	id := f.mustWait("asked in the evening", token, "chat", args)
	age(id, 10*time.Hour)
	o.mustConfirm(o.allow(id, "once"))
	if job := f.poll(); job["id"] != id {
		t.Fatalf("a command allowed in the morning did not start: %v", job)
	}

	id = f.mustWait("nobody answers", token, "chat", args)
	f.hub.mu.Lock()
	request := f.hub.root.requests[id]
	request.ExpiresAt = f.hub.now().Add(time.Second)
	err := f.hub.storeRootRequest(f.hub.shellJobs[id], request)
	f.hub.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	f.restart()
	deadline := time.Now().Add(5 * time.Second)
	token = f.connect("claude-client")
	for text := ""; !strings.Contains(text, "did not answer"); time.Sleep(20 * time.Millisecond) {
		if text = f.job(token, id); time.Now().After(deadline) {
			t.Fatalf("the agent waits for ever: %s", text)
		}
	}
}

// An unreadable question is dropped, the others stay.
func TestRootRequestThatCannotBeRead(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	token := f.connect("claude-client")
	readyOwner(f, "window")
	id := f.mustWait("root", token, "chat", map[string]any{"cmd": "id", "run_as_user": "root"})
	raw, err := os.ReadFile(f.waitingFiles()[0])
	if err != nil {
		t.Fatal(err)
	}
	// The file of one command under the name of another.
	if err := os.WriteFile(f.hub.rootWaitingPath("another"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	f.restart()
	if files := f.waitingFiles(); len(files) != 1 || files[0] != f.hub.rootWaitingPath(id) {
		t.Fatalf("%v", files)
	}
}

// A key or a disk that is away for a moment does not cost the owner a question.
func TestRootRequestIsKeptWhileItCannotBeOpened(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	token := f.connect("claude-client")
	o := readyOwner(f, "window")
	id := f.mustWait("root", token, "chat", rootCommand("id"))
	file := f.waitingFiles()[0]

	load := func(broken error) {
		f.hub.mu.Lock()
		defer f.hub.mu.Unlock()
		before := f.hub.secretStoreErr
		f.hub.secretStoreErr = broken
		f.hub.loadRootRequestsLocked()
		f.hub.secretStoreErr = before
	}
	load(errors.New("the key is away"))
	if files := f.waitingFiles(); len(files) != 1 || files[0] != file {
		t.Fatalf("the question is lost with the key: %v", files)
	}
	f.restart()
	o.mustConfirm(o.allow(id, "once"))
	if job := f.poll(); firstString(job, "cmd") != "id" {
		t.Fatalf("the kept question started %v", job)
	}

	f.mustWait("a second one", f.connect("claude-again"), "chat", rootCommand("id"))
	old := time.Now().Add(-rootRequestTTL)
	if err := os.Chtimes(f.waitingFiles()[0], old, old); err != nil {
		t.Fatal(err)
	}
	load(errors.New("the key is gone"))
	if files := f.waitingFiles(); len(files) != 0 {
		t.Fatalf("an old file stays for ever: %v", files)
	}
}

// docs/ROOT_FROM_PHONE.md promises this way back to an owner without a passkey.
func TestRootAnswersToANewPhoneAfterTheOldKeyIsRemoved(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	readyOwner(f, "window")
	stranger := f.owner()
	stranger.password()
	if status := stranger.enroll(""); status == http.StatusOK {
		t.Fatal("the password alone replaced the passkey")
	}
	if err := os.Remove(filepath.Join(f.hub.cfg.ConfigDir, webAuthnStateFilename)); err != nil {
		t.Fatal(err)
	}
	f.restart()
	o := f.owner()
	o.password()
	if status := o.enroll(""); status != http.StatusOK {
		t.Fatalf("a new passkey: HTTP %d", status)
	}
	token := f.connect("claude-client")
	id := f.mustWait("the mode stays", token, "chat", map[string]any{"cmd": "id", "run_as_user": "root"})
	o.mustConfirm(o.allow(id, "once"))
	if job := f.poll(); job["id"] != id {
		t.Fatalf("%v", job)
	}
}
