package update

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type releaseTransport func(*http.Request) (*http.Response, error)

func (f releaseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// publishedAt answers like github.com: the checksums of a published build are
// there, any other build is not found. api.github.com is out of requests.
func publishedAt(t *testing.T, asked *int, builds ...int) *http.Client {
	return &http.Client{Transport: releaseTransport(func(r *http.Request) (*http.Response, error) {
		*asked++
		status := http.StatusNotFound
		if r.URL.Hostname() != "github.com" {
			t.Errorf("the check left github.com: %s", r.URL)
		}
		if slices.ContainsFunc(builds, func(build int) bool {
			return r.URL.Path == "/owner/repo/releases/download/"+GitHubDesiredTag(build)+"/bezhands-checksums.txt"
		}) {
			status = http.StatusOK
		}
		return &http.Response{StatusCode: status, Request: r, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
}

func TestNextBuildIsTheFirstPublishedOne(t *testing.T) {
	for _, tc := range []struct {
		name               string
		published          []int
		installed, ceiling int
		want, asks         int
		refuses            bool
	}{
		{"the next number", []int{1278, 1279}, 1278, 1279, 1279, 1, false},
		{"a gap in the numbers", []int{1249, 1251, 1253}, 1249, 1253, 1251, 2, false},
		{"the hub is ahead of the releases", []int{1278}, 1278, 1279, 0, 1, false},
		{"a pin below the next release", []int{1249, 1251}, 1249, 1250, 0, 1, false},
		{"already at the ceiling", []int{1278, 1279}, 1278, 1278, 0, 0, false},
		{"no hub, a release is out", []int{1278, 1280}, 1278, 0, 1280, 2, false},
		{"no hub, nothing newer", []int{1278}, 1278, 0, 0, unledLookahead, false},
		{"a ceiling out of reach", []int{1278}, 1278, 1 << 30, 0, releaseProbeBudget, true},
		{"unknown installed build", []int{1278}, 0, 1278, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked := 0
			got, err := NextGitHubBuild(context.Background(), "owner/repo", publishedAt(t, &asked, tc.published...), tc.installed, tc.ceiling)
			if got != tc.want || (err != nil) != tc.refuses || asked != tc.asks {
				t.Fatalf("got %d %v after %d requests; want %d refuses=%v after %d", got, err, asked, tc.want, tc.refuses, tc.asks)
			}
		})
	}
}

// Anything but a clear "not found" must stop the search: passing on to a later
// number would skip a release.
func TestAnUnclearAnswerNeverSkipsARelease(t *testing.T) {
	for _, status := range []int{0, http.StatusForbidden, http.StatusTooManyRequests, http.StatusBadGateway} {
		asked := 0
		client := &http.Client{Transport: releaseTransport(func(r *http.Request) (*http.Response, error) {
			asked++
			if status == 0 {
				return nil, errors.New("no network")
			}
			return &http.Response{StatusCode: status, Request: r, Body: io.NopCloser(strings.NewReader(""))}, nil
		})}
		if got, err := NextGitHubBuild(context.Background(), "owner/repo", client, 1249, 1251); err == nil || got != 0 || asked != 1 {
			t.Fatalf("status %d: got %d %v after %d requests", status, got, err, asked)
		}
	}
}
