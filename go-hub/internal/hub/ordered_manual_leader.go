package hub

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ManualLeader is the owner's way out when one node of an ordered mesh is all
// that is left. With three of four voters off no right can change, because
// every change asks the majority. The command makes that node the only voting
// candidate of a newly signed roster. The others stay listed as relays, so
// they read the new order when they return and never lead on the old one.

// manualLeaderSaved keeps, beside the roster, the order the command replaced.
const manualLeaderSaved = ".before-manual-leader"

// manualLeaderStep is the serial jump of a takeover: as far beyond the old
// order as a returning coordinator goes, past anything the old order renews to.
const manualLeaderStep = orderedTakeoverStep

// manualLeaderSettle is how long the command waits for the observer to judge
// the other candidates: a node that just started has not probed them yet.
const manualLeaderSettle = 30 * time.Second

// manualLeaderInstances holds one configuration directory per managed node.
var manualLeaderInstances = "/etc/gptadmin-node"

const manualLeaderWayBack = "gptadmin-node manual-leader --restore"

const manualLeaderQuestion = "\nВыполнить? Введите «да»: "

var (
	errManualLeaderAlone     = errors.New("этот узел уже единственный кандидат и ведущий")
	errManualLeaderAlive     = errors.New("другие кандидаты ещё на связи: ведущего определяет голосование, команда не нужна")
	errManualLeaderPending   = errors.New("наблюдатель ещё не решил, на связи ли эти кандидаты")
	errManualLeaderReturning = errors.New("прежний порядок уже возвращается: узел подпишет его сам, когда большинство кандидатов получит права с этого узла")
)

// FindManualLeaderConfig names the ordered.json of the node to work on, so the
// owner needs no path: --config-dir, GPTADMIN_CONFIG_DIR or the single managed
// instance of this machine.
func FindManualLeaderConfig(explicit string) (string, error) {
	for _, dir := range []string{explicit, strings.TrimSpace(os.Getenv("GPTADMIN_CONFIG_DIR"))} {
		if dir != "" {
			return filepath.Join(dir, "ordered.json"), nil
		}
	}
	found, err := filepath.Glob(filepath.Join(manualLeaderInstances, "*", "ordered.json"))
	if err != nil {
		return "", err
	}
	if len(found) == 1 {
		return found[0], nil
	}
	if len(found) == 0 {
		return "", fmt.Errorf("на этой машине нет узла с общим списком узлов (%s/*/ordered.json)", manualLeaderInstances)
	}
	var names []string
	for _, file := range found {
		names = append(names, filepath.Base(filepath.Dir(file)))
	}
	return "", fmt.Errorf("на этой машине несколько узлов (%s): укажите каталог одного через --config-dir", strings.Join(names, ", "))
}

type manualLeaderPlan struct {
	Payload  []byte
	Serial   uint64
	Leader   string   // the node that stays the only voting candidate
	Demoted  []string // candidates that keep their place without a vote
	Restored bool
}

func rosterRowID(row json.RawMessage) string {
	var node struct {
		ID string `json:"node_id"`
	}
	_ = json.Unmarshal(row, &node)
	return node.ID
}

