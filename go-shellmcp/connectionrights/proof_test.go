package connectionrights

import (
	"testing"
	"time"
)

func TestDecisionCommitsToCredentials(t *testing.T) {
	key, public := testKeys(t, "shared")
	subject, now := SubjectOf(KindOAuth, "chat"), time.Now()
	issue := func(machines []string, digests ...string) Record {
		t.Helper()
		record, err := Issue(key, subject, 1, machines, now.Add(time.Hour), digests...)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := Encode(record)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := Decode(raw)
		if err != nil || Verify(public, decoded) != nil {
			t.Fatalf("a record with a commitment does not verify: %v", err)
		}
		return decoded
	}
	plain, proven := issue([]string{"a", "b"}), issue([]string{"a", "b"}, "new", "old")
	if NeedsProof(plain) || !NeedsProof(proven) || !Proves(proven, "new") || !Proves(proven, "old") {
		t.Fatal("commitments are not what was issued")
	}
	for _, digest := range []string{"", "other", commitment("new")} {
		if Proves(proven, digest) {
			t.Errorf("%q proves the connection", digest)
		}
	}
	if !AllowsMachine(proven, "a") || AllowsMachine(proven, "c") || !AllowsMachine(issue([]string{"*"}, "new"), "c") {
		t.Fatal("a commitment changed the machines")
	}
	if !SameMachines(plain, proven) || !NamesMachines(proven, []string{"b", "a"}) || NamesMachines(proven, []string{"a"}) ||
		Grants(proven, []string{"a", "b"}, "new") || !Grants(proven, []string{"a", "b"}, "new", "old") {
		t.Fatal("wrong comparison of decisions")
	}
	if revoked := issue(nil, "new"); !Revoked(revoked) || NeedsProof(revoked) {
		t.Fatal("a revocation must stay empty")
	}
}

func TestOfferIsForOneMachineAndJob(t *testing.T) {
	key, public := testKeys(t, "shared")
	_, foreign := testKeys(t, "different")
	signature := SignOffer(key, "a", "job")
	if !VerifyOffer(public, "a", "job", signature) {
		t.Fatal("own offer refused")
	}
	if VerifyOffer(public, "b", "job", signature) || VerifyOffer(public, "a", "job2", signature) ||
		VerifyOffer(foreign, "a", "job", signature) || VerifyOffer(public, "a", "job", "") || SignOffer(nil, "a", "job") != "" {
		t.Fatal("an offer works for something else")
	}
}
