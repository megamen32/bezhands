package hub

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"
)

// Hubs that vote update one after another. Before a Hub is stopped for its
// update it asks every other voter for its turn. A voter that agrees neither
// starts an update of its own nor agrees to another one until the first is back
// or the promise has run out. Nothing is stored: a voter that restarts and
// forgets its promise needs the agreement of the one that is down.
const (
	updateTurnPath = "/admin/api/node/update-turn"
	updateTurnKey  = "node-update-turn-v1"
	// A voter that is off, or behind the others, for so long holds nobody back.
	updateAbsentAfter = 24 * time.Hour
	updateTurnTimeout = 5 * time.Second
	// How often a Hub looks at the others: until it is back, and from then on.
	updateTurnLook   = 15 * time.Second
	updateTurnCount  = 5 * time.Minute
	updateTurnPassed = "уже пропустил вперёд другой сервер"
)

type updateRelease struct {
	Build  int    `json:"build_version"`
	Commit string `json:"git_commit"`
}

// reached says whether a Hub that runs r no longer has this update before it.
func (r updateRelease) reached(target updateRelease) bool {
	return r.Build > target.Build || r.Build == target.Build && r.Commit == target.Commit
}

type updateTurnAsk struct {
	Roster    string        `json:"roster,omitempty"`
	Writer    string        `json:"writer,omitempty"`
	Challenge string        `json:"challenge"`
	Target    updateRelease `json:"target"`
	Done      bool          `json:"done,omitempty"`
	Look      bool          `json:"look,omitempty"`
}

type updateTurnAnswer struct {
	Node      string        `json:"node"`
	Name      string        `json:"name,omitempty"`
	Challenge string        `json:"challenge"`
	Yes       bool          `json:"yes"`
	Why       string        `json:"why,omitempty"`
	Behind    bool          `json:"behind,omitempty"`
	Running   updateRelease `json:"running"`
	Absent    []string      `json:"absent,omitempty"`
	// Former is a voter of 1279: it is there, asks nobody before its own update
	// and cannot answer. REMOVE_AFTER(1280).
	Former bool `json:"-"`
}

type updateTurns struct {
	mu sync.Mutex
	// This Hub's own turn: asked for or granted until then.
	own            time.Time
	granted, yield bool
	// The turn this Hub has promised to another one.
	peer    string
	promise time.Time
	// back is set once this process follows the coordinator with equal rights and
	// its installer has said that it is through. The installer may still go back
	// to the former version, which is one more restart in the same turn.
	started        time.Time
	finished, back bool
	awaited        updateWait
	// When a voter was last there and not behind.
	seen  map[string]time.Time
	names map[string]string
}

// saw records who is there and not behind. The count starts with this process.
func (t *updateTurns) saw(self string, ids []string, answers map[string]updateTurnAnswer, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen == nil {
		t.seen = map[string]time.Time{}
	}
	for _, id := range ids {
		answer, answered := answers[id]
		if _, known := t.seen[id]; !known || id == self || answered && !answer.Behind {
			t.seen[id] = now
		}
	}
}

// arrive is asked while this process follows the coordinator. It reports whether
// the others are to be told. An installer that died, or is older than this
// question, says nothing: then the promise of the others has run out by itself.
func (t *updateTurns) arrive(now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.back || !t.finished && now.Before(t.started.Add(updateTurnTerm())) {
		return false
	}
	t.back = true
	return t.finished && !now.Before(t.own)
}

func (t *updateTurns) isBack() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.back
}

// finish is the word of the installer that it is through with this Hub. It
// reports whether this Hub is back, so that the others can be told at once.
func (t *updateTurns) finish() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.finished = true
	if !t.back { // The turn ends all the same: the others are told on arrival.
		t.own, t.granted = time.Time{}, false
	}
	return t.back
}

// updateWait is the release a coordinator lets the others take first, and since when.
type updateWait struct {
	target updateRelease
	since  time.Time
}

