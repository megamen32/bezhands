package controlstore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func operationKey(value string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(value))) }

func TestReservationKeepsOneJobPerKeyUntilItExpires(t *testing.T) {
	store, err := OpenOrderedLwwStore(filepath.Join(t.TempDir(), "control.json"), "node-44")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	store.now = func() time.Time { return now }
	key := operationKey("scoped key")
	op := Operation{Owner: "node-44", Fingerprint: operationKey("arguments"), Witness: operationKey("first row")}
	bound, retry, changed, stranger := op, op, op, op
	bound.JobID = "original-task"
	retry.Witness = operationKey("second row")
	changed.Fingerprint = operationKey("different arguments")
	stranger.Owner = "node-88"
	for _, step := range []struct {
		name, action string
		wait         time.Duration
		op           Operation
		created      bool
		job          string
		err          error
	}{
		{name: "first claim", action: "claim", op: op, created: true},
		{name: "bind", action: "bind", op: bound, job: "original-task"},
		{name: "retry finds the job", action: "claim", op: retry, job: "original-task"},
		{name: "other arguments", action: "claim", op: changed, err: ErrOperationConflict},
		{name: "another node", action: "claim", op: stranger, err: ErrOperationOwner},
		{name: "release after bind", action: "release", op: bound, err: ErrOperationOwner},
		{name: "terminal", action: "terminal", op: bound, job: "original-task"},
		{name: "retry within the term", action: "claim", wait: OperationRetention - time.Minute, op: retry, job: "original-task"},
		{name: "claim after the term", action: "claim", wait: 2 * time.Minute, op: retry, created: true},
		{name: "stale completion", action: "terminal", op: bound, err: ErrOperationOwner},
		{name: "release", action: "release", op: retry},
		{name: "claim after release", action: "claim", op: op, created: true},
	} {
		now = now.Add(step.wait)
		got, err := store.UpdateOperation(context.Background(), step.action, key, step.op)
		if !errors.Is(err, step.err) || got.Created != step.created || got.Operation.JobID != step.job {
			t.Fatalf("%s: %+v %v", step.name, got, err)
		}
	}
}
