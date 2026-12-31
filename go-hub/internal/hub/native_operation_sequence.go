package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/megamen32/gptadmin/go-shellmcp/operationwire"
)

const nativeOperationSequenceField = "com.gptadmin/operationSequence"

type nativeOperationSequenceKey struct{}
type nativeOperationSequenceBinding struct {
	target            string
	machine           string
	operation         string
	admissionSelector string
	signed            nativeSignedInput
}

// This receives authenticated claims and an enrolled machine binding from the
// caller. Client metadata can supply a counter and operation ID, not a scope.
func nativeOperationSequence(meta, claims map[string]any, target, machine string) (nativeOperationSequenceBinding, error) {
	raw, present := meta[nativeOperationSequenceField]
	if !present {
		return nativeOperationSequenceBinding{}, nil
	}
	if !strings.HasPrefix(target, "shell:") || machine == "" {
		return nativeOperationSequenceBinding{}, errors.New("sequenced operations require a native ShellMCP route and verified executor")
	}
	if _, supplied := meta["com.gptadmin/operationID"]; !supplied {
		return nativeOperationSequenceBinding{}, errors.New("operationSequence requires operationID")
	}
	key, err := nativeOperationKey(meta, claims)
	if err != nil {
		return nativeOperationSequenceBinding{}, err
	}
	decimal, ok := raw.(string)
	seq, valid := operationwire.Sequence(decimal)
	if !ok || !valid {
		return nativeOperationSequenceBinding{}, errors.New("operationSequence must be canonical positive decimal text")
	}
	return nativeOperationSequenceBinding{target: target, machine: machine, admissionSelector: firstString(meta, nativeSequenceAdmissionSelectorField), operation: (operationwire.Envelope{
		Stream: nativeOperationStream(claims, target, machine), Sequence: seq, Request: sha256Hex([]byte(key)),
	}).String()}, nil
}

const (
	nativeSequencedArgumentsField = "com.gptadmin/sequencedArguments"
	nativeOperationStreamField    = "com.gptadmin/operationStream"
)

// The stream is an opaque constraint, not a credential. It binds a retry to
// the same OAuth lineage and physical executor, even after re-enrollment.
func nativeOperationStream(claims map[string]any, target, machine string) string {
	subject, client, connection := firstString(claims, "sub"), firstString(claims, "client_id"), firstString(claims, "connection_id")
	if subject == "" || client == "" || connection == "" || machine == "" {
		return ""
	}
	scope, _ := json.Marshal([]string{"operation-sequence-v1", subject, client, connection, target, machine})
	return sha256Hex(scope)
}

// Only an authorized, online native caller can discover an unbound stream.
// The discovery is informational; auth and enrollment are checked on call.
func (s *Server) nativeOperationStreamForListing(r *http.Request, target string) string {
	if !strings.HasPrefix(target, "shell:") || offlineShellMCP(r) || authorizeToolCall(r, target, "shell_exec") != nil {
		return ""
	}
	claims, _ := r.Context().Value(authClaimsContextKey{}).(map[string]any)
	s.mu.Lock()
	defer s.mu.Unlock()
	machine := s.taskMachineIdentityLocked(target)
	s.membershipMu.Lock()
	defer s.membershipMu.Unlock()
	verified := s.sequenceExecutorIdentityBothLocked(target, machine)
	if !s.sequenceAdmissionBindings.matches("", target, verified, nil) {
		return ""
	}
	return nativeOperationStream(claims, target, verified)
}

// An older Hub must see no executable arguments, even if it silently ignores
// unknown MCP metadata. The new Hub unwraps before normal authorization.
func nativeSequencedArguments(meta, outer map[string]any, shellExec bool) (map[string]any, error) {
	_, sequenced := meta[nativeOperationSequenceField]
	selector, selectorPresent := meta[nativeSequenceAdmissionSelectorField]
	wrapped, wrappedPresent := outer[nativeSequencedArgumentsField]
	bound, boundPresent := outer[nativeBoundSequencedArgumentsField]
	stream, streamPresent := outer[nativeOperationStreamField]
	if !sequenced && !wrappedPresent && !selectorPresent && !boundPresent && !streamPresent {
		return outer, nil
	}
	if selectorPresent || boundPresent {
		id, stringID := selector.(string)
		args, object := bound.(map[string]any)
		if sequenced && shellExec && !wrappedPresent && !streamPresent && len(outer) == 1 && stringID && validSequenceAdmissionSelector(id) && object && args != nil {
			return args, nil
		}
		return nil, errors.New("bound sequence requires its selector and bound arguments")
	}
	handle, streamValid := stream.(string)
	// Publish the stream alongside the argument wrapper: older sequence-aware
	// Hubs require exactly one outer argument and reject this shape.
	if args, ok := wrapped.(map[string]any); sequenced && shellExec && len(outer) == 2 && ok && args != nil && streamValid && operationwire.Digest(handle) {
		return args, nil
	}
	return nil, errors.New("sequenced native shell_exec requires an operation stream, sequencedArguments and operationSequence metadata")
}

const sequenceExecutorUnverified = "sequence_executor_unverified"

// Both locks must be held. Do not treat a public registry projection or a
// credential supplied with the command as authoritative physical enrollment.
func (s *Server) sequenceExecutorIdentityBothLocked(target, machine string) string {
	if machine == "" {
		return ""
	}
	owner, err := s.executorEnrollmentBothLocked(target)
	if err != nil {
		return ""
	}
	if owner != nil {
		if !owner.bound() || owner.State != nodeStateReady {
			return ""
		}
		if targetIdentityFromPhysical("h", owner.LocalID, owner.LocalFingerprint, "") == machine {
			return machine
		}
		return ""
	}
	pin := s.localExecutors[target]
	if pin["public_key"] != "" && targetIdentityFromPhysical("h", pin["server_id"], pin["fingerprint"], "") == machine {
		return machine
	}
	return ""
}

func sequenceExecutorRefusal() map[string]any {
	return map[string]any{"status": "failed", "error": map[string]any{"code": sequenceExecutorUnverified}, "executed": false}
}