// reissueRoster signs nothing: it rewrites the serial and validity of a
// verified payload and, when rows is not nil, its node rows. Every other
// signed field stays as the domain key holder wrote it.
func reissueRoster(base verifiedRoster, serial uint64, rows []json.RawMessage, now int64) ([]byte, error) {
	ttl := base.Expires - base.Issued
	switch {
	case base.Serial == 0 || serial <= base.Serial:
		return nil, errors.New("нельзя продолжить серию списка узлов")
	case now < base.Issued:
		return nil, fmt.Errorf("часы этого узла отстают: список подписан на %d, на узле %d; сверьте время и повторите", base.Issued, now)
	case now > math.MaxInt64-ttl:
		return nil, errors.New("нельзя продолжить срок списка узлов")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(base.payload, &fields); err != nil {
		return nil, err
	}
	fields["serial"] = orderedJSON(serial)
	fields["issued_at"] = orderedJSON(now)
	fields["expires_at"] = orderedJSON(now + ttl)
	if rows != nil {
		fields["nodes"] = orderedJSON(rows)
	}
	return json.Marshal(fields)
}

// takeoverRows leaves self the only voting candidate. Every other candidate
// keeps its row as a relay: an unlisted node could never read the new order.
func takeoverRows(r verifiedRoster, self string) ([]json.RawMessage, []string, error) {
	rows := make([]json.RawMessage, 0, len(r.Nodes))
	var demoted []string
	for _, row := range r.Nodes {
		if id := rosterRowID(row); id != self && r.members[id] {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(row, &fields); err != nil {
				return nil, nil, err
			}
			fields["roles"] = orderedJSON([]string{"relay"})
			row = orderedJSON(fields)
			demoted = append(demoted, id)
		}
		rows = append(rows, row)
	}
	return rows, demoted, nil
}

// restoreRows brings back the saved order and keeps every node that joined
// since, with the roles it holds now.
func restoreRows(current, saved verifiedRoster) []json.RawMessage {
	rows := make([]json.RawMessage, 0, len(saved.Nodes)+len(current.Nodes))
	known := make(map[string]bool, len(saved.Nodes))
	for _, row := range saved.Nodes {
		id := rosterRowID(row)
		// A revocation signed since the takeover outranks the saved order.
		if !slices.Contains(current.Revoked, id) {
			rows, known[id] = append(rows, row), true
		}
	}
	for _, row := range current.Nodes {
		if id := rosterRowID(row); !known[id] {
			rows = append(rows, row)
		}
	}
	return rows
}

// transitionRows is the first step of the way back: the saved candidates vote
// again, this node in front of them. A relay receives no rights, a voter does,
// so the rights changed here reach the others before the old order returns.
// The order returns unchanged when a candidate of the saved order was revoked
// since (restoreRows drops it).
func transitionRows(current, saved verifiedRoster, self string) ([]json.RawMessage, error) {
	rows := restoreRows(current, saved)
	for i, row := range rows {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(row, &fields); err != nil {
			return nil, err
		}
		var priority uint32
		_ = json.Unmarshal(fields["priority"], &priority)
		if rosterRowID(row) == self {
			priority = 0
		} else {
			priority++
		}
		fields["priority"] = orderedJSON(priority)
		rows[i] = orderedJSON(fields)
	}
	return rows, nil
}

func sameRows(a, b []json.RawMessage) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(orderedJSON(a[i]), orderedJSON(b[i])) {
			return false
		}
	}
	return true
}

// manualLeaderBack: the saved order is installed already, only its file may
// be left.
func manualLeaderBack(current, saved verifiedRoster) bool {
	return sameRows(restoreRows(current, saved), current.Nodes)
}

// manualLeaderReturning: the transition order stands, every candidate of the
// saved order votes again.
func manualLeaderReturning(current, saved verifiedRoster) bool {
	if len(current.members) < 2 {
		return false
	}
	for id := range saved.members {
		if !current.members[id] && !slices.Contains(current.Revoked, id) {
			return false
		}
	}
	return true
}

