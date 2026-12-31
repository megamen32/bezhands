package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// releasePage is one published release the way GitHub shows it.
type releasePage struct {
	version    int
	prerelease bool
	missing    string // one required asset left out of the release
}

// releaseServer imitates the release pages: the atom feed, each tag page and
// each expanded asset list, and serves the packages of the given versions.
func releaseServer(t *testing.T, f *fixture, pages []releasePage, packages map[int]string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/releases.atom", func(w http.ResponseWriter, r *http.Request) {
		var feed strings.Builder
		feed.WriteString(`<feed xmlns="http://www.w3.org/2005/Atom">`)
		for _, page := range pages {
			fmt.Fprintf(&feed, `<entry><id>tag:github.com,2008:Repository/1/v%d</id></entry>`, page.version)
		}
		fmt.Fprint(w, feed.String()+`</feed>`)
	})
	for _, page := range pages {
		tag := fmt.Sprintf("v%d", page.version)
		mark := ""
		if page.prerelease {
			mark = ">Pre-release<"
		}
		mux.HandleFunc("/releases/tag/"+tag, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `%s<a href="/releases/expanded_assets/%s">`, mark, tag)
		})
		mux.HandleFunc("/releases/expanded_assets/"+tag, func(w http.ResponseWriter, r *http.Request) {
			for _, name := range requiredReleaseAssets() {
				if name != page.missing {
					fmt.Fprintf(w, `<a href="/megamen32/bezhands/releases/download/%s/%s">`, tag, name)
				}
			}
		})
		if pkg := packages[page.version]; pkg != "" {
			mux.HandleFunc("/releases/download/"+tag+"/"+filepath.Base(pkg), func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, pkg) })
			mux.HandleFunc("/releases/download/"+tag+"/"+matrixName, func(w http.ResponseWriter, r *http.Request) {
				http.ServeFile(w, r, filepath.Join(filepath.Dir(pkg), matrixName))
			})
		}
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestResolveReleaseMovesOneVersionAtATimeAndSkipsBrokenReleases(t *testing.T) {
	f := newFixture(t)
	server := releaseServer(t, f, []releasePage{{version: 5, prerelease: true}, {version: 4, missing: "bezhands-setup.exe"}, {version: 3}, {version: 2}}, nil)
	for installed, want := range map[int][2]int{0: {3, 5}, 2: {3, 5}, 3: {3, 5}, 4: {3, 5}} {
		version, newest, err := resolveRelease(server.URL, installed)
		if err != nil || version != want[0] || newest != want[1] {
			t.Errorf("installed %d: v%d of %d (%v), want v%d of %d", installed, version, newest, err, want[0], want[1])
		}
	}
}

func TestFeedVersionsReadsOnlyNumberedTags(t *testing.T) {
	for _, body := range []string{"<!DOCTYPE html>", "<!ENTITY x>", "<html>", "<feed xmlns='http://www.w3.org/2005/Atom'><entry><id>tag:github.com,2008:Repository/9/v7</id></entry>"} {
		if _, err := feedVersions([]byte(body)); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
	// The published feed starts with an XML declaration and its own title, links and media tags.
	versions, err := feedVersions([]byte(`<?xml version="1.0" encoding="UTF-8"?><feed xmlns="http://www.w3.org/2005/Atom" xmlns:media="http://search.yahoo.com/mrss/"><id>tag:github.com,2008:https://github.com/megamen32/bezhands/releases</id><title>Releases</title><link type="text/html" rel="alternate" href="https://github.com/megamen32/bezhands/releases"/><entry><id>tag:github.com,2008:Repository/9/v7</id><media:thumbnail url="https://example/x.png"/></entry><entry><id>tag:github.com,2008:Repository/9/node-v1188-bf482efe9972</id></entry><entry><id>tag:github.com,2008:Repository/9/v7</id></entry></feed>`))
	if err != nil || len(versions) != 1 || versions[0] != 7 {
		t.Errorf("versions %v (%v)", versions, err)
	}
}

func TestUpdateFollowsThePublishedReleases(t *testing.T) {
	f := newFixture(t)
	server := healthServer(t)
	v2 := f.bundle("v2/"+bundleName("full"), map[string]string{"bin/gptadmin-node": "\x7fELFv2"})
	f.publish(1282, v2)
	v3 := f.bundle("v3/"+bundleName("full"), map[string]string{"bin/gptadmin-node": "\x7fELFv3"})
	f.publish(1283, v3)
	repo := releaseServer(t, f, []releasePage{{version: 1283}, {version: 1282}}, map[int]string{1282: v2, 1283: v3})
	previous := releaseRepo
	releaseRepo = repo.URL
	t.Cleanup(func() { releaseRepo = previous })
	code, out, errOut := f.bezhands("", "setup", "--silent", "--role", "full", "--hub-port", portOf(server), "--pkg-all", v2)
	f.expect(code, out, errOut, 0)
	code, out, errOut = f.bezhands("", "update")
	f.expect(code, out, errOut, 0, "обновлён: v1283")
	if f.read(filepath.Join(f.home, "bin", "gptadmin-node")) != "\x7fELFv3" {
		t.Error("the published release was not installed")
	}
	code, out, errOut = f.bezhands("", "update")
	f.expect(code, out, errOut, 0, "Уже последняя версия: v1283")
}
