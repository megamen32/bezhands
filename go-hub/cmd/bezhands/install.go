package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// installRole replaces the program files of the role, writes env and units,
// starts the service and proves it works; on any failure the previous state
// is restored. It is the one pipeline behind setup and update.
func installRole(l layout, env map[string]string, o *setupOptions, stdout io.Writer) error {
	pkg := o.pkgHub
	edition := "full"
	if o.role == "executor" {
		pkg, edition = o.pkgShellmcp, "client"
	}
	if pkg == "" {
		pkg = o.pkgAll
	}
	installed := readBuildMarker(l.buildMarker()).BuildVersion
	if pkg == "" {
		version, newest, err := resolveRelease(releaseRepo, installed)
		if err != nil {
			return err
		}
		if newest > version {
			fmt.Fprintf(stdout, "Ставлю v%d: версии обновляются по одной. Затем повторите команду, последняя версия v%d.\n", version, newest)
		}
		pkg = fmt.Sprintf("%s/releases/download/v%d/%s", releaseRepo, version, bundleName(edition))
	}
	created := l.missingDirs()
	if err := os.MkdirAll(l.home, 0o755); err != nil {
		return err
	}
	// The work directory lives next to the installation: the package is
	// renamed into place, which works on one filesystem only, and /tmp may
	// be a small tmpfs.
	work, err := os.MkdirTemp(l.home, ".bezhands-setup-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	// refuse leaves no trace of an attempt that stopped before changing anything.
	refuse := func(err error) error {
		os.RemoveAll(work)
		for i := len(created) - 1; i >= 0; i-- {
			os.Remove(created[i])
		}
		return err
	}
	matrix, err := verifiedPackage(pkg, filepath.Join(work, "package.tar.gz"), edition)
	if err != nil {
		return refuse(err)
	}
	unpacked := filepath.Join(work, "unpacked")
	if err := extractTar(filepath.Join(work, "package.tar.gz"), unpacked); err != nil {
		return refuse(err)
	}
	main := "gptadmin-node"
	if o.role == "executor" {
		main = "shellmcp"
	}
	for _, name := range []string{main, "bezhands"} {
		if !isELF(filepath.Join(unpacked, "bin", name)) {
			return refuse(fmt.Errorf("the %s package has no native bin/%s for this platform", edition, name))
		}
	}
	roleEnv := buildEnv(l, env, o)
	before, err := l.takeSnapshot()
	if err != nil {
		return err
	}
	unit := roleUnit(o.role)
	startedRole, armedTimer := false, false
	err = l.quiesceForInstall(unit, autoUpdateEnabled(roleEnv))
	if err == nil {
		err = l.placeFiles(unpacked)
	}
	if err == nil {
		err = writeEnv(l.envFile(), roleEnv)
	}
	if err == nil {
		err = l.writeUnits(o.role, roleEnv)
	}
	if err == nil {
		err = l.systemctlRun("daemon-reload")
	}
	if err == nil {
		startedRole = true // restart may launch a process even when health fails.
		err = l.startAndProve(o.role, roleEnv)
	}
	if err == nil && autoUpdateEnabled(roleEnv) {
		armedTimer = true
		err = l.systemctlRun("enable", "--now", timerUnit)
	}
	if err == nil {
		marker, _ := json.Marshal(installedBuild{BuildVersion: matrix.BuildVersion, GitCommit: matrix.GitCommit, PackageURL: pkg})
		err = writeFileAtomic(l.buildMarker(), marker, 0o644)
	}
	if err != nil {
		if rollbackErr := l.rollback(before, unit, startedRole, armedTimer); rollbackErr != nil {
			return fmt.Errorf("%w; rollback failed (copy retained at %s): %v", err, before.backup, rollbackErr)
		}
		return fmt.Errorf("%w\nОткатено к прежнему состоянию. Устраните причину и повторите: bezhands setup", err)
	}
	before.release()
	for key, value := range roleEnv {
		env[key] = value
	}
	return nil
}

// verifiedPackage downloads a role bundle and checks it against the matrix
// the release published next to it.
func verifiedPackage(pkg, dest, edition string) (releaseMatrix, error) {
	matrix, err := releaseMatrixFor(pkg)
	if err != nil {
		return matrix, err
	}
	name := artifactName(pkg)
	if name == "" {
		name = bundleName(edition)
	}
	published, err := matrix.artifactFor(name)
	if err != nil {
		return matrix, err
	}
	if err := fetch(pkg, dest, 1<<30, packageClient); err != nil {
		return matrix, err
	}
	return matrix, verifyFile(dest, published)
}

func (l layout) stopUnit(unit string) error {
	if _, err := os.Stat(filepath.Join(l.unitDir(), unit)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return l.systemctlRun("stop", unit)
}

// Stop old timer dispatch before replacing programs, but not the oneshot
// update service itself: this command may be running inside it.
func (l layout) quiesceForInstall(unit string, keepTimer bool) error {
	for _, current := range []string{timerUnit, unit} {
		legacy, err := l.legacyUnitFile(current)
		if err != nil {
			return err
		}
		if legacy {
			old := legacyServiceNames[current]
			if err := l.systemctlRun("stop", old); err != nil {
				return err
			}
			if err := l.systemctlRun("disable", old); err != nil {
				return err
			}
		}
		if err := l.stopUnit(current); err != nil {
			return err
		}
		if current == timerUnit && !keepTimer && l.unitEnabled(current) {
			if err := l.systemctlRun("disable", current); err != nil {
				return err
			}
		}
	}
	return nil
}

// placeFiles swaps the package directories into place (a running program
// keeps its old inode) and installs the CLI.
func (l layout) placeFiles(unpacked string) error {
	for _, name := range payloadDirs {
		if err := swapDir(filepath.Join(unpacked, name), filepath.Join(l.home, name)); err != nil {
			return err
		}
	}
	return installFile(filepath.Join(l.binDir(), "bezhands"), l.cliPath)
}

// payloadDirs are the directories of a bundle that replace those of the
// installation whole: program files, public payload and the Python CLI.
var payloadDirs = []string{"bin", "public", "cli"}

// swapDir moves a package directory into place over the previous one; the
// previous one is renamed aside first so the swap stays atomic.
func swapDir(source, target string) error {
	if _, err := os.Stat(source); err != nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	old := ""
	if _, err := os.Lstat(target); err == nil {
		old = target + ".previous"
		os.RemoveAll(old)
		if err := os.Rename(target, old); err != nil {
			return err
		}
	}
	if err := os.Rename(source, target); err != nil {
		os.Rename(old, target)
		return fmt.Errorf("cannot place %s: %w", target, err)
	}
	os.RemoveAll(old)
	return nil
}

func installFile(source, target string) error {
	if same, _ := sameFile(source, target); same {
		return nil
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".*.new")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	_, err = io.Copy(out, in)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Chmod(out.Name(), info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(out.Name(), target)
}

// sameFile keeps an installed file that is already the package's own file.
func sameFile(a, b string) (bool, error) {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return false, nil
	}
	return os.SameFile(infoA, infoB), nil
}

// startAndProve starts the role and waits until it answers.
func (l layout) startAndProve(role string, env map[string]string) error {
	unit := roleUnit(role)
	if err := l.enableStart(unit); err != nil {
		return err
	}
	if role == "node" {
		return waitHubHealth(env["HUB_PORT"], healthTimeout())
	}
	for deadline := time.Now().Add(healthTimeout()); ; time.Sleep(time.Second) {
		switch state := l.unitActive(unit); state {
		case "active":
			return nil
		case "failed":
			return fmt.Errorf("%s failed to start; see journalctl -u %s", unit, unit)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not become active; see journalctl -u %s", unit, unit)
		}
	}
}

// snapshot is the state before an installation attempt, kept for rollback.
// Files and directories are copied aside so the live tree never has a gap.
type snapshot struct {
	backup  string
	copies  map[string]string // live directory -> copy
	files   map[string]snapshotFile
	active  []string
	enabled []string
}

type snapshotFile struct {
	data []byte
	mode os.FileMode
	link string
}

var snapshotUnits = []string{hubUnit, shellmcpUnit, updateUnit, scheduled, timerUnit}

func (l layout) unitEnabled(unit string) bool {
	out, _ := l.systemctl("is-enabled", unit).Output()
	return string(out) == "enabled\n"
}

func (l layout) takeSnapshot() (*snapshot, error) {
	if err := os.MkdirAll(l.home, 0o755); err != nil {
		return nil, err
	}
	s := &snapshot{copies: map[string]string{}, files: map[string]snapshotFile{}}
	backup, err := os.MkdirTemp(l.home, ".bezhands-rollback-*")
	if err != nil {
		return nil, errors.New("cannot prepare the rollback copy")
	}
	s.backup = backup
	for _, name := range payloadDirs {
		live := filepath.Join(l.home, name)
		if _, err := os.Lstat(live); err != nil {
			continue
		}
		if err := copyTree(live, filepath.Join(s.backup, name)); err != nil {
			s.release()
			return nil, err
		}
		s.copies[live] = filepath.Join(s.backup, name)
	}
	save := func(path string) error {
		if err := s.remember(path); err != nil {
			s.release()
			return err
		}
		return nil
	}
	for _, path := range []string{l.envFile(), l.buildMarker(), l.cliPath} {
		if err := save(path); err != nil {
			return nil, err
		}
	}
	// Collect roles before timers so restoration starts the old timer last.
	for _, current := range snapshotUnits {
		for _, name := range []string{current, legacyServiceNames[current]} {
			live := filepath.Join(l.unitDir(), name)
			if err := save(live); err != nil {
				return nil, err
			}
			file := s.files[live]
			if !file.mode.IsRegular() || file.data == nil {
				continue
			}
			if current != timerUnit && current != hubUnit && current != shellmcpUnit {
				continue // do not start an update oneshot after an install failure
			}
			if l.unitActive(name) == "active" {
				s.active = append(s.active, name)
			}
			if l.unitEnabled(name) {
				s.enabled = append(s.enabled, name)
			}
		}
	}
	return s, nil
}

func (s *snapshot) remember(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		s.files[path] = snapshotFile{}
		return nil
	}
	if err != nil {
		return err
	}
	f := snapshotFile{mode: info.Mode()}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		f.link, err = os.Readlink(path)
	case info.Mode().IsRegular():
		f.data, err = os.ReadFile(path)
	default:
		err = fmt.Errorf("cannot back up %s: not a regular file or symlink", path)
	}
	s.files[path] = f
	return err
}

