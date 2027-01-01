//go:build darwin

package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type legacyMove struct{ original, saved string }

func archiveLegacyClient(ctx context.Context, p legacyPaths, jobs []legacyJob, grep []string, idle, ready func() bool) (err error) {
	if !idle() || !ready() || ctx.Err() != nil {
		return errors.New("retirement deferred: worker directories are not empty or full is not ready")
	}
	backup, err := os.MkdirTemp(p.archiveRoot, "legacy-client-")
	if err != nil {
		return fmt.Errorf("create legacy backup: %w", err)
	}
	restore := filepath.Join(backup, "restore.sh")
	pending := filepath.Join(backup, "pending")
	moves := []legacyMove{{p.install, filepath.Join(backup, "install")}, {p.etc, filepath.Join(backup, "config")}}
	for _, job := range jobs {
		moves = append(moves, legacyMove{job.plist, filepath.Join(backup, filepath.Base(job.plist))})
	}
	if err = os.WriteFile(restore, []byte(legacyRestore(p, backup, moves, jobs, grep)), 0o700); err == nil {
		// Exclusive reservation: the backup directory is the operation key.
		var file *os.File
		file, err = os.OpenFile(pending, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			err = file.Close()
		}
	}
	if err != nil {
		return errors.Join(err, os.RemoveAll(backup))
	}
	defer func() {
		if err == nil {
			return
		}
		rollback, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		if out, undoErr := exec.CommandContext(rollback, restore, "--rollback").CombinedOutput(); undoErr != nil {
			err = errors.Join(err, fmt.Errorf("legacy rollback failed (%s): %w; run %s", strings.TrimSpace(string(out)), undoErr, restore))
			return
		}
		err = errors.Join(err, os.RemoveAll(backup))
	}()

	for _, job := range jobs {
		if !idle() || !ready() || ctx.Err() != nil {
			return errors.New("retirement deferred: worker directories are not empty or full is not ready")
		}
		if job.target != "" {
			if _, err := legacyLaunchctl(ctx, "bootout", job.target); err != nil {
				return fmt.Errorf("could not stop %s", filepath.Base(job.plist))
			}
		}
		for _, domain := range macLegacyDomains() {
			label := strings.TrimSuffix(filepath.Base(job.plist), ".plist")
			if _, err := legacyLaunchctl(ctx, "print", domain+"/"+label); err == nil {
				return fmt.Errorf("still loaded after bootout: %s", label)
			}
		}
	}
	if !idle() || !ready() || ctx.Err() != nil {
		return errors.New("after stopping the legacy client, worker directories are not empty or full is not ready")
	}
	for _, move := range moves {
		if err := os.Rename(move.original, move.saved); err != nil {
			return fmt.Errorf("archive %s: %w", filepath.Base(move.original), err)
		}
		for _, path := range grep {
			if under(path, move.original) {
				if err := keepLegacyGrepPath(path, move); err != nil {
					return fmt.Errorf("preserve GrepMesh path: %w", err)
				}
			}
		}
	}
	if !ready() || ctx.Err() != nil {
		return errors.New("full is not ready after archiving the legacy client")
	}
	return os.Remove(pending)
}

func keepLegacyGrepPath(path string, move legacyMove) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.Symlink(legacySavedPath(path, move), path)
}

func legacySavedPath(path string, move legacyMove) string {
	return move.saved + strings.TrimPrefix(path, move.original)
}

func legacyQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }

func legacyRestore(p legacyPaths, backup string, moves []legacyMove, jobs []legacyJob, grep []string) string {
	var script strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&script, format+"\n", args...) }
	line("#!/bin/sh\nset -eu")
	line("# Do not overwrite any installation created since this archive.")
	for _, move := range moves {
		line("if [ -e %s ]; then", legacyQuote(move.saved))
		for _, path := range grep {
			if !under(path, move.original) {
				continue
			}
			q := legacyQuote(path)
			line("  if [ -L %s ] && [ \"$(/usr/bin/readlink %s)\" = %s ]; then /bin/rm %s; fi", q, q, legacyQuote(legacySavedPath(path, move)), q)
		}
		if len(grep) > 0 && (move.original == p.install || move.original == p.etc) {
			if move.original == p.install {
				bin := legacyQuote(filepath.Join(move.original, "bin"))
				line("  if [ -d %s ]; then /bin/rmdir %s; fi", bin, bin)
			}
			dir := legacyQuote(move.original)
			line("  if [ -d %s ]; then /bin/rmdir %s; fi", dir, dir)
		}
		original := legacyQuote(move.original)
		line("  if [ -e %s ] || [ -L %s ]; then echo 'Restore stopped: original path is occupied' >&2; exit 1; fi", original, original)
		line("  /bin/mv %s %s", legacyQuote(move.saved), original)
		line("fi")
	}
	line("if [ \"${1:-}\" != --rollback ]; then /usr/bin/touch %s; fi", legacyQuote(filepath.Join(p.etc, ".bezhands-keep-client")))
	for _, job := range jobs {
		if job.target != "" {
			domain := filepath.Dir(job.target)
			line("/bin/launchctl print %s >/dev/null 2>&1 || /bin/launchctl bootstrap %s %s",
				legacyQuote(job.target), legacyQuote(domain), legacyQuote(job.plist))
		}
	}
	line("/bin/rm -f %s", legacyQuote(filepath.Join(backup, "pending")))
	return script.String()
}
