package hub

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
)

// These tests use the public HTTP surface only: an agent with its access token,
// the executor of a machine, and the owner with a browser and a passkey.

type rootFixture struct {
	t        *testing.T
	hub      *Server
	web      *httptest.Server
	clock    atomic.Int64 // seconds ahead
	door     string       // what the client announces
	user     string
	system   string
	runsAs   string
	children string // child servers with root, as the client names them
}

func newRootFixture(t *testing.T, dir string) *rootFixture {
	t.Helper()
	f := &rootFixture{t: t, door: "1", user: "agent", system: "linux", runsAs: "root"}
	listener := httptest.NewUnstartedServer(nil)
	origin := "http://localhost:" + listener.Listener.Addr().String()[strings.LastIndex(listener.Listener.Addr().String(), ":")+1:]
	f.hub = New(Config{ConfigDir: dir, CtlToken: "ctl", ShellToken: "shell", AdminPassword: "password", OAuthClientSecret: "secret", PublicOrigin: origin, MCPResource: origin,
		DefaultTimeout: 2 * time.Second, PollMaxTimeout: time.Second, ActionSyncWait: 50 * time.Millisecond, Now: func() time.Time { return time.Now().Add(time.Duration(f.clock.Load()) * time.Second) }})
	t.Cleanup(func() { _ = f.hub.Close() })
	f.web = listener
	f.web.Config.Handler = f.hub.Handler()
	f.web.Start()
	t.Cleanup(f.web.Close)
	f.web.URL = origin
	if err := f.hub.RegisterLocalExecutor("box", map[string]string{"server_id": "box", "public_key": "box-key", "fingerprint": "box-print"}, strings.Repeat("x", 32)); err != nil {
		t.Fatal(err)
	}
	f.poll()
	return f
}

// connect makes an owner connection, as after an OAuth sign-in.
func (f *rootFixture) connect(id string) string {
	f.t.Helper()
	f.hub.mu.Lock()
	f.hub.oauthClients[id] = oauthClientMetadata{CreatedAt: f.hub.now().Unix() - 1, Role: "owner", RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"}}
	err := f.hub.saveOAuthClientsStateLocked()
	f.hub.mu.Unlock()
	if err != nil {
		f.t.Fatal(err)
	}
	token, err := f.hub.signJWT(map[string]any{"sub": id, "client_id": id, "scope": "gptadmin.read gptadmin.exec", "iss": f.web.URL, "aud": f.web.URL, "resource": f.web.URL,
		"iat": time.Now().Unix(), "exp": time.Now().Add(72 * time.Hour).Unix(), "kid": defaultJWTKeyID})
	if err != nil {
		f.t.Fatal(err)
	}
	return token
}

func (f *rootFixture) http(client *http.Client, method, path, bearer string, body any) (int, map[string]any) {
	f.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, f.web.URL+path, reader)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", f.web.URL)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := map[string]any{}
	if json.Unmarshal(raw, &out) != nil {
		out["text"] = string(raw)
	}
	return res.StatusCode, out
}

// poll is the executor. It returns the next command, or nil when there is none.
func (f *rootFixture) poll() map[string]any {
	f.t.Helper()
	query := url.Values{"timeout": {"0"}, "server_id": {"box"}, "public_key": {"box-key"}, "fingerprint": {"box-print"}, "build_version": {"1279"},
		"default_user": {f.user}, "os": {f.system}, "root_door": {f.door}, "runs_as": {f.runsAs}, "root_children": {f.children}, "durable_accept": {"1"}, "protected_output": {"1"}, "local_filter": {"1"}}
	status, job := f.http(http.DefaultClient, http.MethodGet, "/queue/box?"+query.Encode(), strings.Repeat("x", 32), nil)
	if status != http.StatusOK {
		f.t.Fatalf("poll: HTTP %d %v", status, job)
	}
	if firstString(job, "id") == "" {
		return nil
	}
	if status, answer := f.http(http.DefaultClient, http.MethodPost, "/queue/box/accept", strings.Repeat("x", 32), map[string]any{"id": job["id"]}); status != http.StatusOK {
		f.t.Fatalf("accept: HTTP %d %v", status, answer)
	}
	return job
}

