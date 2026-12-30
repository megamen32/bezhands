package floating

import (
	"context"
	"sync"
	"time"
)

const (
	// The exchange between Hubs carries at most a mebibyte, base64 included.
	chunkBytes = 512 << 10
	// Results wait for a leader to fetch them, or for the key to be asked again.
	keptBytes = 64 << 20
)

type RunState string

const (
	Running RunState = "running"
	Done    RunState = "done"
	Absent  RunState = "absent" // never started here, and never will be
)

// Progress is one answer about a run. Data is the part of the outcome from the
// asked offset; Total is its whole size.
type Progress struct {
	State RunState `json:"state"`
	Total int      `json:"total,omitempty"`
	Data  []byte   `json:"data,omitempty"`
}

type run struct {
	key     string
	done    chan struct{}
	cancel  context.CancelFunc
	outcome []byte
	expires time.Time // set when done
	barred  bool
}

// Runs holds the calls that this Hub sends itself, for as long as somebody may
// ask what became of them.
type Runs struct {
	mu   sync.Mutex
	runs map[string]*run
	now  func() time.Time
}

func NewRuns(now func() time.Time) *Runs { return &Runs{runs: map[string]*run{}, now: now} }

// Start runs work once per id. An id that was already asked about is barred:
// whoever asked has gone on without it. A call that never left does not hold
// its key.
func (r *Runs) Start(ctx context.Context, id, key string, work func(context.Context) (outcome []byte, left bool)) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if known := r.runs[id]; known != nil {
		return !known.barred
	}
	r.sweepLocked()
	ctx, cancel := context.WithTimeout(ctx, CallLimit)
	current := &run{key: key, done: make(chan struct{}), cancel: cancel}
	r.runs[id] = current
	go func() {
		outcome, left := work(ctx)
		cancel()
		r.mu.Lock()
		if !left {
			current.key = ""
		}
		current.outcome, current.expires = outcome, r.now().Add(Retention)
		r.mu.Unlock()
		close(current.done)
	}()
	return true
}

// Wait answers when the run ends or the context does.
func (r *Runs) Wait(ctx context.Context, id string, offset int) Progress {
	r.mu.Lock()
	current := r.runs[id]
	if current == nil {
		current = &run{barred: true, expires: r.now().Add(Blind)}
		r.runs[id] = current
	}
	barred := current.barred
	r.mu.Unlock()
	if barred {
		return Progress{State: Absent}
	}
	select {
	case <-current.done:
	case <-ctx.Done():
		return Progress{State: Running}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	total := len(current.outcome)
	offset = min(max(offset, 0), total)
	return Progress{State: Done, Total: total, Data: current.outcome[offset:min(offset+chunkBytes, total)]}
}

func (r *Runs) Cancel(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if current := r.runs[id]; current != nil && current.cancel != nil {
		current.cancel()
	}
}

// ByKey finds the run of a repeated call.
func (r *Runs) ByKey(key string) (id string, known bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, current := range r.runs {
		if key != "" && current.key == key && !current.barred && (current.expires.IsZero() || r.now().Before(current.expires)) {
			return id, true
		}
	}
	return "", false
}

func (r *Runs) sweepLocked() {
	now, kept := r.now(), 0
	for id, current := range r.runs {
		if !current.expires.IsZero() && !now.Before(current.expires) {
			delete(r.runs, id)
			continue
		}
		kept += len(current.outcome)
	}
	for kept > keptBytes {
		oldest := ""
		for id, current := range r.runs {
			if len(current.outcome) > 0 && (oldest == "" || current.expires.Before(r.runs[oldest].expires)) {
				oldest = id
			}
		}
		kept -= len(r.runs[oldest].outcome)
		delete(r.runs, oldest)
	}
}