// planManualLeader is the whole decision: the roster to sign and what it
// changes. The saved order is the zero value when the node holds none.
func planManualLeader(current, saved verifiedRoster, self string, restore bool, now int64) (manualLeaderPlan, error) {
	var plan manualLeaderPlan
	if current.Serial == 0 {
		return plan, errors.New("список узлов не подписан в формате mesh-roster/2: сначала обновите его")
	}
	if restore {
		switch {
		case saved.Serial == 0:
			return plan, errors.New("возвращать нечего: сохранённого порядка нет, этот узел не брал ведущую роль либо прежний порядок уже возвращён")
		case saved.Domain != current.Domain:
			return plan, errors.New("сохранённый порядок принадлежит другому домену")
		case manualLeaderBack(current, saved):
			return manualLeaderPlan{Restored: true}, nil // the node signed it; only the file is left
		case manualLeaderReturning(current, saved):
			return plan, errManualLeaderReturning
		}
		rows, err := transitionRows(current, saved, self)
		if err != nil {
			return plan, err
		}
		serial := current.Serial + 1
		payload, err := reissueRoster(current, serial, rows, now)
		return manualLeaderPlan{Payload: payload, Serial: serial, Leader: self, Restored: true}, err
	}
	if !current.members[self] {
		return plan, fmt.Errorf("этот узел не кандидат в списке serial %d: ведущим может стать только кандидат", current.Serial)
	}
	if len(current.members) == 1 {
		return plan, errManualLeaderAlone
	}
	rows, demoted, err := takeoverRows(current, self)
	if err != nil {
		return plan, err
	}
	serial := current.Serial + manualLeaderStep
	payload, err := reissueRoster(current, serial, rows, now)
	return manualLeaderPlan{Payload: payload, Serial: serial, Leader: self, Demoted: demoted}, err
}

// judgedMembers sorts the other voting candidates by what the observer says:
// alive, not judged yet, or dead.
func judgedMembers(r verifiedRoster, self string, view meshRoleView) (alive, pending, dead []string) {
	for _, row := range r.Nodes {
		id := rosterRowID(row)
		if id == self || !r.members[id] {
			continue
		}
		var candidate struct{ Status string }
		status := ""
		if json.Unmarshal(view.Candidates[id], &candidate) == nil {
			status = candidate.Status
		}
		switch status {
		case "alive":
			alive = append(alive, id)
		case "dead":
			dead = append(dead, id)
		default:
			pending = append(pending, id)
		}
	}
	return alive, pending, dead
}

// manualLeaderWait decides from the observer's last view whether the takeover
// may run now: a candidate that still answers keeps the majority path.
func manualLeaderWait(published, now time.Time, r verifiedRoster, self string, view meshRoleView) error {
	if now.Sub(published) > orderedStatusFreshness {
		return fmt.Errorf("наблюдатель молчит: состояние сети не обновлялось дольше %d с, узел не следит за сетью; подождите и повторите", int(orderedStatusFreshness/time.Second))
	}
	alive, pending, _ := judgedMembers(r, self, view)
	switch {
	case len(alive) > 0:
		return fmt.Errorf("%w: %s", errManualLeaderAlive, r.names(alive))
	case len(pending) > 0:
		return fmt.Errorf("%w: %s", errManualLeaderPending, r.names(pending))
	}
	return nil
}

func rosterName(rows []json.RawMessage, id string) string {
	for _, row := range rows {
		if rosterRowID(row) == id {
			var node struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(row, &node) == nil && node.Name != "" {
				return node.Name
			}
		}
	}
	return id
}

func (r verifiedRoster) names(ids []string) string {
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = rosterName(r.Nodes, id)
	}
	return strings.Join(names, ", ")
}

// rosterOrder lists the voting candidates by priority: the first on the line
// leads.
func rosterOrder(r verifiedRoster) string {
	type member struct {
		name     string
		priority uint32
	}
	var members []member
	for _, row := range r.Nodes {
		var node struct {
			Priority uint32 `json:"priority"`
		}
		if id := rosterRowID(row); r.members[id] && json.Unmarshal(row, &node) == nil {
			members = append(members, member{rosterName(r.Nodes, id), node.Priority})
		}
	}
	slices.SortFunc(members, func(a, b member) int { return cmp.Compare(a.priority, b.priority) })
	parts := make([]string, len(members))
	for i, m := range members {
		parts[i] = fmt.Sprintf("%s (%d)", m.name, m.priority)
	}
	return strings.Join(parts, ", ")
}

