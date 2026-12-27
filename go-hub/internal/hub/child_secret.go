package hub

import (
	"net/http"
	"slices"
	"strings"
)

// A node without the vault asks the writer for a secret that a caller passes
// to a child MCP of this node. The writer gives it under the rights of that
// caller, as it does for shell_exec. bezbrowser has the stricter rule of
// browser_secret.go.

// childRefOn returns the name of a child MCP that belongs to the shell parent.
func childRefOn(parent, child string) string {
	ref, own := strings.CutPrefix(child, "mcp:"+parent+":")
	if !own {
		return ""
	}
	return ref
}

// placeholderSecretKeys lists the secrets that the arguments ask for.
func placeholderSecretKeys(args map[string]any) []string {
	var keys []string
	_, _, _ = substituteSecretPlaceholders(args, func(ref string) (string, error) {
		key, isMark := markReferenceKey(ref)
		if !isMark {
			key = strings.TrimSpace(ref)
		}
		keys = append(keys, key)
		return "x", nil
	})
	return keys
}

// childSecretAllowed is the writer's rule for a node that asks for one.
func childSecretAllowed(input nodeSecretResolveRequest) bool {
	switch childRefOn(input.Target, input.Child) {
	case "":
		return false
	case browserSecretChildRef:
		return browserSecretAllowed(input)
	}
	return input.Tool != "" && slices.Contains(placeholderSecretKeys(input.Args), input.Ref)
}

// substituteNodeSecret fills in the secrets of a child MCP call on this node
// that only the writer holds. callArgs are the caller's own arguments: they
// tell a mark, which is checked against the site in url, from an explicit
// reference.
func (s *Server) substituteNodeSecret(r *http.Request, target, tool string, args, callArgs map[string]any) (map[string]any, []string, error) {
	s.mu.Lock()
	child, exposed := s.exposedAgentByIDLocked(target)
	s.mu.Unlock()
	parent := firstString(child.Meta, "parent_server_id")
	ref := childRefOn(parent, target)
	if !exposed || !isChildMCPAgent(child) || ref == "" || ref != firstString(child.Meta, "child_ref") {
		return nil, nil, ErrSecretNotFound
	}
	if ref == browserSecretChildRef {
		return s.substituteBrowserSecret(r, parent, target, tool, args)
	}
	_, marks := placeholderArgs(callArgs)
	asked := map[string]string{}
	return s.substituteSecretArgs(r, args, func(key string) (string, error) {
		isMark := slices.Contains(marks, key)
		if value, done := asked[key]; done {
			return value, nil
		}
		value, scopes, err := s.askNodeWriterSecret(r, nodeSecretResolveRequest{Target: parent, Ref: key, Args: args, Child: target, Tool: tool})
		if err != nil && isMark {
			return "", markUnknownFor(key, err)
		}
		if err != nil {
			return "", err
		}
		if host := markHostConflict(scopes, firstString(args, "url")); host != "" && isMark {
			return "", markHostError(key, markScopeHost(scopes), host)
		}
		// The child can show the value in a later answer to a call that carries
		// no secret, and this node cannot recognise it from its own vault.
		if err := s.keepTypedSecret(value); err != nil {
			return "", err
		}
		requestVaultUses(r).nameEcho(value, key)
		asked[key] = value
		return value, nil
	})
}
