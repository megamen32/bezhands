package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/megamen32/gptadmin/go-shellmcp/operationwire"
)

// Non-native pending input is encrypted locally and excluded from replication.
const pendingShellNamespace = "queued-shell-input"

// A node-page scan visits historical result payloads while the Hub mutex is held.
// Seek the queued-status index first; the explicit kind set matches its partial
// predicate. Sorting is then bounded by pending work, not completed history.
const pendingShellRecoveryIndex = "INDEXED BY task_records_status"
const pendingShellRecoveryWhere = "kind IN ('shell','relay') AND kind='shell' AND json_extract(payload,'$.server')=? AND json_extract(payload,'$.status')='queued' AND COALESCE(json_extract(payload,'$.started_at'),0)=0 AND json_type(payload,'$.sealed_pending')='object' AND COALESCE(json_extract(payload,'$.owner_id'),'')<>? ORDER BY json_extract(payload,'$.created_at'),key LIMIT 100"

// Executor-owned history is never written here. This is only the retryable
// local delivery queue, removed at the dispatch or cancellation boundary.
func executorHistoryShell(j *shellJob) bool {
	return strings.HasSuffix(j.ID, historySuffix(j.Server))
}

func pendingExecutorShell(j *shellJob) bool {
	return j.ToolName == "shell_exec" && j.Status == "queued" && j.StartedAt == 0 && j.DoneAt == 0 && j.drainOperation == ""
}

type pendingShellInput struct {
	ClientOperation  bool                 `json:"client_operation,omitempty"`
	ClientKey        string               `json:"client_key,omitempty"`
	RequestKey       string               `json:"request_key,omitempty"`
	RootAllowed      bool                 `json:"root_allowed,omitempty"`
	RootOnce         bool                 `json:"root_once,omitempty"`
	RootActor        string               `json:"root_actor,omitempty"`
	RootChat         string               `json:"root_chat,omitempty"`
	OriginalPush     bool                 `json:"original_push,omitempty"`
	OriginalCommand  []byte               `json:"original_command,omitempty"`
	Arguments        map[string]any       `json:"arguments,omitempty"`
	Cmd              string               `json:"cmd,omitempty"`
	DisplayCmd       string               `json:"display_cmd,omitempty"`
	DisplayArguments map[string]any       `json:"display_arguments,omitempty"`
	Cwd              string               `json:"cwd,omitempty"`
	Env              map[string]any       `json:"env,omitempty"`
	SecretValues     []string             `json:"secret_values,omitempty"`
	FilesystemACL    *filesystemACLPolicy `json:"filesystem_acl,omitempty"`
}

// Only the combined Node needs a restart-safe spool for deliveries that its
// embedded executor cannot take. A standalone Hub remains a relay under
// ADR 0005, and the embedded executor keeps its own durable drain handoff.
func (s *Server) nodePendingShellLocked(job *shellJob) bool {
	_, canStage := s.nodeRuntime.(localDrainExecutor)
	embedded := canStage && s.localShellIdentityLocked("shell:"+job.Server) != nil
	return s.nodeRuntime != nil && (job.Revision > 0 || !embedded) && pendingExecutorShell(job)
}

func (s *Server) sealPendingShellInput(job *shellJob) (json.RawMessage, error) {
	if s.cfg.ConfigDir == "" || job == nil || job.Status != "queued" || job.StartedAt != 0 ||
		job.ClientOperation && !s.nodePendingShellLocked(job) {
		return nil, nil
	}
	if !operationwire.OriginalCommandSizeAllowed(job.originalCommand) {
		return nil, errors.New("queued original command exceeds transport budget")
	}
	if job.originalCommandStored != ([32]byte{}) && sha256.Sum256(job.originalCommand) != job.originalCommandStored {
		return nil, errors.New("queued original command identity conflict")
	}
	if job.pendingUnmaterialized {
		if len(job.pendingSealed) == 0 {
			return nil, errors.New("queued input is unavailable")
		}
		return append(json.RawMessage(nil), job.pendingSealed...), nil
	}

	payload := pendingShellInput{OriginalCommand: bytes.Clone(job.originalCommand), Arguments: job.Arguments, Cmd: job.Cmd, DisplayCmd: job.DisplayCmd, DisplayArguments: job.DisplayArguments, Cwd: job.Cwd, Env: job.Env, SecretValues: job.SecretValues, FilesystemACL: job.FilesystemACL}
	payload.OriginalPush = job.originalPush
	payload.RootAllowed, payload.RootOnce, payload.RootActor, payload.RootChat = job.RootAllowed, job.rootOnce, job.rootActor, job.rootChat
	if executorHistoryShell(job) {
		payload.ClientOperation, payload.ClientKey, payload.RequestKey = job.ClientOperation, job.ClientKey, job.RequestKey
	}
	plain, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(plain)
	if len(job.pendingSealed) > 0 && job.pendingDigest == digest {
		return append(json.RawMessage(nil), job.pendingSealed...), nil
	}
	sealed, err := s.sealPendingValue(pendingShellNamespace, job.ID, plain)
	if err != nil {
		return nil, err
	}
	job.pendingSealed = append(json.RawMessage(nil), sealed...)
	job.pendingDigest = digest
	if len(job.originalCommand) != 0 {
		job.originalCommandStored = sha256.Sum256(job.originalCommand)
	}
	return sealed, nil
}

