package hub

import (
	"context"
	"testing"
	"time"
)

// The role moved right after this Hub had copied the view. A request that comes
// now must not wait for the next regular round.
func TestRoleChangeIsSeenAtOnce(t *testing.T) {
	mesh := &ingressMesh{coordinator: "a", roster: ingressRoster, observations: map[string]orderedObservation{"a": ingressReader, "b": ingressWriter}}
	s := ingressServer(t, mesh, "c", 7)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.mirrorOrderedStatus(ctx, time.Hour, time.Hour)
	waitForOrdered(t, func() bool { return s.ordered.mirror.look.Load() != nil })
	mesh.elect("b")
	started := time.Now()
	if got := admit(s, "/oauth/authorize").Header(); got.Get("X-GPTAdmin-Writer") != "b" {
		t.Fatalf("routed to %q, reason %q", got.Get("X-GPTAdmin-Writer"), got.Get("X-GPTAdmin-Writer-Reason"))
	}
	if took := time.Since(started); took > 500*time.Millisecond {
		t.Fatalf("the request waited %s", took)
	}
}

// An observer outside this Hub updates the copy in its own time. The request
// goes on soon after that, not at the end of an ever longer pause.
func TestRequestFollowsLateCopy(t *testing.T) {
	const late = 800 * time.Millisecond
	mesh := &ingressMesh{coordinator: "a", roster: ingressRoster, observations: map[string]orderedObservation{"a": ingressReader, "b": ingressWriter}}
	s := ingressServer(t, mesh, "c", 7)
	mesh.elect("b")
	time.AfterFunc(late, func() {
		s.ordered.mirror.hold([]byte(`{"roles":{"coordinator":{"owner_node_id":"b"}}}`), time.Now())
	})
	started := time.Now()
	if got := admit(s, "/oauth/authorize").Header().Get("X-GPTAdmin-Writer"); got != "b" {
		t.Fatalf("routed to %q", got)
	}
	if took := time.Since(started); took < late || took > late+400*time.Millisecond {
		t.Fatalf("the copy was ready after %s, the request went on after %s", late, took)
	}
}

// A coordinator that lost its disk before it confirmed its rights again, or
// that gives the role up because of the disk, still names the disk.
func TestUnconfirmedCoordinatorNamesItsDisk(t *testing.T) {
	s := coordinatorServer(t)
	s.rightsUnconfirmed.Store(true)
	if answer := s.orderedAdmission(); answer.Writable || answer.Stalled || noWriterReason(answer, answer) != "writer_not_writable" {
		t.Fatalf("a coordinator without confirmed rights: %+v", answer)
	}
	waitingSince(s, orderedStatePatience+time.Second)
	if answer := s.orderedAdmission(); answer.Writable || !answer.Stalled {
		t.Fatalf("the disk is not named: %+v", answer)
	}
}
