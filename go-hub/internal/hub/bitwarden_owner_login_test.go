package hub

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/megamen32/gptadmin/go-hub/internal/bitwarden"
	bw "github.com/megamen32/gptadmin/go-hub/internal/bitwarden/bitwardentest"
)

// folderLogin reads one login from the fake by its title, as the owner would.
func folderLogin(t *testing.T, f *bw.Fake, acc *bw.Account, title string) []bitwarden.Login {
	t.Helper()
	c := bitwarden.Client{HTTP: f.Server.Client(), IdentityURL: f.URL(), APIURL: f.URL(), DeviceID: bitwardenDeviceID}
	tok, err := c.Login(t.Context(), acc.ClientID, acc.ClientSecret)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.Sync(t.Context(), tok)
	if err != nil {
		t.Fatal(err)
	}
	vault, err := bitwarden.OpenVault(raw, acc.Email, acc.Password)
	if err != nil {
		t.Fatal(err)
	}
	out := []bitwarden.Login{}
	for _, l := range vault.Logins {
		if l.Name == title {
			out = append(out, l)
		}
	}
	return out
}

func postSecretInput(t *testing.T, s *Server, answer, value string) {
	t.Helper()
	link := regexp.MustCompile(`https://hub\.example/secret-input/[A-Za-z0-9_-]+`).FindString(answer)
	r := httptest.NewRequest(http.MethodPost, link, strings.NewReader(url.Values{"value": {value}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if body, _ := io.ReadAll(w.Body); w.Code != 200 {
		t.Fatalf("input link: %d %s from %.300s", w.Code, body, answer)
	}
}

func TestAnAgentSavesALoginForTheOwnerInBitwarden(t *testing.T) {
	for _, acc := range bw.Accounts(t) {
		t.Run(acc.Name, func(t *testing.T) {
			f := bw.New(t, acc)
			s := bitwardenServerForTest(t, f, acc)
			syncRound(t, s)

			// The password lies on a server: the agent pipes it into the link.
			answer := agentCall(t, s, "secret_request", `{"name":"Auto-gram","account":"owner","scope":"https://new.example.test/login","owner_login":true}`)
			if !strings.Contains(answer, "--data-urlencode value@-") {
				t.Fatalf("no way to hand over an existing password: %.400s", answer)
			}
			syncRound(t, s)
			if got := folderLogin(t, f, acc, "Auto-gram"); len(got) != 0 {
				t.Fatal("a login without a password was created")
			}
			postSecretInput(t, s, answer, "existing-pass-1")
			syncRound(t, s)
			got := folderLogin(t, f, acc, "Auto-gram")
			if len(got) != 1 || got[0].Username != "owner" || got[0].Password != "existing-pass-1" || len(got[0].URIs) != 1 || got[0].URIs[0].URI != "https://new.example.test" {
				t.Fatalf("the owner sees %+v", got)
			}
			if status := agentCall(t, s, "secret_status", `{"name":"Auto-gram"}`); !strings.Contains(status, `source`) || strings.Contains(status, "sync_problem") || strings.Contains(status, "existing-pass-1") {
				t.Errorf("status: %.500s", status)
			}
			if value := agentEnvValue(t, s, "Auto-gram"); value != "existing-pass-1" {
				t.Error("the agent can no longer use its login")
			}

			// A new password for a new login; repeating the call makes nothing new.
			call := `{"name":"Shop-admin","account":"boss","scope":"shop.example.test","owner_login":true,"generate":true}`
			first := agentCall(t, s, "secret_request", call)
			syncRound(t, s)
			for _, shown := range []string{first, agentCall(t, s, "secret_request", call)} {
				if !strings.Contains(shown, "secret:Shop-admin") || !strings.Contains(shown, "Tell the owner only") || strings.Contains(shown, "content_id") {
					t.Errorf("the answer is cut or lacks the mark: %.900s", shown)
				}
			}
			syncRound(t, s)
			syncRound(t, s)
			if got := folderLogin(t, f, acc, "Shop-admin"); len(got) != 1 || got[0].Password != agentEnvValue(t, s, "Shop-admin") || strings.Contains(first, got[0].Password) {
				t.Errorf("generated login: %d copies", len(got))
			}

			// The owner changes it in Bitwarden: the agent gets the new one.
			changeBitwarden(f, func() {
				acc.Put("c-made-1", acc.SharedLogin(t, "c-made-1", "Auto-gram", "owner-pass-2", "new.example.test"))
			})
			syncRound(t, s)
			if value := agentEnvValue(t, s, "Auto-gram"); value != "owner-pass-2" {
				t.Error("a created login is not synced like the others")
			}
		})
	}
}

func TestOwnerLoginSendsASecretSavedEarlier(t *testing.T) {
	acc := bw.Accounts(t)[0]
	f := bw.New(t, acc)
	s := bitwardenServerForTest(t, f, acc)
	agentCall(t, s, "secret_request", `{"name":"panel","generate":true}`)
	if answer := agentCall(t, s, "secret_request", `{"name":"panel","owner_login":true}`); !strings.Contains(answer, "needs name") {
		t.Fatalf("missing fields must be named: %.300s", answer)
	}
	agentCall(t, s, "secret_request", `{"name":"panel","owner_login":true,"account":"root","scope":"panel.example.test"}`)
	syncRound(t, s)
	if got := folderLogin(t, f, acc, "panel"); len(got) != 1 || got[0].Username != "root" {
		t.Fatalf("got %+v", got)
	}
}

// A login for the owner lives in their Bitwarden, so "remember":false and
// "single_use":true must not quietly keep it from getting there.
func TestOwnerLoginIsAlwaysRemembered(t *testing.T) {
	acc := bw.Accounts(t)[0]
	f := bw.New(t, acc)
	s := bitwardenServerForTest(t, f, acc)
	answer := agentCall(t, s, "secret_request", `{"name":"panel","account":"root","scope":"panel.example.test","owner_login":true,"remember":false,"single_use":true}`)
	postSecretInput(t, s, answer, "panel-pass-1")
	syncRound(t, s)
	if got := folderLogin(t, f, acc, "panel"); len(got) != 1 || got[0].Password != "panel-pass-1" {
		t.Fatalf("the owner sees %d logins", len(got))
	}
}

func TestALostCreateAnswerMakesNoSecondLogin(t *testing.T) {
	acc := bw.Accounts(t)[0]
	f := bw.New(t, acc)
	f.LoseCreate = true
	s := bitwardenServerForTest(t, f, acc)
	agentCall(t, s, "secret_request", `{"name":"panel","owner_login":true,"account":"root","scope":"panel.example.test","generate":true}`)
	syncRound(t, s)
	if status := agentCall(t, s, "secret_status", `{"name":"panel"}`); !strings.Contains(status, "retried every minute") {
		t.Errorf("the failure is hidden: %.400s", status)
	}
	syncRound(t, s)
	syncRound(t, s)
	if f.Created != 1 || len(folderLogin(t, f, acc, "panel")) != 1 {
		t.Fatalf("%d logins created", f.Created)
	}
	if status := agentCall(t, s, "secret_status", `{"name":"panel"}`); strings.Contains(status, "sync_problem") || !strings.Contains(status, "source") || strings.Contains(status, "panel-") {
		t.Errorf("not linked: %.400s", status)
	}
}

func TestOwnerLoginWithoutBitwardenSaysSo(t *testing.T) {
	acc := bw.Accounts(t)[0]
	s := bitwardenServerForTest(t, bw.New(t, acc), acc)
	s.cfg.BitwardenSecretRef = ""
	if answer := agentCall(t, s, "secret_request", `{"name":"panel","owner_login":true,"account":"root","scope":"panel.example.test"}`); !strings.Contains(answer, "not set up") {
		t.Fatalf("%.300s", answer)
	}
}

func TestPlanOwnerLogins(t *testing.T) {
	waiting := func(name string) persistedSecretRequest {
		return persistedSecretRequest{Name: name, Account: "root", Remember: true, Status: "ready", OwnerFingerprint: "me", OwnerLogin: true}
	}
	shared := persistedSecretRequest{Name: "Busy", Remember: true, Status: "ready", OwnerFingerprint: sharedVault}
	decoy := persistedSecretRequest{Name: "bait", Remember: true, Status: "ready", OwnerFingerprint: decoyVault}
	item := func(ext, name, account, value string) bitwarden.Secret {
		return bitwarden.Secret{External: ext, Name: name, Account: account, Value: value}
	}
	for name, tc := range map[string]struct {
		requests map[string]persistedSecretRequest
		remote   []bitwarden.Secret
		want     ownerLoginStep
	}{
		"free name":            {map[string]persistedSecretRequest{"r": waiting("new")}, nil, ownerLoginStep{Ref: "r"}},
		"name of a shared one": {map[string]persistedSecretRequest{"r": waiting("busy"), "s": shared}, nil, ownerLoginStep{Ref: "r", Problem: nameTakenText}},
		"name of a decoy":      {map[string]persistedSecretRequest{"r": waiting("bait"), "d": decoy}, nil, ownerLoginStep{Ref: "r"}},
		"created before":       {map[string]persistedSecretRequest{"r": waiting("new")}, []bitwarden.Secret{item("bitwarden:1", "New", "root", "v")}, ownerLoginStep{Ref: "r", External: "bitwarden:1"}},
		"other password":       {map[string]persistedSecretRequest{"r": waiting("new")}, []bitwarden.Secret{item("bitwarden:1", "new", "root", "x")}, ownerLoginStep{Ref: "r", Problem: nameTakenText}},
		"other account":        {map[string]persistedSecretRequest{"r": waiting("new")}, []bitwarden.Secret{item("bitwarden:1", "new", "me", "v")}, ownerLoginStep{Ref: "r", Problem: nameTakenText}},
	} {
		got := planOwnerLogins(tc.requests, map[string]string{"r": "v", "s": "z", "d": "z"}, tc.remote)
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := planOwnerLogins(map[string]persistedSecretRequest{"a": waiting("x"), "b": waiting("X")}, map[string]string{"a": "1", "b": "2"}, nil); got[0].Problem != "" || got[1].Problem != nameTakenText {
		t.Errorf("two logins with one name: %+v", got)
	}
}