func (s *snapshot) release() { os.RemoveAll(s.backup) }

func copyTree(source, target string) error {
	return filepath.Walk(source, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(source, path)
		dest := filepath.Join(target, rel)
		if info.IsDir() {
			return os.MkdirAll(dest, 0o755)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		return installFile(path, dest)
	})
}

// Do not return old state to a still-running candidate. If stopping it fails,
// fail closed and retain the rollback copy instead of starting another writer.
func (l layout) rollback(s *snapshot, unit string, startedRole, armedTimer bool) error {
	stopCandidate := func(name string) error {
		if err := l.systemctlRun("stop", name); err != nil {
			return err
		}
		return l.systemctlRun("disable", name)
	}
	if armedTimer {
		if err := stopCandidate(timerUnit); err != nil {
			return err
		}
	}
	if startedRole {
		if err := stopCandidate(unit); err != nil {
			return err
		}
	}
	for _, name := range payloadDirs {
		live := filepath.Join(l.home, name)
		if err := os.RemoveAll(live); err != nil {
			return err
		}
		if copy, ok := s.copies[live]; ok {
			if err := copyTree(copy, live); err != nil {
				return err
			}
		}
	}
	for path, previous := range s.files {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		switch {
		case previous.link != "":
			if err := os.Symlink(previous.link, path); err != nil {
				return err
			}
		case previous.mode != 0:
			if err := writeFileAtomic(path, previous.data, previous.mode.Perm()); err != nil {
				return err
			}
		}
	}
	if err := l.systemctlRun("daemon-reload"); err != nil {
		return err
	}
	for _, name := range s.enabled {
		if err := l.systemctlRun("enable", name); err != nil {
			return err
		}
	}
	for _, name := range s.active {
		if err := l.systemctlRun("start", name); err != nil {
			return err
		}
	}
	s.release()
	return nil
}
