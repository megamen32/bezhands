package hub

import (
	"slices"
	"testing"
)

func TestPlanContentReclaim(t *testing.T) {
	old := contentReclaimSource{id: "old", principal: "other", bytes: 3}
	own := contentReclaimSource{id: "own", principal: "caller", bytes: 4}
	next := contentReclaimSource{id: "next", principal: "other", bytes: 5}
	candidates := []contentReclaimSource{old, own, next}
	for _, tc := range []struct {
		name       string
		usage      contentQuota
		limits     contentQuota
		candidates []contentReclaimSource
		want       []contentReclaimSource
		wantErr    string
	}{
		{
			name:       "exact byte fit with one free slot",
			usage:      contentQuota{contentUsage{4, 1}, contentUsage{12, 3}},
			limits:     contentQuota{contentUsage{8, 2}, contentUsage{16, 4}},
			candidates: candidates,
		},
		{
			name:       "shared source pressure evicts oldest even when caller has cache",
			usage:      contentQuota{contentUsage{4, 1}, contentUsage{12, 3}},
			limits:     contentQuota{contentUsage{8, 2}, contentUsage{16, 3}},
			candidates: candidates, want: []contentReclaimSource{old},
		},
		{
			name:       "shared bytes need more than one eviction",
			usage:      contentQuota{contentUsage{4, 1}, contentUsage{12, 3}},
			limits:     contentQuota{contentUsage{8, 2}, contentUsage{12, 4}},
			candidates: candidates, want: []contentReclaimSource{old, own},
		},
		{
			name:       "both quotas apply without counting any eviction twice",
			usage:      contentQuota{contentUsage{4, 1}, contentUsage{12, 3}},
			limits:     contentQuota{contentUsage{8, 1}, contentUsage{7, 4}},
			candidates: candidates, want: []contentReclaimSource{own, old, next},
		},
		{
			name:       "foreign cache cannot pay principal quota",
			usage:      contentQuota{contentUsage{6, 2}, contentUsage{14, 4}},
			limits:     contentQuota{contentUsage{5, 3}, contentUsage{12, 4}},
			candidates: candidates, wantErr: "principal content byte limit reached",
		},
		{
			name:       "insufficient shared cache yields no evictions",
			usage:      contentQuota{contentUsage{0, 0}, contentUsage{12, 3}},
			limits:     contentQuota{contentUsage{8, 2}, contentUsage{12, 3}},
			candidates: []contentReclaimSource{old}, wantErr: "global content storage limit reached",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := planContentReclaim("caller", 4, tc.usage, tc.limits, tc.candidates)
			message := ""
			if err != nil {
				message = err.Error()
			}
			if !slices.Equal(got, tc.want) || message != tc.wantErr {
				t.Fatalf("plan = %v, %q; want %v, %q", got, message, tc.want, tc.wantErr)
			}
		})
	}
}
