//go:build linux || darwin

package sudodoor

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/nodebudget"
)

const (
	requestBytes = 8 << 20
	stopWait     = 2 * time.Second
)

// Caller is the ordinary user of the command.
type Caller struct {
	Name     string
	UID, GID int
}

// Door belongs to one command.
type Door struct {
	dir      string
	caller   Caller
	listener *net.UnixListener

	mu      sync.Mutex
	stopped bool
	running map[*exec.Cmd]bool
	left    sync.WaitGroup
}

type request struct {
	Args []string `json:"args"`
	Env  []string `json:"env"`
	Cwd  string   `json:"cwd"`
}

type reply struct {
	Code  int    `json:"code"`
	Error string `json:"error,omitempty"`
}

// Open makes the folder with the name sudo. Without the owner's word (allowed
// is false) there is no socket, and sudo only tells the agent what to do.
func Open(program string, caller Caller, allowed bool) (*Door, error) {
	dir, err := os.MkdirTemp("", "bezhands-sudo-")
	if err != nil {
		return nil, err
	}
	d := &Door{dir: dir, caller: caller, running: map[*exec.Cmd]bool{}}
	fail := func(err error) (*Door, error) { d.Close(); return nil, err }
	// Others may pass through the folder and cannot list or change it.
	if err := errors.Join(os.Chmod(dir, 0o711), os.Symlink(program, filepath.Join(dir, programName))); err != nil {
		return fail(err)
	}
	if !allowed {
		return d, nil
	}
	socket := filepath.Join(dir, socketName)
	if d.listener, err = net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"}); err != nil {
		return fail(err)
	}
	if err := errors.Join(os.Chmod(socket, 0o600), os.Chown(socket, caller.UID, caller.GID)); err != nil {
		return fail(err)
	}
	go d.serve()
	return d, nil
}

// Dir is the folder to put first in PATH.
func (d *Door) Dir() string { return d.dir }

// Program is the name to start instead of sudo.
func (d *Door) Program() string { return filepath.Join(d.dir, programName) }

// Close ends the permission. A program that the command left in the
// background goes on, as it does without sudo.
func (d *Door) Close() {
	if d.listener != nil {
		_ = d.listener.Close()
	}
	_ = os.RemoveAll(d.dir)
}

// Stop ends the programs too: the command was cancelled or ran out of time.
func (d *Door) Stop() {
	d.mu.Lock()
	d.stopped = true
	running := make([]*exec.Cmd, 0, len(d.running))
	for cmd := range d.running {
		running = append(running, cmd)
	}
	d.mu.Unlock()
	for _, cmd := range running {
		stop(cmd)
	}
}

// stop asks sudo first: it passes the signal on to a program that it moved to
// a group of its own.
func stop(cmd *exec.Cmd) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	time.AfterFunc(stopWait, func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
}

// Wait returns when its last program has ended. Close first: until then new
// ones may come.
func (d *Door) Wait() { d.left.Wait() }

func (d *Door) serve() {
	for {
		conn, err := d.listener.AcceptUnix()
		if err != nil {
			return
		}
		go func() {
			defer conn.Close()
			answer := d.answer(conn)
			_ = json.NewEncoder(conn).Encode(answer)
		}()
	}
}

func (d *Door) answer(conn *net.UnixConn) reply {
	asked, streams, err := receive(conn)
	defer closeAll(streams)
	if err != nil {
		return reply{Code: 1, Error: err.Error()}
	}
	real, err := exec.LookPath(programName)
	if err != nil {
		return reply{Code: 1, Error: "sudo is not installed on this machine"}
	}
	who := []string{"SUDO_USER=" + d.caller.Name, fmt.Sprintf("SUDO_UID=%d", d.caller.UID), fmt.Sprintf("SUDO_GID=%d", d.caller.GID)}
	cmd := exec.Command(real, keepCaller(asked.Args, who)...)
	cmd.Dir, cmd.Env = asked.Cwd, rootEnvironment(asked.Env, d.dir)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = streams[0], streams[1], streams[2]
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := d.start(cmd); err != nil {
		return reply{Code: 1, Error: err.Error()}
	}
	// The command waits until nobody holds its output any more.
	closeAll(streams)
	done := make(chan struct{})
	go func() {
		// The caller sends nothing more: the end of its connection means that
		// it is gone.
		_, _ = conn.Read(make([]byte, 1))
		select {
		case <-done:
		default:
			stop(cmd)
		}
	}()
	err = cmd.Wait()
	close(done)
	d.mu.Lock()
	delete(d.running, cmd)
	d.mu.Unlock()
	d.left.Done()
	return exitReply(cmd, err)
}

func (d *Door) start(cmd *exec.Cmd) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped {
		return errors.New("the command is already stopped")
	}
	if err := nodebudget.Start(cmd); err != nil {
		return err
	}
	d.running[cmd] = true
	d.left.Add(1)
	return nil
}

