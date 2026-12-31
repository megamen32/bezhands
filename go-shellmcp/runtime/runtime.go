// Package runtime embeds the existing executor in a GPTAdmin node. Legacy
// standalone shellmcp keeps its existing entrypoint and configuration.
package runtime

import (
	"context"
	"errors"
	"io"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/connectstdio"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/mcpclient"
	"github.com/megamen32/gptadmin/go-shellmcp/internal/server"
)

func ChildAuthorizationRequired(err error) bool {
	return mcpclient.IsAuthorizationRequired(err)
}

func ChildExecutableNotFound(err error) bool {
	return errors.Is(err, mcpclient.ErrStdioExecutableNotFound)
}

type StdioFrame = connectstdio.Frame
type StdioOptions = connectstdio.Options

func PumpStdio(ctx context.Context, input io.Reader, options StdioOptions) error {
	return connectstdio.Pump(ctx, input, options)
}

func DetachedWorkerCLI(ctx context.Context, args []string) (bool, error) {
	return server.DetachedWorkerCLI(ctx, args)
}

func VersionRequested(args []string) bool { return server.VersionRequested(args) }

// SudoMain is this program under the name sudo, see internal/sudodoor.
func SudoMain() bool { return server.SudoMain() }

type Config = server.Config
type OriginalTransportConfig = server.OriginalTransportConfig
type Server = server.Server
type FileStreamSpec = server.FileStreamSpec

func FromEnv() Config        { return server.FromEnv() }
func New(cfg Config) *Server { return server.New(cfg) }
