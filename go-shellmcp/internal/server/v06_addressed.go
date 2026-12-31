package server

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/authority"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/authority/originalenvelope"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/hub"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/shell"
	"github.com/megamen32/gptadmin/go-shellmcp/operationwire"
)

const (
	addressedCommand = "/v06/command"
	addressedRights  = "/v06/rights"
	addressedReceipt = "/v06/receipt"
	addressedAck     = "/v06/receipt/ack"
)

var errAddressedTransport = errors.New("addressed original transport requires a local executor with installed v0.6 owner trust, operation sequences, a TLS certificate/key and CLIENT_CA_FILE, a frame limit (1..1048576 bytes) and timeout (0..1m]; do not combine it with leasing transport")

func (c OriginalTransportConfig) validateAddressed() error {
	if !c.validListener() || c.ServiceSocket != "" || c.MeshDSocket != "" || c.HubPeer != "" ||
		c.HubCA != "" || c.HubCertificateSHA256 != "" || c.OfferPrivateKeyFile != "" {
		return errAddressedTransport
	}
	for _, path := range []string{c.Certificate, c.Key, c.ClientCA} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return errAddressedTransport
		}
	}
	return nil
}

func (s *Server) addressedExecutorReady() bool {
	c := s.cfg.OriginalTransport
	return c.Enabled && c.Addressed && s.OriginalCommandReady() &&
		(s.cfg.EmbeddedAddressed || s.hub == nil && s.cfg.HubURL == "") &&
		s.cfg.LocalAuthorityConfig == "" && s.cfg.V06RightsSync == ""
}

func (s *Server) serveAddressedExecutor(parent context.Context, c OriginalTransportConfig) error {
	if !s.addressedExecutorReady() || c.validateAddressed() != nil {
		return errAddressedTransport
	}
	if info, err := os.Lstat(c.Key); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errAddressedTransport
	}
	secure, err := originalTLS(c.Certificate, c.Key, c.ClientCA)
	if err != nil {
		return err
	}
	ln, err := tls.Listen("tcp", c.Listen, secure)
	if err != nil {
		return err
	}
	defer ln.Close()
	ctx, stop := context.WithCancel(parent)
	defer stop()
	in := addressedIngress{s, time.Now, c, make(chan struct{}, maxOperationCallbacks), make(chan struct{}, 1)}
	srv := &http.Server{Handler: in, ReadHeaderTimeout: c.Timeout, ReadTimeout: c.Timeout, WriteTimeout: 2 * c.Timeout,
		IdleTimeout: c.Timeout, MaxHeaderBytes: 16 << 10}
	done := make(chan error, 2)
	var running sync.WaitGroup
	running.Go(func() { done <- srv.Serve(ln) })
	if s.cfg.EmbeddedAddressed {
		// The embedded queue retains its own admission policy and lifecycle.
		running.Go(func() { done <- s.serveExecutor(ctx) })
	} else {
		defer s.keepStorage(ctx)()
	}
	select {
	case err = <-done:
	case <-parent.Done():
	}
	stop()
	s.StopCallbacks()
	shutdown, cancel := context.WithTimeout(context.Background(), c.Timeout)
	defer cancel()
	if srv.Shutdown(shutdown) != nil {
		srv.Close()
	}
	running.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

type addressedIngress struct {
	executor         *Server
	now              func() time.Time
	cfg              OriginalTransportConfig
	commands, rights chan struct{}
}

func (in addressedIngress) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Never accept a forwarded identity. TLS continues through any gateway
	// to this listener; the peer must have the operation author's key.
	peer, ok := addressedPeer(r.TLS)
	if !ok {
		writeAddressedRefusal(w, http.StatusForbidden, "access_denied")
		return
	}
	if r.Method != http.MethodPost || r.URL.RawQuery != "" ||
		(r.URL.Path != addressedRights && r.URL.Path != addressedCommand && r.URL.Path != addressedReceipt && r.URL.Path != addressedAck) {
		http.NotFound(w, r)
		return
	}
	slots := in.commands
	if r.URL.Path == addressedRights {
		slots = in.rights
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		writeAddressedRefusal(w, http.StatusServiceUnavailable, "executor_busy")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, in.cfg.MaxFrameBytes))
	if err != nil {
		writeAddressedRefusal(w, http.StatusBadRequest, "invalid_body")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == addressedRights {
		in.applyRights(w, raw)
		return
	}
	n, err := addressedAdmission(peer, raw)
	if err != nil {
		writeAddressedRefusal(w, http.StatusForbidden, "access_denied")
		return
	}
	switch r.URL.Path {
	case addressedReceipt, addressedAck:
		in.receipt(w, n, r.URL.Path == addressedAck)
	case addressedCommand:
		in.execute(w, r, n)
	}
}

