package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

const adminAPITool = "admin_api"

// callAdminAPITool runs one admin API request for an MCP caller. The cloned
// request keeps the caller's credentials and goes through the same handler
// chain as the panel's own request, so the route authorizes it exactly like
// that call: a restricted or read-only connection gains nothing here.
func (s *Server) callAdminAPITool(r *http.Request, args map[string]any) (map[string]any, int) {
	if r == nil {
		return map[string]any{"detail": "authenticated admin request required"}, http.StatusUnauthorized
	}
	method, path, query := strings.ToUpper(firstString(args, "method")), firstString(args, "path"), firstString(args, "query")
	switch {
	case !containsString([]string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch}, method):
		return map[string]any{"detail": "method must be GET, POST, PUT, DELETE or PATCH"}, http.StatusBadRequest
	case !strings.HasPrefix(path, "/admin/api/") || strings.ContainsAny(path, "?# \t\r\n") || strings.Contains(path, ".."):
		return map[string]any{"detail": "path must be an /admin/api/ route without a query string; pass query separately"}, http.StatusBadRequest
	case len(query) > 4096:
		return map[string]any{"detail": "query is too long"}, http.StatusBadRequest
	}
	var data []byte
	if raw, given := args["body"]; given {
		object, ok := raw.(map[string]any)
		if !ok {
			return map[string]any{"detail": "body must be a JSON object"}, http.StatusBadRequest
		}
		data, _ = json.Marshal(object)
	}
	request := r.Clone(r.Context())
	u := *r.URL
	request.URL = &u
	request.URL.Path, request.URL.RawPath, request.URL.RawQuery = path, "", query
	request.Method = method
	request.Header = r.Header.Clone()
	request.Body = io.NopCloser(bytes.NewReader(data))
	request.ContentLength = int64(len(data))
	if len(data) > 0 {
		request.Header.Set("Content-Type", "application/json")
	}
	output := &accessToolResponse{header: make(http.Header)}
	s.Handler().ServeHTTP(output, request)
	if output.body.Len() > 16<<20 {
		return map[string]any{"detail": "admin API response too large"}, http.StatusBadGateway
	}
	result := map[string]any{"status": output.status, "body": output.body.String()}
	var decoded any
	if json.Unmarshal(output.body.Bytes(), &decoded) == nil {
		result["body"] = decoded
	}
	return result, output.status
}

func adminAPIToolDefinition() map[string]any {
	return map[string]any{
		"name":        adminAPITool,
		"description": "Admin API: call one /admin/api/ route of this Hub when no dedicated tool exists. Same authorization as the admin panel: the route authorizes the caller again, so a restricted or read-only connection gains nothing. Returns {status, body}.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
			"method": map[string]any{"type": "string", "enum": []string{"GET", "POST", "PUT", "DELETE", "PATCH"}},
			"path":   map[string]any{"type": "string", "pattern": "^/admin/api/"},
			"query":  map[string]any{"type": "string", "maxLength": 4096},
			"body":   map[string]any{"type": "object", "additionalProperties": true},
		}, "required": []string{"method", "path"}, "additionalProperties": false},
		"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": false},
	}
}
