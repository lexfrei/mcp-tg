package middleware

import (
	"context"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ErrNotAuthenticated is returned for a resource, prompt or event poll
// requested before the Telegram login completes. It names the way out, because nothing else
// will: a tool call logs in, and a terminal login with every server stopped
// always works.
var ErrNotAuthenticated = errors.New(
	"not logged in to Telegram yet — call any Telegram tool to log in " +
		"(the client will prompt for the phone and code), or stop every mcp-tg process that uses this session " +
		"(for a daemon, stop its service), " +
		"run `mcp-tg login` in a terminal, then start them again")

// NewAuthGuard returns a middleware that holds back resource reads, prompt
// expansions and event polls until the provided channel is closed, signalling
// that the Telegram login finished. Protocol methods (initialize, ping, etc.) are
// always allowed through.
//
// awaitStartup, when not nil, is waited for before a request is refused: the
// server answers clients while its startup login is still running, and a saved
// session is about to be accepted.
//
// Tool calls are NOT held back: the login itself runs inside a tool call, so
// blocking them here would leave no way to log in. Tools that need an account
// go through the login gate instead, which prompts and then runs them.
func NewAuthGuard(authDone <-chan struct{}, awaitStartup func(context.Context) error) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != methodCallTool && requiresAuth(method) {
				err := awaitAuth(ctx, authDone, awaitStartup)
				if err != nil {
					return nil, err
				}
			}

			return next(ctx, method, req)
		}
	}
}

func awaitAuth(ctx context.Context, authDone <-chan struct{}, awaitStartup func(context.Context) error) error {
	if awaitStartup != nil && !closed(authDone) {
		err := awaitStartup(ctx)
		if err != nil {
			return err
		}
	}

	if !closed(authDone) {
		return ErrNotAuthenticated
	}

	return nil
}

func closed(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func requiresAuth(method string) bool {
	// Allow listing tools/resources/prompts/events before auth — clients need
	// the catalog at connect time, and these don't call Telegram API.
	if strings.HasSuffix(method, "/list") {
		return false
	}

	return strings.HasPrefix(method, "tools/") ||
		strings.HasPrefix(method, "resources/") ||
		strings.HasPrefix(method, "prompts/") ||
		strings.HasPrefix(method, "events/")
}
