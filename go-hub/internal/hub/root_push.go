package hub

import (
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

const rootPushKeyInfo = "bezhands/root-push/vapid/v1"

// rootPushKeys derives the sender key from the secret that every Hub able to
// lead already shares. A phone therefore stays subscribed when the leader
// changes, and there is no new key to store or copy.
func rootPushKeys(secret string) (private, public string, err error) {
	if secret == "" {
		return "", "", errors.New("notifications need a configured Hub secret")
	}
	seed, err := hkdf.Key(sha256.New, []byte(secret), nil, rootPushKeyInfo, 32)
	if err != nil {
		return "", "", err
	}
	key, err := ecdh.P256().NewPrivateKey(seed)
	if err != nil {
		return "", "", err
	}
	encode := base64.RawURLEncoding.EncodeToString
	return encode(key.Bytes()), encode(key.PublicKey().Bytes()), nil
}

func validPushSubscription(sub webpush.Subscription) bool {
	u, err := url.Parse(sub.Endpoint)
	if err != nil || len(sub.Endpoint) > 4096 || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Path == "" {
		return false
	}
	switch u.Host {
	case "fcm.googleapis.com", "web.push.apple.com", "updates.push.services.mozilla.com":
	default:
		return false
	}
	decode := base64.RawURLEncoding.DecodeString
	auth, err := decode(sub.Keys.Auth)
	if err != nil || len(auth) != 16 {
		return false
	}
	public, err := decode(sub.Keys.P256dh)
	if err != nil {
		return false
	}
	_, err = ecdh.P256().NewPublicKey(public)
	return err == nil
}

func (s rootState) withDevice(sub webpush.Subscription) (rootState, error) {
	if !validPushSubscription(sub) {
		return s, errors.New("unsupported subscription")
	}
	next := s.clone()
	next.Devices[sha256Hex([]byte(sub.Endpoint))] = sub
	if len(next.Devices) > rootMaxDevices {
		return s, errors.New("too many devices")
	}
	return next, nil
}

func (s rootState) withoutDevices(ids ...string) rootState {
	next := s.clone()
	for _, id := range ids {
		delete(next.Devices, id)
	}
	return next
}

// rootPushText never carries the command: a lock screen is public.
func rootPushText(request rootRequest) []byte {
	raw, _ := json.Marshal(map[string]string{
		"title": request.Machine + ": нужен root",
		"body":  "Просит " + shortText(request.Agent, 120),
		"tag":   request.Job,
	})
	return raw
}

// sendRootPush reports the devices that the push service no longer knows.
func sendRootPush(state rootState, payload []byte, secret, origin string, client webpush.HTTPClient) (gone []string, err error) {
	private, public, err := rootPushKeys(secret)
	if err != nil {
		return nil, err
	}
	failed := 0
	for id, sub := range state.Devices {
		if !validPushSubscription(sub) {
			continue
		}
		resp, sendErr := webpush.SendNotification(payload, &sub, &webpush.Options{
			Subscriber: origin, HTTPClient: client, VAPIDPublicKey: public, VAPIDPrivateKey: private,
			TTL: int(rootRequestTTL.Seconds()), Urgency: webpush.UrgencyHigh,
		})
		if sendErr != nil {
			failed++
			continue
		}
		resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
			gone = append(gone, id)
		case resp.StatusCode/100 != 2:
			failed++
		}
	}
	if failed > 0 {
		return gone, errors.New("one or more root notifications failed")
	}
	return gone, nil
}

func (s *Server) rootPushSecret() string {
	return firstNonEmpty(s.cfg.OAuthClientSecret, s.cfg.AdminPassword)
}

// notifyRoot never delays the agent that asked.
func (s *Server) notifyRoot(request rootRequest) {
	go func() {
		state, err := s.loadRootState()
		if err != nil || len(state.Devices) == 0 {
			return
		}
		client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		gone, err := sendRootPush(state, rootPushText(request), s.rootPushSecret(), s.cfg.PublicOrigin, client)
		if err != nil {
			log.Print(err)
		}
		if len(gone) == 0 {
			return
		}
		if err := s.changeRootState(func(state rootState) (rootState, error) { return state.withoutDevices(gone...), nil }); err != nil {
			log.Printf("old notification devices were not removed: %v", err)
		}
	}()
}