// next counts a new release anew and reports whether the coordinator still lets
// the others go first. That only spares the role a move, so a voter that cannot
// update at all holds the coordinator back no longer than one that is off.
func (w updateWait) next(target updateRelease, after time.Duration, now time.Time) (updateWait, bool) {
	if w.target != target {
		w = updateWait{target, now}
	}
	return w, now.Sub(w.since) < after
}

func (t *updateTurns) last(target updateRelease, after time.Duration, now time.Time) (wait bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.awaited, wait = t.awaited.next(target, after, now)
	return wait
}

func (t *updateTurns) absent(ids []string, after time.Duration, now time.Time) (gone []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, id := range ids {
		if seen, known := t.seen[id]; known && now.Sub(seen) >= after {
			gone = append(gone, id)
		}
	}
	return gone
}

// begin asks for the own turn, or renews one that is granted.
func (t *updateTurns) begin(now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.peer != "" && now.Before(t.promise) {
		return errors.New("сейчас обновляется другой сервер")
	}
	if !now.Before(t.own) {
		t.granted = false
	} else if !t.granted {
		return errors.New("этот сервер уже спрашивает разрешение")
	}
	t.own, t.yield = now.Add(updateTurnTerm()), false
	return nil
}

func (t *updateTurns) grant() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.granted = !t.yield
	return t.granted
}

func (t *updateTurns) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.own, t.granted, t.yield = time.Time{}, false, false
}

// agree promises the turn to a peer. Of two that ask at the same moment the one
// with the smaller name goes on, so they cannot refuse each other for ever.
func (t *updateTurns) agree(self, peer string, now time.Time) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case !t.back:
		return "после запуска ещё не закончил обновление или не догнал остальных"
	case now.Before(t.own) && (t.granted || self < peer):
		return "обновляется сам"
	case t.peer != "" && t.peer != peer && now.Before(t.promise):
		return updateTurnPassed
	}
	if now.Before(t.own) {
		t.yield = true
	}
	t.peer, t.promise = peer, now.Add(updateTurnTerm())
	return ""
}

func (t *updateTurns) done(peer string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.peer == peer {
		t.peer, t.promise = "", time.Time{}
	}
}

// updateTurnRefusal decides from the answers. Every voter that is there has to
// agree. One that is off or behind is left out only if all the others miss it as
// well, and only while those that agree and this Hub are a majority of the roster.
func updateTurnRefusal(self string, group orderedElectorate, leads bool, target updateRelease, answers map[string]updateTurnAnswer, gone []string, name func(string) string) string {
	missed := func(id string) bool {
		if !slices.Contains(gone, id) {
			return false
		}
		for _, answer := range answers {
			if answer.Yes && !slices.Contains(answer.Absent, id) {
				return false
			}
		}
		return true
	}
	agreed := 1
	for _, id := range group.ids {
		answer, answered := answers[id]
		switch {
		case id == self:
		case answer.Former:
			agreed++
		case (!answered || answer.Behind) && missed(id):
		case !answered:
			return name(id) + " не отвечает"
		case !answer.Yes:
			return name(id) + ": " + answer.Why
		case leads && !answer.Running.reached(target):
			return "ведущий обновляется последним, ждёт " + name(id)
		default:
			agreed++
		}
	}
	if agreed <= len(group.ids)/2 {
		return "без этого сервера не останется большинства"
	}
	return ""
}

func runningRelease() updateRelease {
	return updateRelease{Build: machineBuild(BuildVersion), Commit: GitCommit}
}

// name is what a voter calls itself. Its id says nothing to a person.
func (t *updateTurns) name(id string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if name := t.names[id]; name != "" {
		return name
	}
	return "сервер " + id[:min(8, len(id))]
}

func (t *updateTurns) named(id, name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.names == nil {
		t.names = map[string]string{}
	}
	t.names[id] = name
}

func ownDisplayName() string {
	name := os.Getenv("SHELL_NAME")
	if name == "" {
		name, _ = os.Hostname()
	}
	return name[:min(64, len(name))]
}

// beforeUpdateTurns reports whether a voter that left the question unanswered
// runs 1279 and is well. A newer one that hangs or is off does not count as one.
// REMOVE_AFTER(1280).
func (o *orderedControl) beforeUpdateTurns(ctx context.Context, id string) bool {
	raw, err := o.sendMesh(ctx, id, "ordered-admission-v1")
	var other orderedObservation
	return err == nil && json.Unmarshal(raw, &other) == nil && other.Node == id && !other.Turns
}

