package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLocale(t *testing.T) {
	for _, test := range []struct{ cookie, header, want string }{
		{"ru", "en", "ru"},
		{"de", "zh-CN;q=0.8, en;q=0.3", "cn"},
		{"", "uk, kk;q=0.7, en;q=0.5", "ru"},
		{"", "ru;q=0, fr", "en"},
		{"", "en;q=0.5, ru;q=0.5", "en"},
	} {
		if got := locale(test.cookie, test.header); got != test.want {
			t.Errorf("%+v: got %s", test, got)
		}
	}
}

func TestNewestStableCompleteRelease(t *testing.T) {
	var list []release
	input := `[{"tag_name":"v9","name":"Bez Hands v9","draft":false,"prerelease":false,"assets":[{"name":"required","size":1,"state":"uploaded"}]}]`
	if err := json.Unmarshal([]byte(input), &list); err != nil || len(list) != 1 || list[0].Tag != "v9" {
		t.Fatalf("release wire format: %+v, %v", list, err)
	}
	no, yes := false, true
	file := asset{Name: "required", Size: 1, State: "uploaded"}
	list = append(list,
		release{Tag: "v10", Name: "Bez Hands v10", Draft: &no, Prerelease: &no, Assets: []asset{file}},
		release{Tag: "v11", Name: "Bez Hands v11", Draft: &no, Prerelease: &no},
		release{Tag: "v12", Name: "Bez Hands v12", Draft: &no, Prerelease: &yes, Assets: []asset{file}},
		release{Tag: "v13", Name: "Other release", Draft: &no, Prerelease: &no, Assets: []asset{file}},
	)
	if got := newest(selection{}, list, []string{"required"}); got.tag != "v10" {
		t.Fatalf("selected %q", got.tag)
	}
}

func TestManifestRecords(t *testing.T) {
	hash := strings.Repeat("a", 64)
	record := fileRecord{File: "f", SHA256: hash, Bytes: 5}
	size := func(r fileRecord) int64 { return r.Bytes }
	for _, tc := range []struct {
		records []fileRecord
		assets  map[string]asset
		ok      bool
	}{
		{[]fileRecord{record}, nil, true},
		{[]fileRecord{record, record}, nil, false},
		{[]fileRecord{record}, map[string]asset{"f": {Digest: "sha256:" + hash, Size: 5}}, true},
		{[]fileRecord{record}, map[string]asset{"f": {Digest: "sha256:" + hash, Size: 6}}, false},
		{[]fileRecord{record}, map[string]asset{"f": {Digest: "sha256:" + strings.Repeat("b", 64), Size: 5}}, false},
	} {
		if got := matches(tc.records, []string{"f"}, size, tc.assets); got != tc.ok {
			t.Errorf("%+v: got %t", tc, got)
		}
	}
}
