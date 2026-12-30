package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/osuser"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/rootservice"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/shell"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/sudodoor"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/supervisor"
)

// The owner may let the Hub ask before anything runs as root here. The Hub
// asks where it queues a job, so a job from its queue is already answered.
// This side closes the ways past that queue: files are opened as the ordinary
// user of the machine, and a direct call cannot ask for root at all.

const (
	rootAsksSetting = "root_asks"
	rootDoorFile    = "root_door"
	rootDoorAsks    = "ask\n"
	// The ordinary user cannot read copies that root made, and must not: they
	// may hold the files of root.
	ordinaryCopiesDir = ".gptadmin-user"
	copiesDir         = ".gptadmin"
)

var errRootNeedsOwner = errors.New("root on this machine is given by the owner: send shell_exec with run_as_user through the Hub, it asks them and starts the command itself")

var errChildNeedsOwner = errors.New("this child server would run as root or another user, and the owner was not asked: send mcp_manage through the Hub with lowercase names in config, or name the ordinary user in config.user")

type rootDoor struct {
	asks  atomic.Bool
	ready atomic.Pointer[bool]
	// The folder with the keys of this client: closeKeys takes it away from the
	// ordinary user, canCloseKeys tells beforehand whether that will work.
	closeKeys, canCloseKeys func() error
	keysClosed              atomic.Bool
	keysProblem             atomic.Pointer[string]
	// privileged is asked once: inside a file step the thread has another user.
	privileged bool
}

func (s *Server) rootDoorPath() string {
	if s.cfg.IdentityDir == "" {
		return ""
	}
	return filepath.Join(s.cfg.IdentityDir, rootDoorFile)
}

// openRootDoor restores the last word of the Hub, so a restart without the Hub
// does not open the machine. A file that cannot be read counts as asking.
func (s *Server) openRootDoor() {
	s.root.privileged = osuser.Privileged()
	s.root.closeKeys, s.root.canCloseKeys = closeInstallFolder, canCloseInstallFolder
	path := s.rootDoorPath()
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	s.root.asks.Store(err == nil && string(data) == rootDoorAsks || err != nil && !errors.Is(err, os.ErrNotExist))
	_ = s.guardKeys()
}

// guardKeys closes the folder with the keys before anything runs as the
// ordinary user of a machine that asks. While that fails nothing runs as them,
// and every next attempt tries again.
func (s *Server) guardKeys() error {
	if !s.root.asks.Load() || !s.root.privileged || s.root.keysClosed.Load() {
		return nil
	}
	err := s.root.closeKeys()
	s.noteKeys(err)
	if err != nil {
		return fmt.Errorf("%w: %w", shell.ErrKeysOpen, err)
	}
	s.root.keysClosed.Store(true)
	return nil
}

// noteKeys writes a problem to the log once, not at every heartbeat.
func (s *Server) noteKeys(err error) {
	now := ""
	if err != nil {
		now = err.Error()
	}
	if before := s.root.keysProblem.Swap(&now); now != "" && (before == nil || *before != now) {
		log.Printf("the folder with the keys of the client cannot be closed to users: %v", err)
	}
}

// keysReady reports whether the keys are closed, or would be when the owner
// lets the Hub ask.
func (s *Server) keysReady() bool {
	if s.root.asks.Load() {
		return s.guardKeys() == nil
	}
	if !s.root.privileged {
		return true
	}
	err := s.root.canCloseKeys()
	s.noteKeys(err)
	return err == nil
}

// rootAsksIn reads the word of the Hub. A Hub that does not know the setting
// cannot ask anybody, so it leaves root as it was in that version.
func rootAsksIn(settings map[string]any) bool {
	asks, _ := settings[rootAsksSetting].(bool)
	return asks
}

func (s *Server) applyRootDoor(settings map[string]any) {
	asks := rootAsksIn(settings)
	if s.root.asks.Swap(asks) == asks {
		return
	}
	// A handle opened before the change still holds the rights of root.
	s.dropFileHandles()
	s.root.keysClosed.Store(false)
	_ = s.guardKeys()
	path := s.rootDoorPath()
	if path == "" {
		return
	}
	err := os.Remove(path)
	if asks {
		err = os.WriteFile(path, []byte(rootDoorAsks), 0o600)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("root door was not saved: %v", err)
	}
}

func (s *Server) dropFileHandles() {
	s.transfers.Lock()
	for id, t := range s.transfers.items {
		t.close()
		delete(s.transfers.items, id)
	}
	s.transfers.Unlock()
	s.streamUploadsMu.Lock()
	uploads := s.streamUploads
	s.streamUploads = nil
	s.streamUploadsMu.Unlock()
	for _, upload := range uploads {
		upload.close()
	}
}

// rootDoorReady reports whether this client can keep files away from root.
// Without that the Hub does not offer an asking mode for the machine.
func (s *Server) rootDoorReady() bool {
	if known := s.root.ready.Load(); known != nil {
		return *known
	}
	ready := s.checkRootDoor()
	s.root.ready.Store(&ready)
	return ready
}

func (s *Server) checkRootDoor() bool {
	if s.usesSSH() || s.cfg.DefaultUser == "" || s.cfg.DefaultUser == "root" {
		return false
	}
	if runtime.GOOS == "windows" {
		// Whether somebody is signed in changes; without them a command says so.
		return s.root.privileged
	}
	return !s.root.privileged || s.doAsOrdinary(func() {}) == nil
}

func (s *Server) doAsOrdinary(step func()) error {
	account, err := osuser.Lookup(s.cfg.DefaultUser)
	if err != nil {
		return err
	}
	return osuser.Do(account, step)
}

