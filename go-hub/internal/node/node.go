// Package node runs hub routing and its local executor in one process.
package node

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/megamen32/gptadmin/go-hub/internal/hub"
	shell "github.com/megamen32/gptadmin/go-shellmcp/runtime"
)

// RunWithDirect binds an optional local service to the registered executor for its lifetime.
func RunWithDirect(ctx context.Context, listener net.Listener, activated bool, cfg hub.Config, executorConfig shell.Config,
	start func(context.Context, *shell.Server) (func(), error),
	maintenance func(context.Context, hub.Config, shell.Config, *hub.Server, *shell.Server, string) func(),
) error {
	defer listener.Close()
	if err := executorConfig.Validate(); err != nil {
		return err
	}
	closeDiagnostics, err := startDiagnostics()
	if err != nil {
		return err
	}
	defer closeDiagnostics()
	if cfg.ShellToken == "" {
		return fmt.Errorf("SHELL_TOKEN is required for node startup")
	}
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		return err
	}
	loopback := "127.0.0.1"
	if address, ok := listener.Addr().(*net.TCPAddr); ok {
		if !address.IP.IsUnspecified() {
			loopback = address.IP.String()
		} else if address.IP.To4() == nil {
			loopback = "::1"
		}
	}
	executorConfig.HubURL = "http://" + net.JoinHostPort(loopback, port)
	executorConfig.HubDNSServer = ""
	executorConfig.HubResolveTo = ""
	var localCredential [32]byte
	if _, err := rand.Read(localCredential[:]); err != nil {
		return err
	}
	executorConfig.Token = hex.EncodeToString(localCredential[:])
	executorConfig.QueueEnabled = true
	executorConfig.EmbeddedAddressed = executorConfig.OriginalTransport.Addressed
	executorConfig.Mode = "long_poll"
	executorConfig.HeartbeatEnabled = true
	executorConfig.DisableSelfUpdate = true
	executorConfig.SSHHost = ""
	executorConfig.SSHUser = ""
	executorConfig.SSHPassword = ""
	executorConfig.SSHKeyPath = ""
	executorConfig.SSHKnownHosts = ""
	if executorConfig.IdentityDir == "" {
		executorConfig.IdentityDir = cfg.ConfigDir
	}
	if executorConfig.SpillDir == "" {
		executorConfig.SpillDir = filepath.Join(cfg.ConfigDir, "spool")
	}
	if executorConfig.OutboxDir == "" {
		executorConfig.OutboxDir = filepath.Join(executorConfig.SpillDir, "outbox")
	}
	cfg.NativeUpdateOperatorManaged = nativeUpdateOperatorManaged()
	router := hub.New(cfg)
	defer router.Close()
	if err := router.CheckSequenceStartup(); err != nil {
		return err
	}
	previousLog := log.Writer()
	log.SetOutput(router.ProtectedLog(previousLog))
	defer log.SetOutput(previousLog)
	executorConfig.OutputFilter = router.LocalOutputFilter
	if os.Getenv("SHELLMCP_CONNECTION_RIGHTS_KEY") != "" {
		log.Print("SHELLMCP_CONNECTION_RIGHTS_KEY is not used in a node: its executor takes the key from its own Hub")
	}
	executorConfig.ConnectionRightsKey = ""
	executorConfig.ConnectionRightsSource = router.ConnectionRightsKey
	executorConfig.KnownIdentity = router.KnownExecutor
	executorConfig.OutputSecrets = router.LocalOutputSecrets
	executor := shell.New(executorConfig)
	if executable, err := os.Executable(); err == nil {
		executor.SetDetachedWorkerExecutable(executable)
	}
	defer executor.Close()
	name, identity, err := executor.LocalIdentity()
	if err != nil {
		return err
	}
	if activated {
		listener = router.EnableNodeHandoff(listener)
	}
	router.SetLocalFileShareExecutor(executor)
	router.SetLocalDesktopScreenExecutor(executor)
	if ref := os.Getenv("BEZHANDS_COMMAND_HERDER_REF"); ref != "" {
		router.SetCommandHerder(func(ctx context.Context, name string, args map[string]any) map[string]any {
			return executor.CommandHerder(ctx, ref, name, args)
		})
	}
	if err := router.RegisterLocalExecutor(name, identity, executorConfig.Token); err != nil {
		return err
	}
	if start != nil {
		stop, err := start(ctx, executor)
		if err != nil {
			return err
		}
		defer stop()
	}
	// Drain readiness reads the executor's callbacks and outbox depth.
	router.SetNodeRuntimeCounters(executor)
	executor.SetLocalCatalogSink(func(children []map[string]any) {
		router.UpdateLocalChildCatalog(name, children)
	})
	hubParent := context.WithoutCancel(ctx)
	if activated {
		hubParent = ctx
	}
	hubCtx, cancelHub := context.WithCancel(hubParent)
	defer cancelHub()
	reader := managedReaderStart(hubCtx, cfg)
	shellCtx, cancelShell := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelShell()
	stopNativeReconcile := startNativeLifecycleReconcile(ctx, cfg.NativeUpdateOperatorManaged)
	defer stopNativeReconcile()
	if maintenance != nil {
		defer maintenance(ctx, cfg, executorConfig, router, executor, name)()
	}
	if activated {
		var shellErr error
		var stopping atomic.Int64
		defer context.AfterFunc(hubCtx, func() { stopping.Store(time.Now().UnixNano()) })()
		err := router.ServeWithReader(hubCtx, listener, func(handler http.Handler) func() {
			executor.SetLocalReceiptHandler(handler)
			executor.SetLocalQueueHandler(handler)
			done := make(chan error, 1)
			go func() {
				done <- executor.ListenAndServeContext(shellCtx)
				cancelHub()
			}()
			return func() {
				cancelShell()
				shellErr = <-done
				executor.StopCallbacksWithin(hub.ExecutorGrace(executorConfig.ShutdownGrace, stopping.Load(), time.Now()))
			}
		}, reader)
		if err != nil {
			return err
		}
		return shellErr
	}
	executor.SetLocalReceiptHandler(router.Handler())
	errors := make(chan error, 2)
	go func() { errors <- router.ServeWithReader(hubCtx, listener, nil, reader) }()
	go func() { errors <- executor.ListenAndServeContext(shellCtx) }()
	var first error
	remaining := 2
	select {
	case first = <-errors:
		remaining--
	case <-ctx.Done():
	}
	cancelShell()
	executor.StopCallbacks()
	cancelHub()
	for ; remaining > 0; remaining-- {
		if err := <-errors; first == nil {
			first = err
		}
	}
	return first
}