// describeManualLeader is what the owner reads before agreeing.
func describeManualLeader(current, saved verifiedRoster, plan manualLeaderPlan, rosterPath, key string, away []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Список узлов serial %d.\n", current.Serial)
	if plan.Restored {
		fmt.Fprintf(&b, "Сейчас единственный кандидат и ведущий: %s.\n", rosterOrder(current))
		fmt.Fprintf(&b, "Команда вернёт кандидатов под этим узлом (serial %d): %s. Узел остаётся ведущим, и права, изменённые на нём, доходят до вернувшихся.\n", plan.Serial, plan.order())
		fmt.Fprintf(&b, "Прежний порядок — %s — узел подпишет сам, когда большинство кандидатов получит права с него; тогда сохранённый порядок %s%s удалится.\n", rosterOrder(saved), rosterPath, manualLeaderSaved)
		fmt.Fprintf(&b, "Внимание: с несколькими кандидатами право меняет большинство. Пока большинство не на связи, этот узел не меняет права.\n")
		if len(away) > 0 {
			fmt.Fprintf(&b, "Эти кандидаты сейчас не на связи: %s.\n", saved.names(away))
		}
		return b.String()
	}
	fmt.Fprintf(&b, "Сейчас кандидаты, ведущим становится первый на связи из них: %s.\n", rosterOrder(current))
	fmt.Fprintf(&b, "Команда подпишет serial %d: %s — единственный кандидат и ведущий, права меняются на нём одном.\n", plan.Serial, rosterName(current.Nodes, plan.Leader))
	fmt.Fprintf(&b, "%s остаются в списке реле без права голоса: вернувшись, они прочитают новый список и не станут вторым ведущим, но работают с теми правами, с которыми ушли.\n", current.names(plan.Demoted))
	fmt.Fprintf(&b, "Прежний порядок сохраняется в %s%s.\n", rosterPath, manualLeaderSaved)
	fmt.Fprintf(&b, "Путь назад, когда серверы вернулись: %s — только после него изменения прав на этой машине доходят до остальных.\n", manualLeaderWayBack)
	fmt.Fprintf(&b, "Ключ подписи: %s.\n", key)
	return b.String()
}

// order is the candidate order a plan signs; the first on the line leads.
func (plan manualLeaderPlan) order() string {
	r, err := decodeVerifiedRoster(plan.Payload)
	if err != nil {
		return ""
	}
	return rosterOrder(r)
}

// describeManualLeaderDone is what the owner reads after the roster changed.
func describeManualLeaderDone(next, saved verifiedRoster, plan manualLeaderPlan) string {
	if plan.Restored {
		return fmt.Sprintf("Готово: serial %d, кандидаты вернулись под этим узлом. Прежний порядок — %s — узел подпишет сам, когда большинство кандидатов получит права с него; тогда сохранённый порядок удалится, а в журнале узла появится «прежний порядок возвращён». До этого ключ подписи нужен на этой машине.\n",
			next.Serial, rosterOrder(saved))
	}
	return fmt.Sprintf("Готово: serial %d, единственный кандидат и ведущий — %s. Права меняются на этой машине; узел прочтёт новый список за несколько секунд.\nПуть назад, когда серверы вернулись: %s. До него вернувшиеся узлы не узнают об изменённых здесь правах.\n",
		next.Serial, rosterOrder(next), manualLeaderWayBack)
}

// readObserverView is the observer's last published view and its time.
func readObserverView(path string) (meshRoleView, time.Time, error) {
	info, err := os.Stat(path)
	if err != nil {
		return meshRoleView{}, time.Time{}, fmt.Errorf("наблюдатель не публикует состояние сети (%s): %w", path, err)
	}
	raw, err := os.ReadFile(path)
	var view meshRoleView
	if err != nil {
		return view, info.ModTime(), err
	}
	return view, info.ModTime(), json.Unmarshal(raw, &view)
}

