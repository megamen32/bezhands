package hub

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"sync"
	"time"
)

// The access files change a few times a day and are consulted several times per
// request. A node keeps the parsed contents and reads a file again only when it
// may have changed. The file on disk stays the authority: every use compares it
// with the remembered version first, so a revocation written by any process
// acts on the very next request.

// accessFileSettleTime is how old a file must be before its version is worth
// remembering. Two writes closer together than the clock of a file system can
// tell apart leave the same times on the file; the coarsest one counts in two
// seconds. It is a property of file systems, not a setting.
const accessFileSettleTime = 3 * time.Second

// accessFileVersion is what a file looks like from outside. The hub replaces its
// files, which gives a new identity; the times and the size also tell an edit in
// place. changed cannot be set back by an editor or a copy that keeps the
// modification time.
type accessFileVersion struct {
	info    os.FileInfo
	changed time.Time
}

func (v accessFileVersion) same(other accessFileVersion) bool {
	return v.info != nil && other.info != nil && os.SameFile(v.info, other.info) &&
		v.info.Size() == other.info.Size() && v.info.ModTime().Equal(other.info.ModTime()) && v.changed.Equal(other.changed)
}

// settled is false for a file from the future too: its clock says nothing. It is
// also false without a change time, because nothing else tells an edit that keeps
// the size and the modification time.
func (v accessFileVersion) settled(now time.Time) bool {
	return v.info != nil && !v.changed.IsZero() && now.Sub(v.info.ModTime()) >= accessFileSettleTime && now.Sub(v.changed) >= accessFileSettleTime
}

func openAccessFileVersion(f *os.File) (accessFileVersion, error) {
	info, err := f.Stat()
	if err != nil {
		return accessFileVersion{}, err
	}
	return accessFileVersion{info: info, changed: accessFileChangeTime(info)}, nil
}

// accessFile is one parsed version. Holders share it and never change it; the
// same pointer means the same contents.
type accessFile[T any] struct {
	version accessFileVersion
	value   T
}

type accessFileKey[T any] struct{ path string }

type accessFileCache struct {
	mu    sync.Mutex
	files map[any]any
}

func rememberedAccessFile[T any](c *accessFileCache, path string) *accessFile[T] {
	c.mu.Lock()
	defer c.mu.Unlock()
	file, _ := c.files[accessFileKey[T]{path}].(*accessFile[T])
	return file
}

func rememberAccessFile[T any](c *accessFileCache, path string, file *accessFile[T]) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.files == nil {
		c.files = map[any]any{}
	}
	c.files[accessFileKey[T]{path}] = file
}

// loadAccessFile answers like readAccessStateJSON, an absent file included, but
// parses an unchanged file once. The caller must not change the value.
func loadAccessFile[T any](c *accessFileCache, path string, limit int64, now time.Time, parse func([]byte) (T, error)) (*accessFile[T], error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return &accessFile[T]{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	before, err := openAccessFileVersion(f)
	if err != nil {
		return nil, err
	}
	if before.info.Size() <= limit {
		if known := rememberedAccessFile[T](c, path); known != nil && known.version.same(before) {
			return known, nil
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("access state exceeds size limit")
	}
	value, err := parse(data)
	if err != nil {
		return nil, err
	}
	file := &accessFile[T]{version: before, value: value}
	if after, err := openAccessFileVersion(f); err == nil && after.same(before) && before.settled(now) {
		rememberAccessFile(c, path, file)
	}
	return file, nil
}

func loadAccessJSON[T any](c *accessFileCache, path string, limit int64, now time.Time) (*accessFile[T], error) {
	return loadAccessFile(c, path, limit, now, func(data []byte) (T, error) {
		var value T
		err := json.Unmarshal(data, &value)
		return value, err
	})
}

// authSlot is one coherent read of a snapshot slot. The checksums of a slot cost
// as much as parsing it, so they are kept with the files they were taken from.
type authSlot struct {
	state  authSnapshotState
	files  authSlotFiles
	bundle authSnapshot

	mu      sync.Mutex
	digests map[string]string
}

// authSlotFiles names the exact contents of a slot.
type authSlotFiles struct {
	tokens   *accessFile[managedMCPTokenState]
	clients  *accessFile[oauthClientsState]
	profiles *accessFile[accessProfilesState]
	receipts *accessFile[clientAccessJournal]
}

func (a *authSlot) is(state authSnapshotState, files authSlotFiles) bool {
	return a != nil && a.state == state && a.files == files
}

// snapshot returns a bundle whose record maps belong to the caller. The records
// themselves follow the rule of cloneAccessRecords: replace one, never edit it.
func (a *authSlot) snapshot() authSnapshot {
	bundle := a.bundle
	bundle.Tokens = &managedMCPTokenState{Tokens: maps.Clone(bundle.Tokens.Tokens)}
	bundle.Clients = &oauthClientsState{Clients: maps.Clone(bundle.Clients.Clients)}
	if bundle.Profiles != nil {
		bundle.Profiles = &accessProfilesState{Profiles: maps.Clone(bundle.Profiles.Profiles)}
	}
	if bundle.ClientAccess != nil {
		bundle.ClientAccess = &clientAccessJournal{Operations: maps.Clone(bundle.ClientAccess.Operations)}
	}
	return bundle
}

// digest is authSnapshotDigest of the slot under the given writer ID.
func (a *authSlot) digest(writerID string) string {
	return a.remembered("slot/"+writerID, func() string {
		bundle := a.bundle
		bundle.WriterID = writerID
		return authSnapshotDigest(bundle)
	})
}

// memberDigest is the digest of what members receive: no control credentials.
func (a *authSlot) memberDigest(writerID, ctlToken string) string {
	return a.remembered("member/"+writerID, func() string {
		bundle := a.snapshot()
		bundle.WriterID = writerID
		excludeSnapshotControlCredentials(&bundle, ctlToken)
		return authSnapshotDigest(bundle)
	})
}

func (a *authSlot) remembered(name string, compute func() string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if digest, ok := a.digests[name]; ok {
		return digest
	}
	digest := compute()
	if a.digests == nil {
		a.digests = map[string]string{}
	}
	a.digests[name] = digest
	return digest
}