// recoverPendingShellLocked claims a bounded page after proving that the
// local shared-disk owner has exited. A queued
// record was never dispatched: dispatch durably marks it running before any
// bytes are delivered. Started and uncertain records are never selected.
// Callers hold s.mu and must still persist the later dispatch before delivery.
func (s *Server) recoverPendingShellLocked(ctx context.Context, name string) error {
	if s.cfg.ConfigDir == "" {
		return nil
	}
	owner, err := s.ensureTaskOwnerLocked()
	if err != nil {
		return err
	}
	where := pendingShellRecoveryWhere
	state, err := s.readTaskRecordsSQLIndexed(where, false, pendingShellRecoveryIndex, []any{name, owner})
	if err != nil {
		return err
	}
	tasks := make([]persistedShellTask, 0, len(state.Shell))
	for _, p := range state.Shell {
		tasks = append(tasks, p)
	}
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].CreatedAt != tasks[j].CreatedAt {
			return tasks[i].CreatedAt < tasks[j].CreatedAt
		}
		return tasks[i].ID < tasks[j].ID
	})
	recovered := false
	for _, p := range tasks {
		if s.nodeRuntime == nil && strings.HasSuffix(p.ID, historySuffix(p.Server)) {
			continue // A standalone Hub must not deliver the Node's spool.
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		alive, err := s.taskOwnerAlive(p.OwnerID)
		if err != nil {
			return err
		}
		if alive {
			continue
		}
		if err := s.refreshTaskRecordsLocked(p.ID); err != nil {
			return err
		}
		job := s.shellJobs[p.ID]
		if job == nil || job.Revision != p.Revision || job.Status != "queued" || job.StartedAt != 0 || !job.pendingUnmaterialized {
			continue
		}
		plain, err := s.openPendingValue(pendingShellNamespace, p.ID, p.SealedPending)
		if err != nil {
			return fmt.Errorf("authenticate queued task input: %w", err)
		}
		decoder := json.NewDecoder(bytes.NewReader(plain))
		decoder.UseNumber()
		decoder.DisallowUnknownFields()
		var input pendingShellInput
		if err := decoder.Decode(&input); err != nil {
			return errors.New("invalid queued task input")
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			return errors.New("invalid trailing queued task input")
		}
		if !operationwire.OriginalCommandSizeAllowed(input.OriginalCommand) {
			return errors.New("queued original command exceeds transport budget")
		}
		change := s.beginTaskMutationLocked(p.ID)
		job.OwnerID = owner
		job.sequenceAdmissionSelector = p.SequenceAdmissionSelector
		job.originalPush = input.OriginalPush
		job.RootAllowed, job.rootOnce, job.rootActor, job.rootChat = input.RootAllowed, input.RootOnce, input.RootActor, input.RootChat
		if executorHistoryShell(job) {
			job.ClientOperation, job.ClientKey, job.RequestKey = input.ClientOperation, input.ClientKey, input.RequestKey
		}
		job.originalCommand = bytes.Clone(input.OriginalCommand)
		if len(job.originalCommand) != 0 {
			job.originalCommandStored = sha256.Sum256(job.originalCommand)
		}
		job.Arguments = input.Arguments
		job.Cmd = input.Cmd
		job.DisplayCmd = input.DisplayCmd
		job.DisplayArguments = input.DisplayArguments
		job.Cwd = input.Cwd
		job.Env = input.Env
		job.SecretValues = input.SecretValues
		job.FilesystemACL = input.FilesystemACL
		job.pendingSealed = append(json.RawMessage(nil), p.SealedPending...)
		job.pendingDigest = sha256.Sum256(plain)
		job.pendingUnmaterialized = false
		if err := change.commit(); err != nil {
			return err
		}
		found := false
		for _, id := range s.shellQueues[name] {
			if id == p.ID {
				found = true
				break
			}
		}
		if !found {
			s.shellQueues[name] = append(s.shellQueues[name], p.ID)
		}
		if job.originalPush {
			s.startOriginalSenderLocked(name)
		}
		recovered = true
	}
	if recovered {
		s.cond.Broadcast()
	}
	return nil
}