// waitManualLeaderSettle gives the observer time to judge every other
// candidate before the node may take the lead over it.
func waitManualLeaderSettle(ctx context.Context, statusFile string, r verifiedRoster, self string) error {
	deadline := time.Now().Add(manualLeaderSettle)
	for {
		view, published, err := readObserverView(statusFile)
		if err == nil {
			err = manualLeaderWait(published, time.Now(), r, self, view)
		}
		if err == nil {
			return nil
		}
		if !errors.Is(err, errManualLeaderPending) || !time.Now().Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// readManualRoster verifies an installed roster file and returns it with the
// exact bytes on disk.
func readManualRoster(ctx context.Context, f rosterFiles, path string) (verifiedRoster, []byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return verifiedRoster{}, nil, err
	}
	r, err := f.verify(ctx, data)
	return r, data, err
}

// ManualLeader runs on the node itself, as root, beside its running Hub: the
// node adopts the new roster file as any signed update. ask is nil for --yes.
func ManualLeader(ctx context.Context, configFile string, restore bool, ask func(string) bool, out io.Writer) error {
	raw, err := os.ReadFile(configFile)
	if err != nil {
		return err
	}
	var cfg orderedConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("%s: %w", configFile, err)
	}
	if cfg.NodeID == "" {
		return fmt.Errorf("%s: нет node_id", configFile)
	}
	files, err := orderedRosterFiles(cfg)
	if err != nil {
		return err
	}
	current, envelope, err := readManualRoster(ctx, files, files.Path)
	if err != nil {
		return err
	}
	savedPath := files.Path + manualLeaderSaved
	saved, _, err := readManualRoster(ctx, files, savedPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("сохранённый порядок не читается (%s): %w", savedPath, err)
	}
	plan, err := planManualLeader(current, saved, cfg.NodeID, restore, time.Now().Unix())
	if err != nil {
		return err
	}
	if plan.Payload == nil {
		// The node signed the saved order and stopped before it removed the file.
		if err := os.Remove(savedPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Fprintf(out, "Прежний порядок уже возвращён: %s. Сохранённый порядок удалён.\n", rosterOrder(current))
		return nil
	}
	key := files.signingKey(current)
	if _, err := os.Stat(key); err != nil {
		return fmt.Errorf("нет ключа подписи: скопируйте %s держателя домена в %s и повторите", filepath.Base(key), key)
	}
	var away []string
	if restore {
		if view, _, err := readObserverView(cfg.StatusFile); err == nil {
			_, pending, dead := judgedMembers(saved, cfg.NodeID, view)
			away = slices.Concat(pending, dead)
		}
	} else if err := waitManualLeaderSettle(ctx, cfg.StatusFile, current, cfg.NodeID); err != nil {
		return err
	}
	fmt.Fprint(out, describeManualLeader(current, saved, plan, files.Path, key, away))
	if ask != nil && !ask(manualLeaderQuestion) {
		fmt.Fprintln(out, "Отменено: ничего не изменено.")
		return nil
	}
	orderedRosterMu.Lock()
	defer orderedRosterMu.Unlock()
	var next verifiedRoster
	err = withStateFileLock(files.Path, func() error {
		data, err := os.ReadFile(files.Path)
		if err != nil {
			return err
		}
		if !bytes.Equal(data, envelope) {
			return errors.New("список узлов изменился, пока работала команда: запустите снова и прочитайте новый план")
		}
		signed, err := files.run(ctx, plan.Payload, "sign", "--key", key)
		if err != nil {
			return fmt.Errorf("подпись списка не удалась: %w", err)
		}
		if !plan.Restored {
			// A repeated takeover never replaces the order saved first.
			if _, err := os.Stat(savedPath); errors.Is(err, os.ErrNotExist) {
				if err := writeSecretFileAtomic(savedPath, envelope); err != nil {
					return fmt.Errorf("прежний порядок не сохранён (%s): %w", savedPath, err)
				}
			}
		}
		if next, err = files.acceptLocked(ctx, signed, true, ""); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Fprint(out, describeManualLeaderDone(next, saved, plan))
	return nil
}