// command is one call of an agent. It returns the task id the agent is told.
func (f *rootFixture) command(token, chat string, args map[string]any) (string, string) {
	f.t.Helper()
	return f.exec(token, chat, map[string]any{"call": map[string]any{"target": "shell:box", "tool": "shell_exec", "args": args}})
}

func (f *rootFixture) exec(token, chat string, arguments map[string]any) (string, string) {
	f.t.Helper()
	params := map[string]any{"name": "exec", "arguments": arguments}
	if chat != "" {
		params["_meta"] = map[string]any{"com.anthropic/session": chat}
	}
	status, answer := f.http(http.DefaultClient, http.MethodPost, "/mcp", token, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": params})
	raw, _ := json.Marshal(answer)
	if status != http.StatusOK {
		f.t.Fatalf("HTTP %d %s", status, raw)
	}
	return string(raw), firstMatch(string(raw), `job_id\\*":\\*"`)
}

func (f *rootFixture) job(token, id string) string {
	f.t.Helper()
	_, answer := f.http(http.DefaultClient, http.MethodPost, "/mcp", token, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "job", "arguments": map[string]any{"id": id}}})
	raw, _ := json.Marshal(answer)
	return string(raw)
}

func firstMatch(text, before string) string {
	before = strings.NewReplacer(`\\*`, `\`).Replace(before)
	for _, marker := range []string{before, strings.ReplaceAll(before, `\`, ``)} {
		if _, rest, ok := strings.Cut(text, marker); ok {
			return rest[:strings.IndexAny(rest, `\"`)]
		}
	}
	return ""
}

// mustRun and mustWait look at the executor, not at what the agent is told.
func (f *rootFixture) mustRun(why, token, chat string, args map[string]any) {
	f.t.Helper()
	raw, _ := json.Marshal(args)
	text, _ := f.exec(token, chat, map[string]any{"code": `return await mcp.tasks.start("shell:box", "shell_exec", ` + string(raw) + `)`})
	if job := f.poll(); job == nil || firstString(job, "cmd") != firstString(args, "cmd") {
		f.t.Fatalf("%s: the command did not reach the machine: %v, the agent read %s", why, job, text)
	}
}

func (f *rootFixture) mustWait(why, token, chat string, args map[string]any) string {
	f.t.Helper()
	text, id := f.command(token, chat, args)
	if job := f.poll(); job != nil {
		f.t.Fatalf("%s: the machine got %v", why, job)
	}
	if !strings.Contains(text, "Root waits for the owner") || id == "" {
		f.t.Fatalf("%s: the agent does not learn that root waits: %s", why, text)
	}
	return id
}

type rootOwner struct {
	*rootFixture
	browser *http.Client
	key     *ecdsa.PrivateKey
	id      []byte
	count   uint32
}

func (f *rootFixture) owner() *rootOwner {
	f.t.Helper()
	jar, _ := cookiejar.New(nil)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		f.t.Fatal(err)
	}
	o := &rootOwner{rootFixture: f, browser: &http.Client{Jar: jar}, key: key, id: []byte(rand.Text())}
	return o
}

func (o *rootOwner) password() {
	o.t.Helper()
	res, err := o.browser.PostForm(o.web.URL+"/admin/login", url.Values{"password": {"password"}, "next": {"/admin/root/"}})
	if err != nil || res.StatusCode != http.StatusOK || !strings.HasSuffix(res.Request.URL.Path, "/admin/root/") {
		o.t.Fatalf("sign-in with the password: %v %v", res, err)
	}
	res.Body.Close()
}

func (o *rootOwner) authData(flags byte) []byte {
	host := sha256.Sum256([]byte("localhost"))
	o.count++
	return binary.BigEndian.AppendUint32(append(host[:], flags), o.count)
}

func (o *rootOwner) clientData(kind, challenge string) []byte {
	raw, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": o.web.URL, "crossOrigin": false})
	return raw
}

var rootBase64 = base64.RawURLEncoding.EncodeToString

