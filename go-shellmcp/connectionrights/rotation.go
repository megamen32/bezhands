package connectionrights

import (
	"crypto/ed25519"
	"encoding/base64"
)

const MaxTransitions = 8

type Transition struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Signature string `json:"signature"`
}

func (t Transition) Valid() bool {
	key, err := DecodeKey(t.From)
	_, targetErr := DecodeKey(t.To)
	sig, sigErr := base64.RawURLEncoding.DecodeString(t.Signature)
	return err == nil && targetErr == nil && sigErr == nil && ed25519.Verify(key, []byte(RotationDomain+t.To), sig)
}

func HasPath(from, to string, chain []Transition) bool {
	if len(chain) > MaxTransitions {
		return false
	}
	seen := map[string]bool{from: true}
	queue := []string{from}
	for len(queue) > 0 {
		key := queue[0]
		queue = queue[1:]
		if key == to {
			return true
		}
		for _, link := range chain {
			if link.From == key && !seen[link.To] && link.Valid() {
				seen[link.To] = true
				queue = append(queue, link.To)
			}
		}
	}
	return false
}