// askUpdateTurn sends one question to every other voter at once.
func (o *orderedControl) askUpdateTurn(ctx context.Context, ids []string, ask updateTurnAsk) map[string]updateTurnAnswer {
	ctx, cancel := context.WithTimeout(ctx, updateTurnTimeout)
	defer cancel()
	ask.Challenge = rand.Text()
	var mu sync.Mutex
	var wait sync.WaitGroup
	answers := map[string]updateTurnAnswer{}
	for _, id := range ids {
		if id == o.id {
			continue
		}
		wait.Go(func() {
			raw, err := o.sendMesh(ctx, id, map[string]any{updateTurnKey: ask})
			var answer updateTurnAnswer
			if err != nil || json.Unmarshal(raw, &answer) != nil || answer.Node != id || answer.Challenge != ask.Challenge {
				if !o.beforeUpdateTurns(ctx, id) {
					return
				}
				answer = updateTurnAnswer{Former: true}
			}
			o.turns.named(id, answer.Name)
			mu.Lock()
			defer mu.Unlock()
			answers[id] = answer
		})
	}
	wait.Wait()
	return answers
}

// takeUpdateTurn returns nil when this Hub may be stopped for its update now.
func (s *Server) takeUpdateTurn(ctx context.Context, target updateRelease) error {
	if !s.orderedVoter() {
		return nil
	}
	o, now := s.ordered, time.Now()
	if members := o.RosterState().Members; len(members) > 0 && !members[o.id] {
		return nil // it holds no vote
	}
	group, writer, reason := o.liveElection(ctx)
	if reason != "" {
		return errors.New("этот сервер сейчас не видит ведущего")
	}
	if s.stateLocks.stalled(now) {
		return errors.New("диск этого сервера не отвечает")
	}
	leadsLast := writer == o.id && o.turns.last(target, o.absentAfter(), now)
	for again := false; ; again = true {
		if err := o.turns.begin(time.Now()); err != nil {
			return err
		}
		answers := o.askUpdateTurn(ctx, group.ids, updateTurnAsk{Roster: group.fingerprint, Writer: writer, Target: target})
		o.turns.saw(o.id, group.ids, answers, time.Now())
		refusal := updateTurnRefusal(o.id, group, leadsLast, target, answers, o.turns.absent(group.ids, o.absentAfter(), time.Now()), o.turns.name)
		if refusal == "" && !o.turns.grant() {
			refusal = "одновременно с ним спросил другой сервер"
		}
		if refusal == "" {
			log.Printf("update: the other voters let this Hub go first for %s", updateTurnTerm())
			return nil
		}
		s.releaseUpdateTurn(ctx)
		// Of two that asked at once the one that gives way has now ended the
		// promise it got. Without a second question both would come back
		// together ten minutes later, again and again.
		passed := false
		for _, answer := range answers {
			passed = passed || answer.Why == updateTurnPassed
		}
		if again || !passed {
			return errors.New(refusal)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (s *Server) releaseUpdateTurn(ctx context.Context) {
	if s.orderedVoter() {
		s.ordered.turns.release()
		if group, _, _ := s.ordered.liveElection(ctx); len(group.ids) > 1 {
			s.ordered.askUpdateTurn(ctx, group.ids, updateTurnAsk{Done: true})
		}
	}
}

func (s *Server) answerUpdateTurn(peer string, ask updateTurnAsk) updateTurnAnswer {
	o, now := s.ordered, time.Now()
	answer := updateTurnAnswer{Node: o.id, Name: ownDisplayName(), Challenge: ask.Challenge, Running: runningRelease()}
	if ask.Done {
		o.turns.done(peer)
		answer.Yes = true
		return answer
	}
	ctx, cancel := context.WithTimeout(context.Background(), orderedWitnessTimeout)
	defer cancel()
	group, writer, reason := o.liveElection(ctx)
	switch {
	case reason != "" || writer != ask.Writer || group.fingerprint != ask.Roster:
		answer.Why, answer.Behind = "видит сеть иначе", true
	case !slices.Contains(group.ids, peer):
		answer.Why = "у спросившего нет голоса"
	case s.stateLocks.stalled(now):
		answer.Why, answer.Behind = "у него не отвечает диск", true
	case ask.Look:
		answer.Behind = !o.turns.isBack()
	case s.nodeDrainBlocked():
		answer.Why = "останавливается сам"
	default:
		answer.Absent = o.turns.absent(group.ids, o.absentAfter(), now)
		answer.Behind = !o.turns.isBack()
		answer.Why = o.turns.agree(o.id, peer, now)
	}
	answer.Yes = answer.Why == ""
	return answer
}

// Tests shorten the two terms.
func updateTerm(name string, term time.Duration) time.Duration {
	if set, err := time.ParseDuration(os.Getenv(name)); err == nil && set > 0 {
		return set
	}
	return term
}

// updateTurnTerm is longer than an update with its rollback may take.
func updateTurnTerm() time.Duration { return updateTerm("GPTADMIN_UPDATE_TURN_TERM", 10*time.Minute) }

func (o *orderedControl) absentAfter() time.Duration {
	return updateTerm("GPTADMIN_UPDATE_ABSENT_AFTER", updateAbsentAfter)
}

// followsCoordinator reports whether this Hub sees a majority and holds the
// same rights as the coordinator, or as a member if it leads itself.
func (s *Server) followsCoordinator(ctx context.Context, group orderedElectorate, writer string) bool {
	own := s.orderedAdmission()
	for _, id := range group.ids {
		if id == s.ordered.id || writer != s.ordered.id && id != writer {
			continue
		}
		raw, err := s.ordered.sendMesh(ctx, id, "ordered-admission-v1")
		var other orderedObservation
		if err == nil && json.Unmarshal(raw, &other) == nil && agreementRefusal(own, other) == "" {
			return true
		}
	}
	return len(group.ids) == 1
}

// followUpdateTurns keeps count of who is there and not behind, and tells the
// others once when this Hub is back. That ends the promise they gave before.
func (s *Server) followUpdateTurns(ctx context.Context) {
	o := s.ordered
	o.turns.mu.Lock()
	o.turns.started = time.Now()
	o.turns.mu.Unlock()
	for {
		if group, writer, reason := o.liveElection(ctx); reason == "" {
			answers := o.askUpdateTurn(ctx, group.ids, updateTurnAsk{Look: true, Roster: group.fingerprint, Writer: writer})
			o.turns.saw(o.id, group.ids, answers, time.Now())
			if !o.turns.isBack() && s.followsCoordinator(ctx, group, writer) && o.turns.arrive(time.Now()) {
				o.askUpdateTurn(ctx, group.ids, updateTurnAsk{Done: true})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.taskRuntimeStop:
			return
		case <-time.After(o.nextUpdateLook()):
		}
	}
}

// nextUpdateLook is short only while the others wait for this Hub. The count of
// who is off runs for a day, and a turn asks everybody again before it is taken.
func (o *orderedControl) nextUpdateLook() time.Duration {
	if o.turns.isBack() {
		return min(updateTurnCount, o.absentAfter()/5)
	}
	return updateTurnLook
}

// updateTurnHTTP is what the installer asks right before it stops this Hub, and
// what it tells the Hub that runs when it is through.
func (s *Server) updateTurnHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var request struct {
		Action string        `json:"action"`
		Target updateRelease `json:"target"`
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"detail": "POST required"})
		return
	}
	if err := readJSON(r, &request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"detail": err.Error()})
		return
	}
	switch request.Action {
	case "take":
		if err := s.takeUpdateTurn(r.Context(), request.Target); err != nil {
			writeJSON(w, http.StatusConflict, map[string]any{"detail": err.Error(), "retryable": true})
			return
		}
	case "release":
		// A Hub that has just started tells the others once it has caught up with them.
		if s.ordered != nil && s.ordered.turns.finish() {
			s.releaseUpdateTurn(r.Context())
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "action must be take or release"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