// enroll adds this device. bearer stands for an agent that knows the token.
func (o *rootOwner) enroll(bearer string) int {
	o.t.Helper()
	const base = "/admin/api/security/mfa/webauthn/register/"
	status, options := o.http(o.browser, http.MethodPost, base+"begin", bearer, map[string]any{})
	if status != http.StatusOK {
		return status
	}
	public, err := webauthncbor.Marshal(webauthncose.EC2PublicKeyData{PublicKeyData: webauthncose.PublicKeyData{KeyType: 2, Algorithm: -7}, Curve: 1,
		XCoord: o.key.X.FillBytes(make([]byte, 32)), YCoord: o.key.Y.FillBytes(make([]byte, 32))})
	if err != nil {
		o.t.Fatal(err)
	}
	data := append(o.authData(0x45), make([]byte, 16)...)
	data = append(binary.BigEndian.AppendUint16(data, uint16(len(o.id))), o.id...)
	object, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": append(data, public...)})
	if err != nil {
		o.t.Fatal(err)
	}
	client := o.clientData("webauthn.create", firstString(mapValue(options["publicKey"]), "challenge"))
	status, answer := o.http(o.browser, http.MethodPost, base+"finish", bearer, map[string]any{"id": rootBase64(o.id), "rawId": rootBase64(o.id), "type": "public-key",
		"response": map[string]any{"clientDataJSON": rootBase64(client), "attestationObject": rootBase64(object)}})
	if status != http.StatusOK {
		o.t.Logf("enroll: %d %v", status, answer)
	}
	return status
}

