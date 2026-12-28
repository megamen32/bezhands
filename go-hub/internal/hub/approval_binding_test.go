package hub

import (
	"testing"
	"time"
)

func TestApprovalConsumptionBinding(t *testing.T) {
	now := time.Unix(1000, 0)
	request := approvalRequest{ProfileID: "profile", Actor: "client", Target: "device", Tool: "shell_exec", ArgumentsDigest: "digest", Status: "approved", ExpiresAt: now.Add(time.Minute)}
	cases := []struct {
		name                                 string
		request                              approvalRequest
		profile, actor, target, tool, digest string
		now                                  time.Time
		want                                 bool
	}{
		{"matching", request, "profile", "client", "device", "shell_exec", "digest", now, true},
		{"action changed", request, "profile", "client", "device", "shell_exec", "other", now, false},
		{"requester changed", request, "profile", "other", "device", "shell_exec", "digest", now, false},
		{"target changed", request, "profile", "client", "other", "shell_exec", "digest", now, false},
		{"profile changed", request, "other", "client", "device", "shell_exec", "digest", now, false},
		{"tool changed", request, "profile", "client", "device", "other", "digest", now, false},
		{"expired", request, "profile", "client", "device", "shell_exec", "digest", now.Add(time.Minute), false},
	}
	consumed := request
	consumed.Status = "consumed"
	cases = append(cases, struct {
		name                                 string
		request                              approvalRequest
		profile, actor, target, tool, digest string
		now                                  time.Time
		want                                 bool
	}{"replay", consumed, "profile", "client", "device", "shell_exec", "digest", now, false})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := approvalMatches(c.request, c.profile, c.actor, c.target, c.tool, c.digest, c.now); got != c.want {
				t.Fatalf("got %v want %v", got, c.want)
			}
		})
	}
}