func addressedPeer(state *tls.ConnectionState) (originalenvelope.PublicKey, bool) {
	if state == nil || state.Version != tls.VersionTLS13 || len(state.VerifiedChains) == 0 || len(state.PeerCertificates) == 0 {
		return originalenvelope.PublicKey{}, false
	}
	key, ok := state.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok || len(key) != ed25519.PublicKeySize {
		return originalenvelope.PublicKey{}, false
	}
	return originalenvelope.PublicKey(key), true
}

func addressedAdmission(peer originalenvelope.PublicKey, raw []byte) (nativeAdmission, error) {
	command, err := originalenvelope.DecodeNative(raw)
	if err != nil || command.Operation().Subject != peer {
		return nativeAdmission{}, authority.ErrDenied
	}
	_, _, carried, err := command.CarriedRights()
	if err != nil || carried { // Rights updates have their own endpoint and acknowledgement.
		return nativeAdmission{}, authority.ErrDenied
	}
	address := v06OperationAddress(command.Operation())
	if _, ok := operationwire.Parse(address); !ok {
		return nativeAdmission{}, authority.ErrDenied
	}
	return nativeAdmission{addressed: true, command: command, job: fmt.Sprintf("v06-%x", sha256.Sum256([]byte(address))), digest: sha256.Sum256(raw)}, nil
}

func (in addressedIngress) applyRights(w http.ResponseWriter, raw []byte) {
	s := in.executor
	update, err := originalenvelope.DecodeSignedRights(raw)
	if err == nil {
		err = s.nativeRights.Apply(s.identity.ServerID, update)
	}
	if err != nil {
		addressedError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (in addressedIngress) execute(w http.ResponseWriter, r *http.Request, n nativeAdmission) {
	s := in.executor
	req := shell.Request{Argv: n.command.Argv()}
	s.applyDefaults(&req)
	req.Sudo = s.sudoRule(false)
	if shell.ValidateCommandSpec(req) != nil || shell.ImplicitRootExecutionError(req) != nil || s.directRootError(req) != nil {
		writeAddressedRefusal(w, http.StatusForbidden, "access_denied")
		return
	}
	s.callbackMu.Lock()
	if s.callbackCancels[n.job] != nil {
		s.callbackMu.Unlock()
		writeAddressedRefusal(w, http.StatusConflict, "operation_in_progress")
		return
	}
	active, end, ok := s.beginCallbackLocked(n.job, false)
	s.callbackMu.Unlock()
	if !ok {
		writeAddressedRefusal(w, http.StatusServiceUnavailable, "executor_draining")
		return
	}
	defer end()
	if r.Context().Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(active, in.cfg.Timeout)
	defer cancel()
	out, err := s.performLocalV06Claim(ctx, s.nativeRights, originalenvelope.Expected{}, originalenvelope.Envelope{}, n.job,
		func(_ originalenvelope.Verified, _ originalenvelope.Operation) hub.TaskResult {
			finish := s.journalDirect("shell_exec", directShellArguments(req))
			result := s.runShell(withExecutionTask(ctx, n.job, req.TraceID), req)
			finish(result, nil)
			return hub.TaskResult{ID: n.job, Result: result}
		}, n)
	if err != nil {
		addressedError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (in addressedIngress) receipt(w http.ResponseWriter, n nativeAdmission, acknowledge bool) {
	s := in.executor
	address := v06OperationAddress(n.command.Operation())
	location, _, ok := operationAddress(address)
	if !ok {
		writeAddressedRefusal(w, http.StatusForbidden, "access_denied")
		return
	}
	input := nativeJournalInput{ReceiptID: n.job, OriginalSHA256: n.digest}
	var result hub.TaskResult
	err := s.nativeRights.WithNativeClaim(s.identity.ServerID, in.now, n.command, func(originalenvelope.Verified) error {
		return s.operationLocationShard(location, false, func(_ string, b *operationShard) (bool, error) {
			for i, record := range b.Slots {
				if record.Key == address && record.Job == n.job && record.Expires != 0 && len(record.Receipt) != 0 && input.matches(record) {
					if json.Unmarshal(record.Receipt, &result) != nil || result.ID != n.job || result.OperationID != address {
						return false, errV06OutcomeUnverified
					}
					if acknowledge && !record.Delivered {
						b.Slots[i].Delivered = true
						return true, nil
					}
					return false, nil
				}
			}
			return false, errV06OutcomeUnverified
		})
	})
	if err != nil {
		addressedError(w, err)
		return
	}
	if acknowledge {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func addressedError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, authority.ErrDenied), errors.Is(err, originalenvelope.ErrDenied):
		writeAddressedRefusal(w, http.StatusForbidden, "access_denied")
	case errors.Is(err, authority.ErrStale):
		writeAddressedRefusal(w, http.StatusForbidden, "rights_stale")
	case errors.Is(err, authority.ErrConflict):
		writeAddressedRefusal(w, http.StatusConflict, "rights_conflict")
	default:
		writeAddressedRefusal(w, http.StatusServiceUnavailable, "outcome_unverified")
	}
}

func writeAddressedRefusal(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"code": code})
}
