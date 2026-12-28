package hub

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
)

// The owner may answer hours later, after an update of the Hub. Commands live
// in memory only, so each one that waits for root has an encrypted file of its
// own. Whoever removes the file has the right to run the command: two Hub
// processes on one folder cannot both start it.

const (
	rootWaitingFolder    = "root_waiting"
	rootWaitingNamespace = "root-waiting"
	rootWaitingBytes     = 16 << 20
)

type storedRootRequest struct {
	Request rootRequest `json:"request"`
	Job     shellJob    `json:"job"`
	// Fields that a job never shows in its own JSON.
	ClientKey       string            `json:"client_key,omitempty"`
	ClientOperation bool              `json:"client_operation,omitempty"`
	ClientMeta      map[string]any    `json:"client_meta,omitempty"`
	SecretValues    []string          `json:"secret_values,omitempty"`
	EchoLabels      map[string]string `json:"echo_labels,omitempty"`
	CallRequest     callRequest       `json:"call_request"`
	VaultUse        *vaultUseRecord   `json:"vault_use,omitempty"`
	PollOnly        bool              `json:"poll_only,omitempty"`
}

func (s *Server) rootWaitingPath(id string) string {
	return filepath.Join(s.cfg.ConfigDir, rootWaitingFolder, sha256Hex([]byte(id)))
}

func (s *Server) storeRootRequest(job *shellJob, request rootRequest) error {
	if s.cfg.ConfigDir == "" {
		return errors.New("this Hub has no folder")
	}
	plain, err := json.Marshal(storedRootRequest{Request: request, Job: *job, ClientKey: job.ClientKey, ClientOperation: job.ClientOperation, ClientMeta: job.ClientMeta,
		SecretValues: job.SecretValues, EchoLabels: job.echoLabels, CallRequest: job.callRequest, VaultUse: job.VaultUse, PollOnly: job.ChildTaskPollOnly})
	if err != nil {
		return err
	}
	path := s.rootWaitingPath(job.ID)
	sealed, err := s.sealPendingValue(rootWaitingNamespace, filepath.Base(path), plain)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeAccessStateJSON(path, sealed, rootWaitingBytes)
}

func (s *Server) readRootRequest(name string) (*shellJob, rootRequest, error) {
	var sealed json.RawMessage
	if err := readAccessStateJSON(filepath.Join(s.cfg.ConfigDir, rootWaitingFolder, name), rootWaitingBytes, &sealed); err != nil {
		return nil, rootRequest{}, err
	}
	plain, err := s.openPendingValue(rootWaitingNamespace, name, sealed)
	if err != nil {
		return nil, rootRequest{}, err
	}
	var stored storedRootRequest
	decoder := json.NewDecoder(bytes.NewReader(plain))
	decoder.UseNumber()
	if err := decoder.Decode(&stored); err != nil {
		return nil, rootRequest{}, err
	}
	job := stored.Job
	job.ClientKey, job.ClientOperation, job.ClientMeta = stored.ClientKey, stored.ClientOperation, stored.ClientMeta
	job.SecretValues, job.echoLabels, job.callRequest = stored.SecretValues, stored.EchoLabels, stored.CallRequest
	job.VaultUse, job.ChildTaskPollOnly, job.rootStored = stored.VaultUse, stored.PollOnly, true
	job.rootChat = stored.Request.Chat
	if job.Caller == nil {
		job.rootActor = stored.Request.Asker.Connection
	}
	return &job, stored.Request, nil
}

// claimRootRequestLocked ends the wait of a job. It is false when another Hub
// process has ended it already.
func (s *Server) claimRootRequestLocked(job *shellJob) bool {
	delete(s.root.requests, job.ID)
	if !job.rootStored {
		return true
	}
	job.rootStored = false
	err := os.Remove(s.rootWaitingPath(job.ID))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("root request %s was not removed: %v", job.ID, err)
	}
	return err == nil
}

// loadRootRequestsLocked takes over the questions of the previous Hub process.
// The owner was notified by it.
func (s *Server) loadRootRequestsLocked() {
	if s.cfg.ConfigDir == "" {
		return
	}
	folder := filepath.Join(s.cfg.ConfigDir, rootWaitingFolder)
	entries, err := os.ReadDir(folder)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("root requests were not read: %v", err)
		}
		return
	}
	owner, err := s.ensureTaskOwnerLocked()
	if err != nil {
		log.Printf("root requests were not read: %v", err)
		return
	}
	for _, entry := range entries {
		job, request, err := s.readRootRequest(entry.Name())
		if err != nil && s.rootRequestMayOpenLater(entry, err) {
			log.Printf("a root request is kept for the next start: %v", err)
			continue
		}
		if err != nil {
			log.Printf("a root request cannot be read, its agent has to ask again: %v", err)
			_ = os.Remove(filepath.Join(folder, entry.Name()))
			continue
		}
		job.OwnerID = owner
		s.shellJobs[job.ID] = job
		s.waitForRootLocked(request)
	}
}

// rootRequestMayOpenLater: a disk or a key that does not answer now says
// nothing about the file. After a day the question is over in any case.
func (s *Server) rootRequestMayOpenLater(entry fs.DirEntry, err error) bool {
	var disk *fs.PathError
	if !errors.As(err, &disk) && s.secretStore != nil && s.secretStoreErr == nil {
		return false
	}
	info, statErr := entry.Info()
	return statErr != nil || s.now().Sub(info.ModTime()) < rootRequestTTL
}
