package hub

import "testing"

func TestServesExecutorQueues(t *testing.T) {
	for _, tc := range []struct {
		name string
		hub  *Server
		want bool
	}{
		{"hub outside a mesh", &Server{}, true},
		{"reader outside a mesh", &Server{cfg: Config{AuthMode: "reader"}}, false},
	} {
		if got := tc.hub.servesExecutorQueues(); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
