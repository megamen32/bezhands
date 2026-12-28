package hub

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

// Keys that nobody saved as a secret, recognised by their shape: sk-…, ghp_…,
// a private key. This file is pure. The list follows git-private2public and is
// plain JSON with expressions that JavaScript and Python read too, so that the
// hooks of other programs can use the same one.

//go:embed found_key_shapes.json
var foundKeyShapesJSON []byte

type foundKeyShape struct {
	Kind   string `json:"kind"`
	Anchor string `json:"anchor"` // text without which the expression cannot match
	RE     string `json:"re"`     // the key is group 1, or the whole match
	re     *regexp.Regexp
}

var foundKeyShapes = mustFoundKeyShapes(foundKeyShapesJSON)

func mustFoundKeyShapes(raw []byte) []foundKeyShape {
	var shapes []foundKeyShape
	if err := json.Unmarshal(raw, &shapes); err != nil {
		panic(err)
	}
	for i := range shapes {
		shapes[i].re = regexp.MustCompile(shapes[i].RE)
	}
	return shapes
}

// foundMarkPattern matches the mark of a found key. Its last part is random,
// so text from a web page cannot name a key it has not been shown.
var foundMarkPattern = regexp.MustCompile(`<secret:(found-[a-z-]+-[0-9a-f]{10})>`)

func isFoundKeyName(key string) bool { return foundMarkPattern.MatchString(secretMarkText(key)) }

// hideFoundKeys replaces every key in text with what mark returns for it. An
// empty answer leaves the key as it is.
func hideFoundKeys(text string, mark func(kind, value string) string) string {
	for _, shape := range foundKeyShapes {
		if !strings.Contains(text, shape.Anchor) {
			continue
		}
		var out strings.Builder
		at := 0
		for _, m := range shape.re.FindAllStringSubmatchIndex(text, -1) {
			from, to := m[len(m)-2], m[len(m)-1]
			if !keyStartsAt(text, m[0]) || !keyEndsAt(text, to) || !looksLikeRealKey(shape.Kind, text[from:to]) {
				continue
			}
			replacement := mark(shape.Kind, plainKeyValue(text[from:to]))
			if replacement == "" {
				continue
			}
			out.WriteString(text[at:from])
			out.WriteString(replacement)
			at = to
		}
		if at > 0 {
			out.WriteString(text[at:])
			text = out.String()
		}
	}
	return text
}

func keyByte(b byte) bool { return isAlnumByte(b) || b == '_' || b == '-' }

// keyStartsAt refuses a match inside a longer word, such as "disk-…". A letter
// after a backslash belongs to an escape such as \n in text that holds JSON.
func keyStartsAt(text string, i int) bool {
	if i == 0 || !keyByte(text[i-1]) {
		return true
	}
	return i > 1 && text[i-2] == '\\' && strings.IndexByte("nrt", text[i-1]) >= 0
}

func keyEndsAt(text string, i int) bool { return i == len(text) || !keyByte(text[i]) }

// sampleKeyWords are parts of keys in documentation and tests.
var sampleKeyWords = []string{"example", "xxxx", "0123456789", "1234567890", "abcdefgh", "your", "dummy", "fake", "placeholder", "redacted", "synthetic"}

// looksLikeRealKey keeps words, identifiers and sample keys visible: a random
// key has letters, digits and many different characters.
func looksLikeRealKey(kind, value string) bool {
	low := strings.ToLower(value)
	for _, word := range sampleKeyWords {
		if strings.Contains(low, word) {
			return false
		}
	}
	seen := map[rune]bool{}
	letter, digit := false, false
	for _, r := range value {
		seen[r] = true
		letter = letter || unicode.IsLetter(r)
		digit = digit || unicode.IsDigit(r)
	}
	if kind == "private-key" {
		return len(seen) > 30
	}
	return letter && digit && len(seen) >= 10
}

// plainKeyValue gives a private key its line ends back when it stood in JSON.
func plainKeyValue(value string) string {
	if strings.ContainsAny(value, "\n") || !strings.Contains(value, `\n`) {
		return value
	}
	return escapedLineEnd.ReplaceAllString(value, "\n")
}

var escapedLineEnd = regexp.MustCompile(`(?:\\+r)?\\+n`)

// hasFoundKeyAnchor is the cheap test that spares most output a second reading.
func hasFoundKeyAnchor(data string) bool {
	for _, shape := range foundKeyShapes {
		if strings.Contains(data, shape.Anchor) && shape.re.MatchString(data) {
			return true
		}
	}
	return false
}

// fillFoundMarks puts the keys back into text in place of their marks. It
// returns the values it used, and the first mark that lookup does not know.
func fillFoundMarks(text string, lookup func(name string) (string, bool)) (filled string, values []string, unknown string) {
	filled = foundMarkPattern.ReplaceAllStringFunc(text, func(mark string) string {
		name := foundMarkPattern.FindStringSubmatch(mark)[1]
		value, ok := lookup(name)
		if !ok {
			if unknown == "" {
				unknown = name
			}
			return mark
		}
		values = append(values, value)
		return value
	})
	return filled, values, unknown
}

// mapStrings returns a copy of a decoded JSON value with every text replaced.
func mapStrings(value any, change func(string) string) any {
	switch x := value.(type) {
	case string:
		return change(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = mapStrings(item, change)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for key, item := range x {
			out[key] = mapStrings(item, change)
		}
		return out
	}
	return value
}

// filePathNames are the arguments by which tools name the file they work on.
var filePathNames = []string{"path", "file_path", "filepath", "file", "filename", "notebook_path"}

// mapFileStrings changes only the text that goes with a file path. Anywhere
// else a mark may be a word in a letter or a comment, which must not become
// the key.
func mapFileStrings(value any, change func(string) string) any {
	switch x := value.(type) {
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = mapFileStrings(item, change)
		}
		return out
	case map[string]any:
		for _, name := range filePathNames {
			if path, _ := x[name].(string); path != "" {
				return mapStrings(x, change)
			}
		}
		out := make(map[string]any, len(x))
		for key, item := range x {
			out[key] = mapFileStrings(item, change)
		}
		return out
	}
	return value
}

// foundMarkNotes tells the caller which marks a tool gets as text, and how to
// send the key instead.
func foundMarkNotes(args any) []string {
	var notes []string
	mapStrings(args, func(text string) string {
		for _, mark := range foundMarkPattern.FindAllString(text, -1) {
			notes = append(notes, mark+" stayed text: a tool gets the key only when the mark is the whole argument, or in an argument beside a file path. In a command it works anywhere, for example in a header of curl.")
		}
		return text
	})
	return dedupeStrings(notes)
}