func exitReply(cmd *exec.Cmd, err error) reply {
	var failed *exec.ExitError
	if err != nil && !errors.As(err, &failed) {
		return reply{Code: 1, Error: err.Error()}
	}
	if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return reply{Code: 128 + int(status.Signal())}
	}
	return reply{Code: cmd.ProcessState.ExitCode()}
}

func closeAll(files []*os.File) {
	for _, file := range files {
		_ = file.Close()
	}
}

// receive reads the length together with the three streams, then the request.
func receive(conn *net.UnixConn) (request, []*os.File, error) {
	var asked request
	size, rights := make([]byte, 4), make([]byte, unix.CmsgSpace(3*4))
	n, control, _, _, err := conn.ReadMsgUnix(size, rights)
	if err != nil {
		return asked, nil, err
	}
	var streams []*os.File
	messages, err := unix.ParseSocketControlMessage(rights[:control])
	for _, message := range messages {
		descriptors, _ := unix.ParseUnixRights(&message)
		for _, descriptor := range descriptors {
			streams = append(streams, os.NewFile(uintptr(descriptor), "stream"))
		}
	}
	if err != nil || len(streams) != 3 {
		return asked, streams, errors.New("sudo came without its streams")
	}
	if _, err := io.ReadFull(conn, size[n:]); err != nil {
		return asked, streams, err
	}
	length := binary.BigEndian.Uint32(size)
	if length > requestBytes {
		return asked, streams, errors.New("the arguments of sudo are too long")
	}
	raw := make([]byte, length)
	if _, err := io.ReadFull(conn, raw); err != nil {
		return asked, streams, err
	}
	return asked, streams, json.Unmarshal(raw, &asked)
}

// Main is the program under the name sudo. It returns false for every other
// name, and the caller goes on as usual.
func Main() bool {
	if filepath.Base(os.Args[0]) != programName {
		return false
	}
	os.Exit(run(os.Args))
	return true
}

func run(args []string) int {
	dir := ownFolder(args[0])
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: filepath.Join(dir, socketName), Net: "unix"})
	if err != nil {
		return closed(dir, args[1:])
	}
	defer conn.Close()
	answer, err := ask(conn, args[1:])
	if err != nil {
		answer = reply{Code: 1, Error: "the client of this machine did not answer: " + err.Error()}
	}
	if answer.Error != "" {
		fmt.Fprintln(os.Stderr, "sudo:", answer.Error)
	}
	return answer.Code
}

// ownFolder is where this program was found under the name sudo. The link
// leads to the client, so the path of the process does not tell.
func ownFolder(name string) string {
	if !strings.Contains(name, "/") {
		if found, err := exec.LookPath(name); err == nil {
			name = found
		}
	}
	dir, err := filepath.Abs(filepath.Dir(name))
	if err != nil {
		return filepath.Dir(name)
	}
	return dir
}

func ask(conn *net.UnixConn, args []string) (reply, error) {
	var answer reply
	cwd, _ := os.Getwd()
	raw, err := json.Marshal(request{Args: args, Env: os.Environ(), Cwd: cwd})
	if err != nil {
		return answer, err
	}
	for stream := range 3 {
		// A closed stream has nothing to hand over.
		if _, err := unix.FcntlInt(uintptr(stream), unix.F_GETFD, 0); err != nil {
			if err := openNull(stream); err != nil {
				return answer, err
			}
		}
	}
	size := binary.BigEndian.AppendUint32(nil, uint32(len(raw)))
	if _, _, err := conn.WriteMsgUnix(size, unix.UnixRights(0, 1, 2), nil); err != nil {
		return answer, err
	}
	if _, err := conn.Write(raw); err != nil {
		return answer, err
	}
	return answer, json.NewDecoder(conn).Decode(&answer)
}

func openNull(stream int) error {
	null, err := unix.Open(os.DevNull, unix.O_RDWR, 0)
	if err != nil || null == stream {
		return err
	}
	return Dup(null, stream)
}

const closedHint = `sudo: root on this machine is given by the owner, and this command did not ask for it.
sudo: write sudo in the command itself, or send it with run_as_user "root": the owner gets a question on their phone and the command starts by itself.`

// closed leaves the machine's own rules in force: what sudoers allows without a
// password still works.
func closed(dir string, args []string) int {
	if err := os.Setenv("PATH", pathWithout(os.Getenv("PATH"), dir)); err != nil {
		log.Print(err)
	}
	real, err := exec.LookPath(programName)
	if err != nil {
		fmt.Fprintln(os.Stderr, closedHint)
		return 1
	}
	cmd := exec.Command(real, append([]string{"-n"}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	if cmd.ProcessState == nil {
		fmt.Fprintln(os.Stderr, "sudo:", err)
		return 1
	}
	answer := exitReply(cmd, err)
	// Sudo itself answers 1 when it wants a password. So may the program, and
	// then the hint is one line too many.
	if answer.Code == 1 {
		fmt.Fprintln(os.Stderr, closedHint)
	}
	return answer.Code
}
