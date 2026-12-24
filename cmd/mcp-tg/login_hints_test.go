package main

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tgerr"
	"github.com/lexfrei/mcp-tg/v2/internal/middleware"
	tgclient "github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
)

// Every hint pointing at `mcp-tg login` must say to stop every server process
// before it, not just to quit a client, and to start them after; terminalLogin
// says why. A hint a stdio server can show must not call it the daemon.
func TestLoginHints_StopTheServerAroundTheTerminalLogin(t *testing.T) {
	hints := map[string]struct {
		text         string
		headlessOnly bool
	}{
		"resource before login":     {text: middleware.ErrNotAuthenticated.Error()},
		"client cannot prompt":      {text: tools.ErrCannotPrompt.Error()},
		"revoked session guard":     {text: middleware.ErrSessionRevoked.Error()},
		"startup without a session": {text: settleLoginLog(t)},
		"revocation log":            {text: revocationLog(t)},
		"headless exit":             {text: headlessLoginRequired(errors.New("no session")).Error(), headlessOnly: true},
		"revoked exit":              {text: revokedExitError(tgerr.New(401, "AUTH_KEY_DUPLICATED")).Error()},
	}

	for name, tc := range hints {
		t.Run(name, func(t *testing.T) {
			hint := tc.text

			if !tc.headlessOnly && strings.Contains(strings.ToLower(hint), "the daemon") {
				t.Errorf("a stdio server shows this hint too, so it must not say \"the daemon\", got: %s", hint)
			}

			before, after, found := strings.Cut(hint, "mcp-tg login")
			if !found {
				t.Fatalf("hint must name `mcp-tg login`, got: %s", hint)
			}

			if !strings.Contains(before, "stop every mcp-tg process") {
				t.Errorf("hint must say to stop every server process before the login, got: %s", hint)
			}

			if !strings.Contains(after, "start them again") {
				t.Errorf("hint must say to start the server after the login, got: %s", hint)
			}
		})
	}
}

func settleLoginLog(t *testing.T) string {
	t.Helper()

	var buf bytes.Buffer

	login := tgclient.NewLogin(&scriptedAuth{}, tgclient.Credentials{}, slog.New(slog.DiscardHandler), func() {})
	if err := settleLogin(context.Background(), login, slog.New(slog.NewTextHandler(&buf, nil))); err != nil {
		t.Fatalf("settleLogin without credentials must keep serving, got: %v", err)
	}

	return buf.String()
}

func revocationLog(t *testing.T) string {
	t.Helper()

	var buf bytes.Buffer

	health := middleware.NewSessionHealth()
	health.Arm()
	next := &recordingInvoker{errs: []error{tgerr.New(401, codeAuthKeyUnregistered)}}

	_ = invokeWithAuthRevoked(t, next, health, slog.New(slog.NewTextHandler(&buf, nil)))

	return buf.String()
}
