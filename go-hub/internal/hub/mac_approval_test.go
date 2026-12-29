package hub

import (
	"testing"
	"time"
)

func TestMacApprovalIsAShellTool(t *testing.T) {
	for _, tool := range shellTools() {
		if tool["name"] == "macos_approval" {
			return
		}
	}
	t.Fatal("macos_approval is missing from the shell tools")
}

func TestMacApprovalCallerGate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action string
		caller macApprovalCaller
		want   bool
	}{
		{"status is open", "status", macApprovalCaller{}, true},
		{"direct full owner", "run", macApprovalCaller{full: true, owner: true}, true},
		{"not full", "run", macApprovalCaller{owner: true}, false},
		{"read only", "set_mode", macApprovalCaller{full: true, readOnly: true, owner: true}, false},
		{"file rules", "run", macApprovalCaller{full: true, filesystemACL: true, owner: true}, false},
		{"scoped profile", "run", macApprovalCaller{full: true, profile: true, owner: true}, false},
		{"not the owner", "set_mode", macApprovalCaller{full: true}, false},
	} {
		if got := macApprovalAllowed(tc.action, tc.caller); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestMacOwnerIsTheCurrentDirectOwner(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := &Server{cfg: Config{Now: func() time.Time { return now }}, managedMCP: map[string]managedMCPToken{
		"owner":    {ID: "owner", Role: "owner", AccessMode: accessModeFull, BindingRevision: 3},
		"delegate": {ID: "delegate", Role: "owner", AccessMode: accessModeFull, OwnerDelegate: "x", BindingRevision: 1},
		"profile":  {ID: "profile", Role: "owner", AccessMode: accessModeFull, ProfileID: "p", BindingRevision: 1},
	}}
	later := now.Add(time.Hour).Unix()
	for _, tc := range []struct {
		owner bindingOwner
		want  bool
	}{
		{bindingOwner{kind: "managed", id: "owner", revision: 3, expires: later}, true},
		{bindingOwner{kind: "managed", id: "owner", revision: 2, expires: later}, false},
		{bindingOwner{kind: "managed", id: "owner", revision: 3, expires: now.Unix() - 1}, false},
		{bindingOwner{kind: "managed", id: "delegate", revision: 1, expires: later}, false},
		{bindingOwner{kind: "managed", id: "profile", revision: 1, expires: later}, false},
		{bindingOwner{kind: "control"}, false},
		{bindingOwner{}, false},
	} {
		if got := s.macOwnerCurrentLocked(tc.owner); got != tc.want {
			t.Errorf("%+v: got %v, want %v", tc.owner, got, tc.want)
		}
	}
}
