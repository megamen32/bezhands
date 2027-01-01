package hub

import (
	"fmt"
	"sort"
)

func (s *Server) requestTTLSecondsLocked() int {
	ttl := s.hubSettingIntLocked("request_ttl_seconds")
	if ttl <= 0 {
		ttl = 10800
	}
	return ttl
}

func (s *Server) requestTTLExpiredLocked(created float64) bool {
	return created > 0 && nowFloat()-created >= float64(s.requestTTLSecondsLocked())
}

// waitingSince starts anew when the owner allows root: they have a day to
// answer, and that time is not the machine's.
func (j *shellJob) waitingSince() float64 { return max(j.CreatedAt, j.ReleasedAt) }

// minCommandWait covers a restart of the machine or a change of coordinator.
const minCommandWait = 60

// overdue is true for a command that its caller wanted at once and that has
// waited longer than it was allowed to run. A task started on purpose
// (background) has no WaitLimit and lives for request_ttl_seconds.
func (j *shellJob) overdue() bool {
	return j.Status == "queued" && j.StartedAt == 0 && !j.originalPush && j.WaitLimit > 0 && nowFloat()-j.waitingSince() >= j.WaitLimit
}

func (j *shellJob) waitsTooLong() bool { return j.notHandedOver() && j.overdue() }

func (j *shellJob) queueLimit() float64 {
	if j.notHandedOver() {
		return j.WaitLimit
	}
	return 0
}

// notHandedOver is certain: nobody can have started this command. A machine
// that was offered it starts only after the Hub has confirmed its acceptance.
func (j *shellJob) notHandedOver() bool {
	return j.Status == "queued" && j.StartedAt == 0 && !j.originalPush && j.drainOperation == ""
}

// Expiration is cancellation, not deletion or retry. The executor's existing
// durable cancel control prevents a late result from reviving an expired task.
func (s *Server) expireRequestLocked(id string) {
	shellActive := s.shellJobs[id] != nil && !taskTerminal(s.shellJobs[id].Status)
	relayActive := s.relayJobs[id] != nil && !taskTerminal(s.relayJobs[id].Status)
	if !shellActive && !relayActive {
		return
	}
	if group := s.relayJobs[id]; group != nil && group.Method == "task/group" {
		for _, child := range taskGroupChildIDs(group) {
			s.expireRequestLocked(child)
		}
	}
	if job := s.shellJobs[id]; job != nil && job.ChildTaskPollOnly && shellActive && job.StartedAt > 0 {
		job.Status, job.DoneAt = "failed", nowFloat()
		job.Error = map[string]any{"code": "child_task_outcome_unknown", "message": "Job request expired before child completion could be confirmed; do not retry"}
		s.finishTaskRecordsLocked(id, job.Status, job.Error)
		return
	}
	late := shellActive && s.shellJobs[id].overdue()
	s.cancelTaskLocked(id)
	detail := map[string]any{"code": "request_ttl_expired", "message": "Срок ожидания запроса истёк; повторное выполнение не запускалось", "ttl_seconds": s.hubSettingIntLocked("request_ttl_seconds")}
	if late {
		detail = map[string]any{"code": "waited_too_long", "message": fmt.Sprintf("not executed: the command waited for the machine longer than %.0f s; send it again if it is still needed", s.shellJobs[id].WaitLimit), "executed": false}
	}
	if j := s.shellJobs[id]; j != nil && shellActive && j.Status == "cancelled" {
		j.Error = detail
	}
	if j := s.relayJobs[id]; j != nil && relayActive && j.Status == "cancelled" {
		j.Error = detail
	}
}

func (s *Server) expireRequestsLocked() []string {
	ids := map[string]bool{}
	for id, j := range s.shellJobs {
		if j != nil && !taskTerminal(j.Status) && j.Status != taskAwaitingRoot && (s.requestTTLExpiredLocked(j.waitingSince()) || j.waitsTooLong()) && !s.taskOwnedElsewhereLocked(j.OwnerID) {
			ids[id] = true
		}
	}
	for id, j := range s.relayJobs {
		if j != nil && !taskTerminal(j.Status) && s.requestTTLExpiredLocked(j.CreatedAt) && !s.taskOwnedElsewhereLocked(j.OwnerID) {
			ids[id] = true
		}
	}
	expired := make([]string, 0, len(ids))
	for id := range ids {
		s.expireRequestLocked(id)
		expired = append(expired, id)
	}
	sort.Strings(expired)
	return expired
}

// Poll checks the same deadline immediately before dispatch, without relying
// on the maintenance ticker winning a race with a reconnecting executor.
func (s *Server) expireQueuedRequestLocked(id string, created float64) (bool, error) {
	if job := s.shellJobs[id]; !s.requestTTLExpiredLocked(created) && (job == nil || !job.waitsTooLong()) {
		return false, nil
	}
	change := s.beginTaskMutationLocked(id)
	s.expireRequestLocked(id)
	if err := change.commit(); err != nil {
		return false, err
	}
	return true, nil
}
