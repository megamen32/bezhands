package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// ReleaseChecksums is in every published release. Its presence under a
	// build's tag is what tells the client that this build is out.
	ReleaseChecksums = "bezhands-checksums.txt"
	// How far past the installed build the next one may be numbered when no
	// Hub names a ceiling, and how many numbers one check may ask about.
	unledLookahead, releaseProbeBudget = 20, 100
)

var releaseRepository = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func releaseFileURL(base, repo string, build int, name string) string {
	if base == "" {
		base = "https://github.com/" + repo + "/releases/download"
	}
	return strings.TrimRight(base, "/") + "/" + GitHubDesiredTag(build) + "/" + name
}

// NextGitHubBuild returns the first published build after the installed one,
// not above the ceiling, or 0. It is the same policy for every OS: a ceiling,
// usually the Hub's own build, never permits skipping a published release,
// because a release is tested against its predecessor.
//
// It asks github.com for each number in turn. The release list of
// api.github.com is not an option: its 60 requests an hour are shared by all
// machines behind one address, and paging through the list used them up.
// Only a clear "not found" passes to the next number.
func NextGitHubBuild(ctx context.Context, repo string, client *http.Client, installed, ceiling int) (int, error) {
	if installed <= 0 || ceiling < 0 {
		return 0, errors.New("installed client build or requested ceiling is invalid")
	}
	if ceiling == 0 {
		ceiling = installed + unledLookahead
	}
	repo = strings.TrimSpace(repo)
	if repo == "" {
		repo = DefaultGitHubReleaseRepo
	}
	if !releaseRepository.MatchString(repo) || strings.Contains(repo, "..") {
		return 0, errors.New("invalid release repository")
	}
	if client == nil {
		client = &http.Client{}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for build := installed + 1; build <= ceiling; build++ {
		if build-installed > releaseProbeBudget {
			return 0, fmt.Errorf("no published release among the %d builds after %d", releaseProbeBudget, installed)
		}
		published, err := buildPublished(ctx, client, releaseFileURL("", repo, build, ReleaseChecksums))
		if err != nil {
			return 0, err
		}
		if published {
			return build, nil
		}
	}
	return 0, nil
}

func buildPublished(ctx context.Context, client *http.Client, url string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("User-Agent", UserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return false, fmt.Errorf("release check: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	}
	return false, errors.New("release check: HTTP " + strconv.Itoa(resp.StatusCode))
}
