package hub

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	webpush "github.com/SherClockHolmes/webpush-go"
)

type pushSink struct {
	status map[string]int
	seen   []*http.Request
	size   int
}

func (f *pushSink) Do(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	f.seen, f.size = append(f.seen, r), len(body)
	if status := f.status[r.URL.Hostname()]; status > 0 {
		return &http.Response{StatusCode: status, Body: http.NoBody}, err
	} else if status < 0 {
		return nil, errors.New("no network")
	}
	return &http.Response{StatusCode: http.StatusCreated, Body: http.NoBody}, err
}

func pushDeviceFixture(t *testing.T, endpoint string) webpush.Subscription {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	return webpush.Subscription{Endpoint: endpoint, Keys: webpush.Keys{P256dh: encode(key.PublicKey().Bytes()), Auth: encode(make([]byte, 16))}}
}

func TestRootPushReachesEveryDeviceWithoutTheCommand(t *testing.T) {
	state := emptyRootState()
	for _, endpoint := range []string{"https://fcm.googleapis.com/a", "https://web.push.apple.com/b", "https://updates.push.services.mozilla.com/c"} {
		next, err := state.withDevice(pushDeviceFixture(t, endpoint))
		if err != nil {
			t.Fatal(err)
		}
		state = next
	}
	text := rootPushText(rootRequest{Job: "job-1", Machine: "box", Agent: "Claude", Command: "cat /etc/shadow", User: "root"})
	if strings.Contains(string(text), "shadow") || !strings.Contains(string(text), "box") || !strings.Contains(string(text), "Claude") {
		t.Fatalf("the notification says %s", text)
	}
	sink := &pushSink{status: map[string]int{"web.push.apple.com": http.StatusGone, "updates.push.services.mozilla.com": -1}}
	gone, err := sendRootPush(state, text, "shared", "https://hub.example", sink)
	if len(sink.seen) != 3 || err == nil || len(gone) != 1 || len(state.withoutDevices(gone...).Devices) != 2 {
		t.Fatalf("sent %d, gone %v, error %v", len(sink.seen), gone, err)
	}
	for _, r := range sink.seen {
		if r.Header.Get("TTL") != "86400" || r.Header.Get("Urgency") != "high" || r.Header.Get("Content-Encoding") != "aes128gcm" || !strings.HasPrefix(r.Header.Get("Authorization"), "vapid ") {
			t.Errorf("headers %v", r.Header)
		}
	}
	for _, endpoint := range []string{"http://fcm.googleapis.com/a", "https://127.0.0.1/a", "https://fcm.googleapis.com.evil.example/a", "https://web.push.apple.com@localhost/a"} {
		if _, err := state.withDevice(pushDeviceFixture(t, endpoint)); err == nil {
			t.Errorf("%s was accepted", endpoint)
		}
	}
}

// The phone subscribes once: any Hub with the shared secret signs with the same key.
func TestRootPushKeyIsTheSameOnEveryHub(t *testing.T) {
	private, public, err := rootPushKeys("shared")
	againPrivate, againPublic, _ := rootPushKeys("shared")
	_, other, _ := rootPushKeys("another")
	if err != nil || private != againPrivate || public != againPublic || public == other {
		t.Fatal("the sender key depends on something else than the shared secret")
	}
	if raw, err := base64.RawURLEncoding.DecodeString(public); err != nil || len(raw) != 65 || raw[0] != 4 {
		t.Fatalf("browsers need an uncompressed point: %d %v", len(raw), err)
	}
	if _, _, err := rootPushKeys(""); err == nil {
		t.Fatal("a Hub without a secret has a guessable key")
	}
}
