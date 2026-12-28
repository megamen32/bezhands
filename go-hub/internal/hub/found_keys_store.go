package hub

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// A found key is kept for the connection that saw it, so that the mark it got
// works in its later commands. It is not a saved secret: no other connection
// sees it, the page «Секреты» does not list it, and it goes when unused.

const (
	foundKeyLimit     = 1000
	foundKeyLife      = 30 * 24 * time.Hour
	foundKeyMaxSize   = 16 << 10
	foundKeyNamespace = "found-keys"
)

type foundKey struct {
	Owner string `json:"o"`
	Name  string `json:"n"`
	Value string `json:"v"`
	Used  int64  `json:"u"` // unix seconds
}

type foundKeys struct {
	mu     sync.Mutex
	saving sync.Mutex
	items  []foundKey
}

// keepFoundKey is pure: it returns the list with the key in it, its name, and
// whether the list is worth saving. Names come from newName. The least recently
// used keys leave a full list.
func keepFoundKey(items []foundKey, owner, kind, value string, now time.Time, newName func(kind string) string) ([]foundKey, string, bool) {
	for i := range items {
		if items[i].Owner == owner && items[i].Value == value {
			out := slices.Clone(items)
			stale := now.Unix()-items[i].Used > int64(time.Hour/time.Second)
			out[i].Used = now.Unix()
			return out, items[i].Name, stale
		}
	}
	oldest := now.Add(-foundKeyLife).Unix()
	out := slices.DeleteFunc(slices.Clone(items), func(k foundKey) bool { return k.Used < oldest })
	if len(out) >= foundKeyLimit {
		slices.SortStableFunc(out, func(a, b foundKey) int { return int(a.Used - b.Used) })
		out = slices.Delete(out, 0, len(out)-foundKeyLimit+1)
	}
	name := newName(kind)
	return append(out, foundKey{Owner: owner, Name: name, Value: value, Used: now.Unix()}), name, true
}

func newFoundKeyName(kind string) string {
	var raw [5]byte
	_, _ = rand.Read(raw[:])
	return "found-" + kind + "-" + hex.EncodeToString(raw[:])
}

func (s *Server) foundKeysFile() string { return filepath.Join(s.cfg.ConfigDir, "found-keys.sealed") }

// foundKeyMark returns the mark of a key that an output shows to owner.
func (s *Server) foundKeyMark(owner, kind, value string) string {
	if len(value) > foundKeyMaxSize {
		return ""
	}
	s.foundKeys.mu.Lock()
	items, name, save := keepFoundKey(s.foundKeys.items, owner, kind, value, s.now(), newFoundKeyName)
	s.foundKeys.items = items
	s.foundKeys.mu.Unlock()
	if save {
		// Without the file the mark still works until the hub restarts.
		if err := s.saveFoundKeys(); err != nil {
			log.Printf("keys found in output are not saved: %v", err)
		}
	}
	return secretMarkText(name)
}

func (s *Server) foundKeyValue(owner, name string) (string, bool) {
	s.foundKeys.mu.Lock()
	value, save := useFoundKey(s.foundKeys.items, owner, name, s.now())
	s.foundKeys.mu.Unlock()
	if save {
		if err := s.saveFoundKeys(); err != nil {
			log.Printf("the use of a key found in output is not saved: %v", err)
		}
	}
	return value, value != ""
}

// useFoundKey notes the use of a key. Once an hour is often enough for the file.
func useFoundKey(items []foundKey, owner, name string, now time.Time) (value string, save bool) {
	for i := range items {
		if k := &items[i]; k.Owner == owner && k.Name == name {
			save = now.Unix()-k.Used > int64(time.Hour/time.Second)
			k.Used = now.Unix()
			return k.Value, save
		}
	}
	return "", false
}

func (s *Server) saveFoundKeys() error {
	s.foundKeys.saving.Lock()
	defer s.foundKeys.saving.Unlock()
	s.foundKeys.mu.Lock()
	plain, err := json.Marshal(s.foundKeys.items)
	s.foundKeys.mu.Unlock()
	if err != nil {
		return err
	}
	sealed, err := s.sealPendingValue(foundKeyNamespace, "v1", plain)
	if err != nil {
		return err
	}
	return writeSecretFileAtomic(s.foundKeysFile(), sealed)
}