func (o *rootOwner) assertion(challenge string) map[string]any {
	o.t.Helper()
	data, client := o.authData(0x05), o.clientData("webauthn.get", challenge)
	clientHash := sha256.Sum256(client)
	digest := sha256.Sum256(append(bytes.Clone(data), clientHash[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, o.key, digest[:])
	if err != nil {
		o.t.Fatal(err)
	}
	user := (adminWebAuthnUser{}).WebAuthnID()
	return map[string]any{"id": rootBase64(o.id), "rawId": rootBase64(o.id), "type": "public-key", "response": map[string]any{
		"clientDataJSON": rootBase64(client), "authenticatorData": rootBase64(data), "signature": rootBase64(signature), "userHandle": rootBase64(user)}}
}

func (o *rootOwner) begin(decision map[string]any) (int, string) {
	o.t.Helper()
	status, options := o.http(o.browser, http.MethodPost, "/admin/root/begin", "", decision)
	return status, firstString(mapValue(options["publicKey"]), "challenge")
}

func (o *rootOwner) finish(decision, assertion map[string]any) int {
	o.t.Helper()
	status, _ := o.http(o.browser, http.MethodPost, "/admin/root/finish", "", map[string]any{"decision": decision, "assertion": assertion})
	return status
}

func (o *rootOwner) confirm(decision map[string]any) int {
	o.t.Helper()
	status, challenge := o.begin(decision)
	if status != http.StatusOK {
		return status
	}
	return o.finish(decision, o.assertion(challenge))
}

func (o *rootOwner) state() map[string]any {
	o.t.Helper()
	status, state := o.http(o.browser, http.MethodGet, "/admin/root/state", "", nil)
	if status != http.StatusOK {
		o.t.Fatalf("state: HTTP %d %v", status, state)
	}
	return state
}

func (o *rootOwner) request(id string) map[string]any {
	o.t.Helper()
	for _, row := range outputRows(o.state()["requests"]) {
		if request := mapValue(row); firstString(request, "id") == id {
			return request
		}
	}
	o.t.Fatalf("the phone does not show request %s: %v", id, o.state())
	return nil
}

func (o *rootOwner) allow(id, answer string) map[string]any {
	o.t.Helper()
	return map[string]any{"op": "allow", "request": id, "digest": o.request(id)["digest"], "answer": answer}
}

func (o *rootOwner) mustConfirm(decision map[string]any) {
	o.t.Helper()
	if status := o.confirm(decision); status != http.StatusOK {
		o.t.Fatalf("%v: HTTP %d", decision, status)
	}
}

func rootCommand(cmd string) map[string]any { return map[string]any{"cmd": cmd, "run_as_user": "root"} }

func readyOwner(f *rootFixture, mode string) *rootOwner {
	f.t.Helper()
	o := f.owner()
	o.password()
	if status := o.enroll(""); status != http.StatusOK {
		f.t.Fatalf("first passkey: HTTP %d", status)
	}
	o.mustConfirm(map[string]any{"op": "mode", "machine": "box", "mode": mode})
	return o
}

func TestRootRunsAsBeforeUntilTheOwnerChoosesAMode(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	agent := f.connect("agent-one")
	for name, args := range map[string]map[string]any{"root": rootCommand("id"), "other field": {"cmd": "id", "user": "0"}, "ordinary": {"cmd": "id"}} {
		f.mustRun(name, agent, "", args)
	}
	o := f.owner()
	o.password()
	if status := o.enroll(""); status != http.StatusOK {
		t.Fatalf("passkey: HTTP %d", status)
	}
	f.mustRun("a passkey alone switches nothing on", agent, "", rootCommand("id"))
}

func TestRootOpensForOneChatWithOnePasskeyAnswer(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	one, two := f.connect("agent-one"), f.connect("agent-two")
	o := readyOwner(f, "window")

	f.mustRun("ordinary commands never ask", one, "chat-a", map[string]any{"cmd": "grep sudo /etc/group"})
	for name, args := range map[string]map[string]any{"root": rootCommand("id"), "0": {"cmd": "id", "run_as_user": "0"}, "#0": {"cmd": "id", "user": "#0"}, "another user": {"cmd": "id", "run_as_user": "postgres"}} {
		id := f.mustWait(name, one, "chat-a", args)
		if status, _ := o.http(o.browser, http.MethodPost, "/admin/root/deny", "", map[string]any{"request": id}); status != http.StatusOK {
			t.Fatalf("deny: HTTP %d", status)
		}
	}
	first := f.mustWait("first root command", one, "chat-a", rootCommand("systemctl restart one"))
	second := f.mustWait("second command of the same chat", one, "chat-a", rootCommand("systemctl restart two"))
	if shown := o.request(first); shown["machine"] != "box" || shown["user"] != "root" || !strings.Contains(firstString(shown, "agent"), "Claude") ||
		shown["command"] != "systemctl restart one" || shown["session"] != true {
		t.Fatalf("the phone shows %v", shown)
	}
	o.mustConfirm(o.allow(first, "session"))
	got := []string{firstString(f.poll(), "cmd"), firstString(f.poll(), "cmd")}
	if strings.Join(got, ",") != "systemctl restart one,systemctl restart two" {
		t.Fatalf("BezHands started %v by itself, requests %s and %s", got, first, second)
	}
	f.mustRun("the open chat", one, "chat-a", rootCommand("id"))
	f.mustWait("another chat of the same connection", one, "chat-b", rootCommand("id"))
	f.mustWait("the same chat name in another connection", two, "chat-a", rootCommand("id"))
	f.mustWait("the same connection without a chat name", one, "", rootCommand("id"))

	grant := mapValue(outputRows(o.state()["grants"])[0])
	if status, _ := o.http(o.browser, http.MethodPost, "/admin/root/close", "", map[string]any{"grant": grant["id"]}); status != http.StatusOK {
		t.Fatalf("close: HTTP %d", status)
	}
	last := f.mustWait("after closing", one, "chat-a", rootCommand("id"))
	o.mustConfirm(o.allow(last, "session"))
	f.poll()
	f.clock.Store(24*3600 + 1)
	f.mustWait("a day later", one, "chat-a", rootCommand("id"))
}

func TestRootWindowForEverybodyEndsAndSkipsNewConnections(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	one, two := f.connect("agent-one"), f.connect("agent-two")
	o := readyOwner(f, "window")
	id := f.mustWait("closed", one, "", rootCommand("id"))
	if o.request(id)["session"] != false {
		t.Fatal("a client without a chat name was offered a session")
	}
	if status := o.confirm(o.allow(id, "session")); status == http.StatusOK {
		t.Fatal("a session grant without a chat name")
	}
	o.mustConfirm(o.allow(id, "all"))
	f.poll()
	f.mustRun("everybody", two, "chat", rootCommand("id"))
	f.clock.Store(60)
	f.mustWait("a connection made inside the window", f.connect("agent-late"), "chat", rootCommand("id"))
	f.clock.Store(6*3600 + 1)
	f.mustWait("after six hours", two, "chat", rootCommand("id"))
	o.mustConfirm(map[string]any{"op": "open", "machine": "box"})
	for f.poll() != nil {
	}
	f.mustRun("opened ahead of the night", two, "chat", rootCommand("id"))
}

func TestRootEveryTimeIgnoresOpenPermissions(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	agent := f.connect("agent-one")
	o := readyOwner(f, "every")
	for range 2 {
		id := f.mustWait("each command", agent, "chat", rootCommand("id"))
		if shown := o.request(id); shown["session"] != false || shown["all"] != false {
			t.Fatalf("a window is offered where it means nothing: %v", shown)
		}
		o.mustConfirm(o.allow(id, "once"))
		if f.poll() == nil {
			t.Fatal("the allowed command did not start")
		}
	}
	waiting := f.mustWait("switching off", agent, "chat", rootCommand("id"))
	o.mustConfirm(map[string]any{"op": "mode", "machine": "box", "mode": "open"})
	if job := f.poll(); job == nil {
		t.Fatalf("%s still waits after the owner stopped asking", waiting)
	}
	f.mustRun("open again", agent, "chat", rootCommand("id"))
}

// Agents know the admin password and the control token.
func TestRootNeedsThePasskeyForThatVeryDecision(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	agent := f.connect("agent-one")
	o := readyOwner(f, "window")
	id, other := f.mustWait("one", agent, "a", rootCommand("one")), f.mustWait("two", agent, "b", rootCommand("two"))

	thief := f.owner()
	thief.password()
	for _, bearer := range []string{"", "ctl", agent} {
		if status := thief.enroll(bearer); status != http.StatusForbidden {
			t.Fatalf("a second passkey without the first one: HTTP %d", status)
		}
	}
	once := o.allow(id, "once")
	if status, _ := f.http(thief.browser, http.MethodPost, "/admin/root/finish", "ctl", map[string]any{"decision": once}); status != http.StatusForbidden {
		t.Fatalf("password and control token gave root: HTTP %d", status)
	}
	if status := thief.confirm(once); status != http.StatusForbidden {
		t.Fatalf("a foreign key gave root: HTTP %d", status)
	}
	for _, path := range []string{"/admin/api/approvals/" + id, "/admin/root/allow"} {
		if status, _ := f.http(thief.browser, http.MethodPost, path, "ctl", map[string]any{"action": "approve", "request": id}); status == http.StatusOK {
			t.Fatalf("%s gave root", path)
		}
	}
	_, challenge := o.begin(once)
	proof := o.assertion(challenge)
	for name, decision := range map[string]map[string]any{"another request": o.allow(other, "once"), "a wider answer": o.allow(id, "all"), "a mode": {"op": "mode", "machine": "box", "mode": "open"}} {
		_, challenge = o.begin(once)
		proof = o.assertion(challenge)
		if status := o.finish(decision, proof); status != http.StatusForbidden {
			t.Fatalf("a passkey answer for one request allowed %s: HTTP %d", name, status)
		}
	}
	if job := f.poll(); job != nil {
		t.Fatalf("the machine got %v", job)
	}
	_, challenge = o.begin(once)
	proof = o.assertion(challenge)
	if status := o.finish(once, proof); status != http.StatusOK {
		t.Fatalf("the owner: HTTP %d", status)
	}
	if f.poll() == nil {
		t.Fatal("the allowed command did not start")
	}
	if status := o.finish(once, proof); status != http.StatusForbidden {
		t.Fatalf("the same answer twice: HTTP %d", status)
	}
	if status := o.confirm(once); status != http.StatusConflict {
		t.Fatalf("a decided request: HTTP %d", status)
	}
	second := f.owner()
	second.browser = o.browser
	if status := o.confirmLogin(); status != http.StatusOK {
		t.Fatalf("passkey sign-in of the panel: HTTP %d", status)
	}
	if status := second.enroll(""); status != http.StatusOK {
		t.Fatalf("a second device after the first one confirmed: HTTP %d", status)
	}
}

func (o *rootOwner) confirmLogin() int {
	const base = "/admin/api/security/mfa/webauthn/login/"
	_, options := o.http(o.browser, http.MethodPost, base+"begin", "", map[string]any{})
	status, _ := o.http(o.browser, http.MethodPost, base+"finish", "", o.assertion(firstString(mapValue(options["publicKey"]), "challenge")))
	return status
}

func TestRootPageShowsNothingBeforeSignIn(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	agent := f.connect("agent-one")
	o := readyOwner(f, "window")
	f.mustWait("one", agent, "a", rootCommand("secret-looking-command"))
	stranger := &http.Client{}
	for path, want := range map[string]int{"": 200, "app.js": 200, "style.css": 200, "worker.js": 200, "app.webmanifest": 200, "icon-180.png": 200, "icon-192.png": 200, "icon-512.png": 200, "state": 401, "../server.go": 404} {
		status, body := f.http(stranger, http.MethodGet, "/admin/root/"+path, "", nil)
		if status != want && !(path == "../server.go" && status != 200) || strings.Contains(firstString(body, "text"), "secret-looking-command") {
			t.Errorf("%q: HTTP %d", path, status)
		}
	}
	for _, bearer := range []string{"ctl", agent} {
		if status, _ := f.http(stranger, http.MethodGet, "/admin/root/state", bearer, nil); status != 401 {
			t.Errorf("a token reads the requests: HTTP %d", status)
		}
	}
	// A phone that never saw the password signs in with the passkey alone.
	jar, _ := cookiejar.New(nil)
	phone := *o
	phone.browser = &http.Client{Jar: jar}
	if status := phone.confirm(map[string]any{"op": "login"}); status != http.StatusOK {
		t.Fatalf("passkey sign-in: HTTP %d", status)
	}
	if len(outputRows(phone.state()["requests"])) != 1 {
		t.Fatal("the phone does not see the request")
	}
	if status, _ := f.http(phone.browser, http.MethodGet, "/admin/api/overview", "", nil); status != http.StatusOK {
		t.Fatalf("one passkey sign-in did not open the panel: HTTP %d", status)
	}
	// The long sign-in shows requests; the panel wants a fresh one.
	site, _ := url.Parse(f.web.URL + "/admin/root/")
	jar.SetCookies(site, []*http.Cookie{{Name: adminSessionCookieName, Path: "/", MaxAge: -1}})
	if status, _ := f.http(phone.browser, http.MethodGet, "/admin/api/overview", "", nil); status == http.StatusOK {
		t.Fatal("the sign-in for requests alone opened the panel")
	}
	if len(outputRows(phone.state()["requests"])) != 1 {
		t.Fatal("the requests are gone together with the panel")
	}
	f.http(phone.browser, http.MethodGet, "/admin/logout", "", nil)
	if status, _ := f.http(phone.browser, http.MethodGet, "/admin/root/state", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("the requests stay open after signing out: HTTP %d", status)
	}
	req, _ := http.NewRequest(http.MethodPost, f.web.URL+"/admin/root/deny", strings.NewReader(`{"request":"x"}`))
	req.Header.Set("Origin", "https://evil.example")
	if res, err := o.browser.Do(req); err != nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("a foreign site: %v %v", res, err)
	}
}

func TestRootAskingNeedsAClientThatKeepsTheDoor(t *testing.T) {
	for name, change := range map[string]func(*rootFixture){
		"an older client": func(f *rootFixture) { f.door = "" }, "root is the ordinary user": func(f *rootFixture) { f.user = "root" },
		"nothing to give": func(f *rootFixture) { f.runsAs = "agent" }} {
		t.Run(name, func(t *testing.T) {
			f := newRootFixture(t, t.TempDir())
			o := f.owner()
			o.password()
			if status := o.enroll(""); status != http.StatusOK {
				t.Fatal(status)
			}
			change(f)
			f.poll()
			if status := o.confirm(map[string]any{"op": "mode", "machine": "box", "mode": "window"}); status != http.StatusConflict {
				t.Fatalf("the page promised protection it does not have: HTTP %d", status)
			}
		})
	}
}

func TestRootChoiceSurvivesARestartAndABrokenFileStopsRoot(t *testing.T) {
	dir := t.TempDir()
	f := newRootFixture(t, dir)
	agent := f.connect("agent-one")
	readyOwner(f, "window")
	id := f.mustWait("before", agent, "chat", rootCommand("id"))
	_ = f.hub.Close()

	again := newRootFixture(t, dir)
	agent = again.connect("agent-one")
	if job := again.poll(); job != nil {
		t.Fatalf("a restart let %s through: %v", id, job)
	}
	again.mustWait("after a restart", agent, "chat", rootCommand("id"))
	if err := writeSecretFileAtomic(again.hub.rootAccessPath(), []byte("{")); err != nil {
		t.Fatal(err)
	}
	text, _ := again.command(agent, "chat", rootCommand("id"))
	if job := again.poll(); job != nil || !strings.Contains(text, "root settings cannot be read") {
		t.Fatalf("unreadable settings let root through: %v %s", job, text)
	}
	again.mustRun("ordinary commands do not depend on them", agent, "chat", map[string]any{"cmd": "id"})
}

// Every way to look at a waiting command says that a person has to answer.
func TestRootWaitIsPlainInEveryAnswer(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	agent := f.connect("agent-one")
	readyOwner(f, "window")
	text, id := f.exec(agent, "chat", map[string]any{"code": `return await mcp.tasks.start("shell:box", "shell_exec", {cmd:"id", run_as_user:"root"})`})
	if !strings.Contains(text, rootWaitMessage) {
		t.Errorf("tasks.start: %s", text)
	}
	if id = firstMatch(text, `taskId\\*":\\*"`); id == "" {
		t.Fatalf("no task id: %s", text)
	}
	for name, code := range map[string]string{
		"get": `return await mcp.tasks.get("` + id + `")`, "wait": `return await mcp.tasks.wait("` + id + `", {timeout_ms: 200})`,
		"sh": `return await mcp.sh("shell:box", "id", {run_as_user: "root"})`, "call": `return await mcp.call("shell:box", "shell_exec", {cmd:"id", run_as_user:"root"})`} {
		if text, _ := f.exec(agent, "chat", map[string]any{"code": code}); !strings.Contains(text, rootWaitMessage) {
			t.Errorf("%s: %s", name, text)
		}
	}
	if text := f.job(agent, id); !strings.Contains(text, rootWaitMessage) {
		t.Errorf("job: %s", text)
	}
}

func TestRootDenialReachesTheAgent(t *testing.T) {
	f := newRootFixture(t, t.TempDir())
	agent := f.connect("agent-one")
	o := readyOwner(f, "window")
	id := f.mustWait("root", agent, "chat", rootCommand("id"))
	if status, _ := o.http(o.browser, http.MethodPost, "/admin/root/deny", "", map[string]any{"request": id}); status != http.StatusOK {
		t.Fatal(status)
	}
	if text := f.job(agent, id); !strings.Contains(text, "the owner said no") {
		t.Fatalf("the agent reads %s", text)
	}
	if job := f.poll(); job != nil {
		t.Fatalf("a refused command ran: %v", job)
	}
}

func TestRootStateDecisions(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	asker := rootAsker{Connection: "c", Session: "s", Since: now.Add(-time.Hour)}
	session, _ := newRootGrant("1", rootGrantSession, "box", "", asker, now)
	all, _ := newRootGrant("2", rootGrantAll, "box", "", asker, now)
	with := func(mode rootMode, grants ...rootGrant) rootState {
		state := emptyRootState()
		state.Modes["box"] = mode
		for _, grant := range grants {
			state.Grants[grant.ID] = grant
		}
		return state
	}
	for name, c := range map[string]struct {
		state   rootState
		machine string
		asker   rootAsker
		at      time.Duration
		want    bool
	}{
		"no record":          {emptyRootState(), "box", asker, 0, true},
		"another machine":    {with(rootModeWindow, all), "other", asker, 0, true},
		"closed":             {with(rootModeWindow), "box", asker, 0, false},
		"session":            {with(rootModeWindow, session), "box", asker, time.Hour, true},
		"session ended":      {with(rootModeWindow, session), "box", asker, rootSessionTTL, false},
		"every":              {with(rootModeEvery, session, all), "box", asker, 0, false},
		"unknown mode":       {with("later", all), "box", asker, 0, false},
		"nobody inside all":  {with(rootModeWindow, all), "box", rootAsker{}, 0, false},
		"unknown age in all": {with(rootModeWindow, all), "box", rootAsker{Connection: "old"}, 0, true},
	} {
		if got := c.state.allows(c.machine, c.asker, now.Add(c.at)); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	state := with(rootModeWindow, session, all)
	records := state.records()
	if len(records) != 3 || !maps.Equal(state.Modes, map[string]rootMode{"box": rootModeWindow}) {
		t.Fatalf("records %v", records)
	}
	next, err := state.withMode("box", rootModeEvery, now)
	if err != nil || len(next.Grants) != 0 || len(state.Grants) != 2 {
		t.Fatalf("a new mode keeps old permissions: %v %v", next, err)
	}
}
