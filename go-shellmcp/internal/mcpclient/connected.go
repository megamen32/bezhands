package mcpclient

import (
	"context"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/supervisor"
)

// CallConnected never initializes, recovers or invalidates a child session.
func (c *Client) CallConnected(ctx context.Context, agent supervisor.Agent, name string, args map[string]any) map[string]any {
	c.mu.Lock()
	session, _ := c.remote[agent.Ref].(*streamableSession)
	closing := c.remoteClosing[agent.Ref]
	c.mu.Unlock()
	if closing || session == nil || !session.mu.TryLock() {
		return nil
	}
	ready := !session.closed && session.initialized.Load() && session.agent.URL == agent.URL
	state := session.requestStateLocked()
	session.mu.Unlock()
	if !ready || !c.definitionCurrent(agent) {
		return nil
	}
	values, err := remoteSessionSecretValues(session, agent, session.frozenHeaders)
	if err != nil {
		return nil
	}
	params := map[string]any{"name": name, "arguments": args}
	result, _, err := session.rpc(ctx, rpcRequest{JSONRPC: "2.0", ID: session.nextID.Add(1), Method: "tools/call", Params: params}, state)
	if err != nil {
		return nil
	}
	result, _ = redactRemoteOutput(result, nil, values)
	return result
}
