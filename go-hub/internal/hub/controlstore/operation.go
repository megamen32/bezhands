package controlstore

import (
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// Only routing and deduplication metadata are kept here. The owner keeps the
// original arguments, response and evidence of delivery in its local store.
type Operation struct {
	Owner       string `json:"owner"`
	Fingerprint string `json:"fingerprint"`
	Witness     string `json:"witness"` // identifies the owner's durable local reservation
	JobID       string `json:"job_id,omitempty"`
	Expires     int64  `json:"expires,omitempty"` // zero until the owner establishes a terminal outcome
}

type operationCommand struct {
	Action string `json:"action"`
	Key    string `json:"key"`
	Operation
	Now int64 `json:"now"`
}

type OperationDecision struct {
	Operation Operation
	Created   bool
}

const OperationRetention = 15 * time.Minute

var ErrOperationConflict = errors.New("request key belongs to different arguments")
var ErrOperationOwner = errors.New("operation belongs to another reservation")

func operationDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && s == strings.ToLower(s)
}

func operationLabel(label string, max int) bool {
	if label == "" || len(label) > max {
		return false
	}
	for _, b := range []byte(label) {
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '-' || b == '_' || b == '.') {
			return false
		}
	}
	return true
}

func (c operationCommand) valid() bool {
	return operationDigest(c.Key) && operationDigest(c.Fingerprint) && operationDigest(c.Witness) &&
		operationLabel(c.Owner, 256) && (c.JobID == "" || operationLabel(c.JobID, 512)) &&
		c.Now > 0 && c.Expires == 0 &&
		(c.Action == "claim" || c.Action == "bind" || c.Action == "terminal" || c.Action == "release")
}

// decide is the whole life of one reservation: claim, bind to a job, terminal
// or release. found is false when nothing is reserved.
func (c operationCommand) decide(old Operation, found bool) (OperationDecision, error) {
	if c.Action == "claim" {
		if c.JobID != "" {
			return OperationDecision{}, errors.New("new request claim carries a job ID")
		}
		if !found || old.Expires > 0 && old.Expires <= c.Now {
			return OperationDecision{Operation: c.Operation, Created: true}, nil
		}
		if old.Fingerprint != c.Fingerprint {
			return OperationDecision{}, ErrOperationConflict
		}
		return OperationDecision{Operation: old}, nil
	}
	if !found || old.Owner != c.Owner || old.Witness != c.Witness || old.Fingerprint != c.Fingerprint {
		return OperationDecision{}, ErrOperationOwner
	}
	if old.JobID != "" && old.JobID != c.JobID {
		return OperationDecision{}, ErrOperationOwner
	}
	switch c.Action {
	case "bind":
		if c.JobID == "" || old.Expires != 0 && old.JobID == "" {
			return OperationDecision{}, ErrOperationOwner
		}
		old.JobID = c.JobID
	case "terminal":
		old.JobID = c.JobID
		if old.Expires == 0 {
			old.Expires = c.Now + int64(OperationRetention/time.Second)
		}
	case "release":
		// The owning Hub has positively fenced a pre-dispatch rejection.
		if old.JobID != "" || old.Expires != 0 {
			return OperationDecision{}, ErrOperationOwner
		}
		return OperationDecision{}, nil
	default:
		return OperationDecision{}, errors.New("unknown request reservation step")
	}
	return OperationDecision{Operation: old}, nil
}
