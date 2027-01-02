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
	if err := l.stopUnit(roleUnit(o.role)); err != nil {
		before.release()
		return err
	}
	if legacy := legacyRoleUnit(o.role); legacy != "" && legacy != roleUnit(o.role) {
		if err := l.stopUnit(legacy); err != nil {
			before.release()
			return err
		}
	}
	err = l.placeFiles(unpacked)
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
		err = l.startAndProve(o.role, roleEnv)
	}
	if err == nil && autoUpdateEnabled(roleEnv) {
		err = l.systemctlRun("enable", "--now", timerUnit)
	}
	if err != nil {
		l.rollback(before)
		return fmt.Errorf("%w\nОткатено к прежнему состоянию. Устраните причину и повторите: bezhands setup", err)
	}
	before.release()
	for key, value := range roleEnv {
		env[key] = value
	}
	marker, _ := json.Marshal(installedBuild{BuildVersion: matrix.BuildVersion, GitCommit: matrix.GitCommit, PackageURL: pkg})
	return writeFileAtomic(l.buildMarker(), marker, 0o644)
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
		return nil
	}
	return l.systemctlRun("stop", unit)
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
	backup string
	copies map[string]string // live directory -> copy
	files  map[string][]byte // env, marker and unit files, nil when absent
	active []string
}

var snapshotUnits = []string{fullUnit, clientUnit, updateUnit, scheduled, timerUnit, legacyFullUnit, legacyClientUnit, legacyUpdateUnit, legacyScheduled, legacyTimerUnit}

func (l layout) takeSnapshot() (*snapshot, error) {
	if err := os.MkdirAll(l.home, 0o755); err != nil {
		return nil, err
	}
	s := &snapshot{copies: map[string]string{}, files: map[string][]byte{}}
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
	s.remember(l.envFile())
	s.remember(l.buildMarker())
	for _, name := range snapshotUnits {
		live := filepath.Join(l.unitDir(), name)
		s.remember(live)
		if s.files[live] != nil && l.unitActive(name) == "active" {
			s.active = append(s.active, name)
		}
	}
	return s, nil
}

func (s *snapshot) remember(path string) {
	if data, err := os.ReadFile(path); err == nil {
		s.files[path] = data
	} else {
		s.files[path] = nil
	}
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

// rollback puts back the directories, files and services of the snapshot;
// what the failed attempt created fresh is removed.
func (l layout) rollback(s *snapshot) {
	for _, name := range payloadDirs {
		live := filepath.Join(l.home, name)
		os.RemoveAll(live)
		if copy, ok := s.copies[live]; ok {
			copyTree(copy, live)
		}
	}
	for path, data := range s.files {
		if data == nil {
			os.Remove(path)
		} else {
			os.WriteFile(path, data, 0o600)
		}
	}
	l.systemctlRun("daemon-reload")
	for _, name := range s.active {
		l.systemctlRun("start", name)
	}
	s.release()
}
