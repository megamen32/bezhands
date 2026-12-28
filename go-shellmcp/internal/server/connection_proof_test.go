package server

import (
	"testing"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/connectionrights"
)

// The node outside home holds every signed decision and no key. It is assumed
// to be taken over: whatever it sends, it may act only for a connection that
// showed it a credential, and only where that connection may work.
func TestTakenOverStandbyCannotActForOthers(t *testing.T) {
	f := newRightsFixture(t)
	f.start(f.key())
	decision := func(kind, id string, version uint64, digest string, machines ...string) connectionrights.Record {
		t.Helper()
		record, err := connectionrights.Issue(f.signer, connectionrights.SubjectOf(kind, id), version, machines, time.Now().Add(time.Hour), digest)
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	hub, err := connectionrights.HubDigest("fixture token secret")
	if err != nil {
		t.Fatal(err)
	}
	came := decision(connectionrights.KindToken, "came", 1, "digest-came", "machine-a")
	absent := decision(connectionrights.KindOAuth, "absent", 1, "digest-absent", "*")
	elsewhere := decision(connectionrights.KindToken, "elsewhere", 1, "digest-elsewhere", "machine-b")
	internal := decision(connectionrights.KindHub, "internal", 1, hub, "*")
	home := func(machine, job string) string { return connectionrights.SignOffer(f.signer, machine, job) }
	otherKey, err := connectionrights.SigningKey("key of the standby itself")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id, name, code, offer, proof string
		record                       connectionrights.Record
	}{
		{"job-0001", "the connection came and showed its credential", "", "", "digest-came", came},
		{"job-0002", "home delivers without a proof", "", home("machine-a", "job-0002"), "", absent},
		{"job-0003", "home delivers its own work", "", home("machine-a", "job-0003"), "", internal},
		{"job-0004", "nothing shown", "access_proof_missing", "", "", absent},
		{"job-0005", "the credential of another connection", "access_proof_missing", "", "digest-came", absent},
		{"job-0006", "work in the name of the Hub", "access_proof_missing", "", "digest-came", internal},
		{"job-0007", "an offer of home to another machine", "access_proof_missing", home("machine-b", "job-0007"), "", absent},
		{"job-0008", "an offer of home for another job", "access_proof_missing", home("machine-a", "job-0002"), "", absent},
		{"job-0009", "an offer signed by the standby", "access_proof_missing", connectionrights.SignOffer(otherKey, "machine-a", "job-0009"), "", absent},
		{"job-0010", "a proven connection on a machine it may not use", "access_machine_denied", "", "digest-elsewhere", elsewhere},
		{"job-0011", "a revoked connection with its proof", "access_revoked", "", "digest-came", decision(connectionrights.KindToken, "came", 2, "digest-came")},
		{"job-0012", "the older grant after that", "access_revoked", "", "digest-came", came},
	} {
		for _, durable := range []bool{false, true} {
			id := c.id
			if durable {
				id = "d" + c.id
				if c.offer == home("machine-a", c.id) {
					c.offer = home("machine-a", id)
				}
			}
			code, ran := f.runWith(id, durable, c.record, map[string]any{connectionrights.OfferField: c.offer, connectionrights.ProofField: c.proof})
			if code != c.code || ran != (c.code == "") {
				t.Errorf("%s (durable %v): code=%q ran=%v, want %q", c.name, durable, code, ran, c.code)
			}
		}
	}
}