// loadFoundKeys runs once at start, before any request.
func (s *Server) loadFoundKeys() error {
	sealed, err := os.ReadFile(s.foundKeysFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	plain, err := s.openPendingValue(foundKeyNamespace, "v1", sealed)
	if err != nil {
		return err
	}
	return json.Unmarshal(plain, &s.foundKeys.items)
}

// hideFoundKeysIn replaces the keys in an answer that is about to leave for the
// caller. A caller without an identity could not use a mark, so it sees the
// answer unchanged.
func (s *Server) hideFoundKeysIn(r *http.Request, value any) any {
	owner := secretOwnerFingerprint(r)
	if owner == "" || s.secretStore == nil || s.secretStoreErr != nil {
		return value
	}
	data, err := json.Marshal(value)
	if err != nil || !hasFoundKeyAnchor(string(data)) {
		return value
	}
	var plain any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if dec.Decode(&plain) != nil {
		return value
	}
	return mapStrings(plain, func(text string) string {
		return hideFoundKeys(text, func(kind, key string) string { return s.foundKeyMark(owner, kind, key) })
	})
}

func foundKeyGone(name string) error {
	return fmt.Errorf("<secret:%s> stood for a key in an earlier output and is no longer kept. Read that place again to get a new mark", name)
}

// foundKeyLookup finds the caller's keys and names them for the masks of the
// call that uses them.
func (s *Server) foundKeyLookup(r *http.Request) func(string) (string, bool) {
	owner := secretOwnerFingerprint(r)
	return func(name string) (string, bool) {
		value, ok := s.foundKeyValue(owner, name)
		if ok {
			requestVaultUses(r).nameEcho(value, name)
		}
		return value, ok
	}
}

// fillFoundArgs puts found keys back into the arguments that within visits:
// mapFileStrings for a tool, so that a file an agent read and writes back keeps
// its key, or mapStrings for the stdin and env of a command.
func (s *Server) fillFoundArgs(r *http.Request, args map[string]any, within func(any, func(string) string) any) (map[string]any, []string, error) {
	var values []string
	var gone string
	lookup := s.foundKeyLookup(r)
	out := within(args, func(text string) string {
		filled, used, unknown := fillFoundMarks(text, lookup)
		values = append(values, used...)
		if gone == "" {
			gone = unknown
		}
		return filled
	})
	if gone != "" {
		return nil, nil, foundKeyGone(gone)
	}
	if len(values) == 0 {
		return args, nil, nil
	}
	return out.(map[string]any), values, nil
}

// fillFoundShellText does the same for the parts of a command that marks do not
// reach: stdin and longer env values. A mark in a here-document would have to
// stand in the command text, which every program on the host can read, so that
// one is refused.
func (s *Server) fillFoundShellText(r *http.Request, marked shellMarkArgs, args map[string]any) (map[string]any, []string, []string, error) {
	for _, key := range marked.heredoc {
		if isFoundKeyName(key) {
			return nil, nil, nil, errFoundKeyHeredoc(key)
		}
	}
	part := map[string]any{}
	for _, name := range []string{"stdin", "env"} {
		if name == "stdin" && isMCPShHelperArgv(args["argv"]) {
			continue // a script, whose marks are references already
		}
		if args[name] != nil {
			part[name] = args[name]
		}
	}
	filled, values, err := s.fillFoundArgs(r, part, mapStrings)
	if err != nil || len(values) == 0 {
		return args, nil, marked.notes, err
	}
	out := cloneMap(args)
	for name, value := range filled {
		out[name] = value
	}
	notes := slices.DeleteFunc(slices.Clone(marked.notes), func(note string) bool { return foundMarkPattern.MatchString(note) })
	return out, values, notes, nil
}

func errFoundKeyHeredoc(key string) error {
	return fmt.Errorf("the here-document still has <secret:%s> in place of a key, so it would write a broken file. Change only the lines you need, for example with sed, or pass the text in stdin or env, where the key is filled in", key)
}
