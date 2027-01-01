package node

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	fullUpdateInterval = 10 * time.Minute
	fullUpdateTick     = time.Minute
)

// updateJob replaces this program from outside its own process: a program
// cannot watch over its own replacement. The system only runs the job when the
// node asks, the node alone decides when that is.
type updateJob struct {
	enabled func() bool
	running func(context.Context) (busy, failed bool, err error)
	start   func(context.Context) error
	last    func() (updateCheck, error)
	// retire takes away the schedule that the system kept before 1280.
	retire func(context.Context) error
}

// updateCheck is what the update program wrote at the end of a run.
type updateCheck struct {
	At      int64  `json:"at"`
	Problem string `json:"problem"`
}

type fullUpdates struct {
	job     updateJob
	started time.Time
	retired bool
	pending bool
	mu      sync.Mutex
	report  updateCheck
}

// Report is the last check for the machine list: state, problem, time.
func (u *fullUpdates) Report() (string, string, int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	switch {
	case u.report.Problem != "":
		return "failed", u.report.Problem, u.report.At
	case u.report.At > 0:
		return "checked", "", u.report.At
	}
	return "", "", 0
}

func (u *fullUpdates) set(report updateCheck) {
	// The leader refuses a heartbeat with a longer text or with line breaks.
	report.Problem = strings.Join(strings.FieldsFunc(report.Problem, func(r rune) bool { return r <= ' ' }), " ")
	report.Problem = strings.ToValidUTF8(report.Problem[:min(len(report.Problem), 240)], "")
	u.mu.Lock()
	defer u.mu.Unlock()
	if report.Problem != "" && report.Problem != u.report.Problem {
		log.Printf("update: %s", report.Problem)
	}
	u.report = report
}

// step looks once. It starts the job when ten minutes have passed since the
// last check, whoever began that check: two nodes of one machine share a job.
func (u *fullUpdates) step(ctx context.Context, now time.Time) {
	if !u.job.enabled() {
		u.set(updateCheck{})
		return
	}
	running, failed, err := u.job.running(ctx)
	if err != nil {
		u.set(updateCheck{At: now.Unix(), Problem: "не видно, идёт ли обновление: " + err.Error()})
		return
	}
	u.pending = running
	if running {
		return
	}
	last, err := u.job.last()
	asked := !u.started.IsZero()
	switch {
	case err != nil:
		u.set(updateCheck{At: now.Unix(), Problem: "итог проверки не читается: " + err.Error()})
	case asked && last.At < u.started.Unix() && failed:
		u.set(updateCheck{At: u.started.Unix(), Problem: "запущенная проверка выпуска оборвалась, причина в журнале службы"})
	case asked && last.At < u.started.Unix():
		// It gave way to the update of another server and will be asked again.
	default:
		u.set(last)
		if asked && !u.retired && last.Problem == "" {
			if err := u.job.retire(ctx); err != nil {
				log.Printf("update: the former system schedule stays for now: %v", err)
			} else {
				u.retired = true
			}
		}
	}
	// The first check after a start does not wait: the former system schedule,
	// where there still is one, would always come first.
	age := now.Sub(time.Unix(last.At, 0))
	if asked && (now.Sub(u.started) < fullUpdateInterval || age >= 0 && age < fullUpdateInterval) {
		return
	}
	if err := u.job.start(ctx); err != nil {
		u.set(updateCheck{At: now.Unix(), Problem: "обновление не запустилось: " + err.Error()})
	}
	u.started, u.pending = now, true
}

func (u *fullUpdates) run(ctx context.Context) {
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			u.step(ctx, time.Now())
			next := fullUpdateTick
			if u.pending {
				next /= 6 // Show the result of a running check soon.
			}
			timer.Reset(next)
		}
	}
}

// startFullUpdates runs the loop where this program was installed as a Full.
func startFullUpdates(ctx context.Context) (func() (string, string, int64), func()) {
	job, ok := nativeUpdateJob()
	if !ok {
		return nil, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	updates, done := &fullUpdates{job: job}, make(chan struct{})
	go func() { defer close(done); updates.run(ctx) }()
	return updates.Report, func() { cancel(); <-done }
}

func readUpdateCheck(path string) (updateCheck, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return updateCheck{}, nil
	}
	if err != nil {
		return updateCheck{}, err
	}
	var check updateCheck
	return check, json.Unmarshal(raw, &check)
}

func updateEnabledIn(path string) bool {
	raw, err := os.ReadFile(path)
	var config struct {
		Enabled bool `json:"enabled"`
	}
	return err == nil && json.Unmarshal(raw, &config) == nil && config.Enabled
}

func systemCommand(ctx context.Context, argv ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("%s %s: %w: %.200s", argv[0], argv[1], err, text)
	}
	return text, nil
}
