package server

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/hub"
)

type successorTransport func(*http.Request) (*http.Response, error)

func (f successorTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestInstalledShellRuntimeElectsOnlyNextPublishedBuild(t *testing.T) {
	previous, previousTransport := BuildVersion, http.DefaultTransport
	BuildVersion = "1249"
	t.Cleanup(func() { BuildVersion, http.DefaultTransport = previous, previousTransport })
	t.Setenv("SHELLMCP_LATEST_BUILD", "")
	http.DefaultTransport = successorTransport(func(r *http.Request) (*http.Response, error) {
		status := http.StatusNotFound
		if r.URL.Path == "/owner/repo/releases/download/v1250/bezhands-checksums.txt" {
			status = http.StatusOK
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
	})
	build, err := resolveDesiredBuild(context.Background(), "owner/repo")
	if err != nil || build != 1250 {
		t.Fatalf("installed build 1249 should elect 1250, got %d: %v", build, err)
	}
}

func TestHubDesiredBuildCannotSkipAnInterveningRelease(t *testing.T) {
	previous, previousTransport := BuildVersion, http.DefaultTransport
	BuildVersion = "1249"
	t.Cleanup(func() { BuildVersion, http.DefaultTransport = previous, previousTransport })
	t.Setenv("SHELLMCP_SELF_REPAIR_DISABLE", "")
	t.Setenv("SHELLMCP_LEGACY_MANIFEST_UPDATE", "")
	t.Setenv("SHELLMCP_LATEST_BUILD", "1251")
	for _, route := range []string{"hub", "timer"} {
		t.Run(route, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				requested := make(chan string, 8)
				http.DefaultTransport = successorTransport(func(r *http.Request) (*http.Response, error) {
					status, body := 200, ""
					switch r.URL.Path {
					case "/owner/repo/releases/download/v1250/bezhands-checksums.txt", "/megamen32/bezhands/releases/download/v1250/bezhands-checksums.txt":
						// The catalog and manifest are reachable, but the selected
						// release has no standalone package for this platform.
						requested <- r.URL.Path
						body = strings.Repeat("a", 64) + "  unrelated-full-package.tar.gz\n"
					default:
						requested <- r.URL.Path
						status = http.StatusNotFound
					}
					return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
				})
				s := &Server{}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				repo := "owner/repo"
				if route == "timer" {
					repo = "megamen32/bezhands"
					s.startUpdateLoop(ctx)
				} else {
					s.applyHubRuntimeSettings(map[string]any{"self_repair_enabled": true, "desired_build_version": 1251, "release_repo": repo})
				}
				select {
				case got := <-requested:
					if got != "/"+repo+"/releases/download/v1250/bezhands-checksums.txt" {
						t.Errorf("%s jumped release: %s", route, got)
					}
				case <-time.After(45 * time.Second):
					t.Fatal("expected a release checksum request")
				}
				synctest.Wait()
				if s.selfRepairBusy.Load() || s.selfRepairState.Load() != "failed" {
					t.Fatal("missing selected artifact must fail safely")
				}
				// The search for the release and its installation read the same file.
				if got := <-requested; got != "/"+repo+"/releases/download/v1250/bezhands-checksums.txt" || len(requested) != 0 {
					t.Fatalf("unexpected fallback after missing selected checksum: %s and %d more", got, len(requested))
				}
				var beat hub.Beat
				s.reportUpdates(&beat)
				if beat.SelfRepairState != "failed" || beat.SelfRepairCheckedAt == 0 || !strings.Contains(beat.SelfRepairProblem, "checksum for ") {
					t.Fatalf("the hub is not told why this client stays behind: %+v", beat)
				}
			})
		})
	}
}
