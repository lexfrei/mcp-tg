package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	sessionTestProtocol = "2025-06-18"
	sessionTestInit     = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":` +
		`{"protocolVersion":"` + sessionTestProtocol + `","capabilities":{},` +
		`"clientInfo":{"name":"test","version":"0"}}}`
	sessionTestInitialized = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	sessionTestPing        = `{"jsonrpc":"2.0","id":2,"method":"ping"}`
)

func postSession(handler http.Handler, sessionID, body string) *httptest.ResponseRecorder {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req := httptest.NewRequestWithContext(
		ctx, http.MethodPost, "/", strings.NewReader(body),
	)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")

	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
		req.Header.Set("Mcp-Protocol-Version", sessionTestProtocol)
	}

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	return rec
}

func deleteSession(handler http.Handler, sessionID string) {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/", http.NoBody)
	req.Header.Set("Mcp-Session-Id", sessionID)
	req.Header.Set("Mcp-Protocol-Version", sessionTestProtocol)
	handler.ServeHTTP(httptest.NewRecorder(), req)
}

func openSession(t *testing.T, handler http.Handler) string {
	t.Helper()

	initRec := postSession(handler, "", sessionTestInit)
	sessionID := initRec.Header().Get("Mcp-Session-Id")

	if initRec.Code != http.StatusOK || sessionID == "" {
		t.Fatalf("initialize: status %d, session id %q", initRec.Code, sessionID)
	}

	if rec := postSession(handler, sessionID, sessionTestInitialized); rec.Code != http.StatusAccepted {
		t.Fatalf("initialized: status %d, want %d", rec.Code, http.StatusAccepted)
	}

	return sessionID
}

// TestNewHTTPHandler_ClosesIdleSessionsAfterTheTimeout drives the handler
// newHTTPHandler builds on a fake clock: a request resets the idle timer,
// and a session idle for longer than httpSessionTimeout answers 404.
func TestNewHTTPHandler_ClosesIdleSessionsAfterTheTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := mcp.NewServer(&mcp.Implementation{Name: "mcp-tg", Version: "test"}, nil)
		handler := newHTTPHandler(server)
		sessionID := openSession(t, handler)

		defer func() {
			deleteSession(handler, sessionID)
			synctest.Wait()
		}()

		if rec := postSession(handler, sessionID, sessionTestPing); rec.Code != http.StatusOK {
			t.Fatalf("ping right after initialize: status %d, want 200", rec.Code)
		}

		time.Sleep(httpSessionTimeout - time.Second)
		synctest.Wait()

		if rec := postSession(handler, sessionID, sessionTestPing); rec.Code != http.StatusOK {
			t.Fatalf("ping before the timeout: status %d, want 200", rec.Code)
		}

		time.Sleep(2 * time.Second)
		synctest.Wait()

		if rec := postSession(handler, sessionID, sessionTestPing); rec.Code != http.StatusOK {
			t.Fatalf("ping past the first deadline: status %d, want 200 (request must reset the timer)", rec.Code)
		}

		time.Sleep(httpSessionTimeout + time.Second)
		synctest.Wait()

		if rec := postSession(handler, sessionID, sessionTestPing); rec.Code != http.StatusNotFound {
			t.Fatalf("ping after the timeout: status %d, want 404", rec.Code)
		}
	})
}
