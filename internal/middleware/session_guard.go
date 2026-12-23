package middleware

import (
	"context"

	"github.com/cockroachdb/errors"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ErrSessionRevoked is returned for tool/resource/prompt/event calls once the Telegram
// session's auth key has been revoked server-side (AUTH_KEY_UNREGISTERED and
// friends). The server cannot recover on its own; the way back is
// `mcp-tg login` while every server on the session is stopped. Surfacing one
// explicit error beats forwarding a raw MTProto 401 from every tool.
var ErrSessionRevoked = errors.New(
	"Telegram session is no longer authorized (logged out server-side). " +
		"This server cannot log in again by itself, and this cannot be fixed from the MCP client " +
		"(the /mcp re-authenticate action does not apply — this server has no OAuth). " +
		"To log in again, stop every mcp-tg process that uses this session (for a daemon, stop its service), " +
		"run `mcp-tg login` in a terminal, then start them again. " +
		"See https://mcp-tg.lexfrei.dev/getting-started/authentication/#recovery-revoked-session",
)

// NewSessionGuard returns a middleware that fast-fails tool/resource/prompt/event
// calls with ErrSessionRevoked once health reports the session revoked, instead
// of forwarding to a handler that would emit a raw AUTH_KEY_UNREGISTERED per
// call. Protocol methods and the `*/list` MCP methods always pass through, and
// bypassTools (server-meta tools that never touch Telegram, e.g. build
// version) stay reachable so an operator can still probe the daemon while it
// is locked out. Unlike the auth guard this one does gate tool calls, because
// a revoked session cannot be repaired by logging in from here.
func NewSessionGuard(health *SessionHealth, bypassTools []string) mcp.Middleware {
	bypass := make(map[string]struct{}, len(bypassTools))
	for _, name := range bypassTools {
		bypass[name] = struct{}{}
	}

	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if health.Revoked() && requiresAuth(method) && !isBypassed(method, req, bypass) {
				return nil, ErrSessionRevoked
			}

			return next(ctx, method, req)
		}
	}
}

// isBypassed reports whether a tools/call request targets a tool in the
// allowlist. Returns false for any non-tools/call method, malformed
// requests, or tools not in the allowlist.
func isBypassed(method string, req mcp.Request, bypass map[string]struct{}) bool {
	if method != methodCallTool || len(bypass) == 0 || req == nil {
		return false
	}

	call, ok := req.(*mcp.CallToolRequest)
	if !ok || call == nil || call.Params == nil {
		return false
	}

	_, exempt := bypass[call.Params.Name]

	return exempt
}
