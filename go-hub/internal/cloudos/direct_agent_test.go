package cloudos

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDirectAgentRefusesLinkLocalAndRedirects(t *testing.T) {
	var out map[string]any
	if err := callDirectAgent(&Computer{Endpoint: "http://169.254.169.254"}, http.MethodGet, "/v1/files", nil, &out); err == nil {
		t.Fatal("link-local address was contacted")
	}
	hit := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true; w.Write([]byte(`{}`)) }))
	defer target.Close()
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer front.Close()
	if err := callDirectAgent(&Computer{Endpoint: front.URL}, http.MethodGet, "/v1/files", nil, &out); err == nil || hit {
		t.Fatalf("redirect followed: err=%v hit=%v", err, hit)
	}
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) }))
	defer ok.Close()
	if err := callDirectAgent(&Computer{Endpoint: ok.URL}, http.MethodGet, "/v1/files", nil, &out); err != nil {
		t.Fatalf("loopback agent refused: %v", err)
	}
}