// withFileRights runs a step that touches files for a caller. The step must
// not start programs.
func (s *Server) withFileRights(step func()) error {
	if !s.root.asks.Load() || !s.root.privileged {
		step()
		return nil
	}
	if err := s.guardKeys(); err != nil {
		return err
	}
	if err := s.doAsOrdinary(step); err != nil {
		return fmt.Errorf("files are closed: the ordinary user of this machine is unavailable: %w", err)
	}
	return nil
}

func fileStep[T any](s *Server, step func() (T, error)) (out T, err error) {
	if refused := s.withFileRights(func() { out, err = step() }); refused != nil {
		return out, refused
	}
	return out, err
}

// explainFileRights tells an agent the one way to a file of root.
func (s *Server) explainFileRights(err error) error {
	if !errors.Is(err, os.ErrPermission) || !s.root.asks.Load() || !s.root.privileged {
		return err
	}
	return fmt.Errorf("%w: files here open with the rights of %s; for a file of root send shell_exec with run_as_user \"root\", the owner is asked", err, s.cfg.DefaultUser)
}

// copiesHome is the folder for backups and checkpoints.
func (s *Server) copiesHome() string {
	home, dir := strings.TrimSpace(s.cfg.DefaultHome), copiesDir
	if s.root.asks.Load() && s.root.privileged {
		dir = ordinaryCopiesDir
		if home == "" {
			osuser.Outside(func() {
				if account, err := osuser.Lookup(s.cfg.DefaultUser); err == nil {
					home = account.Home
				}
			})
		}
	}
	if home == "" {
		if u, err := user.Current(); err == nil {
			home = u.HomeDir
		}
	}
	if home == "" {
		home = "/var/lib/gptadmin"
	}
	return filepath.Join(home, dir)
}

// SudoMain handles a start under the name sudo or as the root service. Every program that embeds this
// client calls it first.
func SudoMain() bool { return sudodoor.Main() || rootservice.Main() }

// throughRootService: this client is an ordinary program, and the owner gave
// the machine a root service. Files are out of reach of root by themselves.
func (s *Server) throughRootService() bool {
	return !s.root.privileged && !s.usesSSH() && rootservice.Present()
}

// ordinaryUser is who runs a command that names nobody.
func (s *Server) ordinaryUser() string {
	if s.cfg.DefaultUser == "" && s.throughRootService() {
		return runsAs()
	}
	return s.cfg.DefaultUser
}

// sudoRule is for the word sudo inside a command.
func (s *Server) sudoRule(allowed bool) shell.SudoRule {
	switch {
	case !s.root.asks.Load():
		return ""
	case s.guardKeys() != nil:
		return shell.SudoKeysOpen
	case allowed:
		return shell.SudoAllowed
	}
	return shell.SudoClosed
}

// directRootError answers a command that did not come through the queue.
func (s *Server) directRootError(req shell.Request) error {
	target, _ := shell.TargetRunUser(req)
	if s.root.asks.Load() && (target != s.ordinaryUser() || target == "root") {
		return errRootNeedsOwner
	}
	return nil
}

// directToolNeedsOwner: a new or a switched on child server may run as root.
func (s *Server) directToolNeedsOwner(name string, args map[string]any) bool {
	return s.root.asks.Load() && name == "mcp_manage" && (args["action"] == "upsert" || args["action"] == "enable")
}

// rootAllowedKey carries the answer of the owner from a job of the Hub.
type rootAllowedKey struct{}

// childNeedsOwner looks at the server that would really start, after the config
// is read. The Hub asks by the text of the call, this is the last word.
func (s *Server) childNeedsOwner(ctx context.Context, agent supervisor.Agent) error {
	allowed, _ := ctx.Value(rootAllowedKey{}).(bool)
	if allowed || !s.root.asks.Load() || strings.TrimSpace(agent.Command) == "" {
		return nil
	}
	owner := strings.TrimSpace(agent.User)
	if owner == "" {
		owner = runsAs()
	}
	if owner == s.ordinaryUser() && owner != "root" {
		return s.guardKeys()
	}
	return errChildNeedsOwner
}

// fileTool names the tools that open files of the caller's choice.
func fileTool(name string) bool {
	switch name {
	case "file_editor", "file_transfer", "file_checkpoint", "file_backup", "system_inspect":
		return true
	}
	return false
}

// rootFacts is what the Hub shows the owner before they rely on being asked.
func (s *Server) rootFacts() (door int, owner, children string) {
	switch {
	case s.throughRootService():
		door = 2
	case s.rootDoorReady() && s.keysReady():
		door = 1
	}
	owner = runsAs()
	return door, owner, rootChildren(s.supervisor.Agents(), owner)
}

// runsAs names the user of this process. The system account of Windows and an
// elevated administrator are root by another name.
func runsAs() string {
	if osuser.Privileged() {
		return "root"
	}
	if runner, err := user.Current(); err == nil {
		return runner.Username
	}
	return "root"
}

const rootChildrenBytes = 256 // the longest text a member may mirror

// rootChildren names the child servers that keep root for themselves: whoever
// may call one has root without a question.
func rootChildren(agents []supervisor.Agent, runner string) string {
	names := make([]string, 0, len(agents))
	for _, agent := range agents {
		owner := strings.TrimSpace(agent.User)
		if owner == "" {
			owner = runner
		}
		if agent.Enabled && agent.URL == "" && agent.Command != "" && owner == "root" {
			names = append(names, agent.Ref)
		}
	}
	slices.Sort(names)
	for shown := len(names); shown > 0; shown-- {
		text := strings.Join(names[:shown], ", ")
		if hidden := len(names) - shown; hidden > 0 {
			text += fmt.Sprintf(" +%d", hidden)
		}
		if len(text) <= rootChildrenBytes {
			return text
		}
	}
	return ""
}
