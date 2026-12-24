package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const initializeRequest = `{"jsonrpc":"2.0","id":1,"method":"initialize",` +
	`"params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`

func serveHTTP(t *testing.T, method, path, body, origin string) (int, string) {
	t.Helper()

	server := mcp.NewServer(&mcp.Implementation{Name: "mcp-tg", Version: "test"}, nil)

	testServer := httptest.NewServer(newHTTPHandler(server))
	t.Cleanup(testServer.Close)

	req, reqErr := http.NewRequestWithContext(t.Context(), method, testServer.URL+path, strings.NewReader(body))
	if reqErr != nil {
		t.Fatalf("build request: %v", reqErr)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")

	if origin != "" {
		req.Header.Set("Origin", origin)
	}

	resp, doErr := http.DefaultClient.Do(req)
	if doErr != nil {
		t.Fatalf("do request: %v", doErr)
	}

	defer func() { _ = resp.Body.Close() }()

	reply, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		t.Fatalf("read response: %v", readErr)
	}

	return resp.StatusCode, string(reply)
}

func TestNewHTTPHandler_AnswersOAuthRequestsWithNotFound(t *testing.T) {
	cases := []struct{ method, path, body string }{
		{http.MethodPost, "/register", `{"client_name":"c"}`},
		{http.MethodGet, "/register", ""},
		{http.MethodGet, "/.well-known/oauth-protected-resource", ""},
		{http.MethodGet, "/.well-known/oauth-protected-resource/mcp", ""},
		{http.MethodGet, "/.well-known/oauth-authorization-server", ""},
		{http.MethodGet, "/.well-known/oauth-authorization-server/mcp", ""},
		{http.MethodGet, "/.well-known/openid-configuration", ""},
		{http.MethodGet, "/.well-known/openid-configuration/mcp", ""},
		{http.MethodGet, "/mcp/.well-known/openid-configuration", ""},
		{http.MethodGet, "/authorize?response_type=code", ""},
		{http.MethodPost, "/token", "grant_type=authorization_code"},
	}

	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			status, body := serveHTTP(t, tc.method, tc.path, tc.body, "")

			if status != http.StatusNotFound {
				t.Errorf("status = %d, want %d", status, http.StatusNotFound)
			}

			if !strings.Contains(body, "OAuth") {
				t.Errorf("body = %q, want it to name OAuth", body)
			}
		})
	}
}

func TestNewHTTPHandler_ServesMCPOnOtherPaths(t *testing.T) {
	for _, path := range []string{
		"/", "/mcp", "//mcp", "/register/mcp", "/.well-known", "/mcp/.well-known",
		"/tokens", "/mcp/token", "/mcp/authorize-me",
	} {
		t.Run(path, func(t *testing.T) {
			status, body := serveHTTP(t, http.MethodPost, path, initializeRequest, "")

			if status != http.StatusOK || !strings.Contains(body, `"serverInfo"`) {
				t.Errorf("initialize: status = %d, body = %q", status, body)
			}
		})
	}
}

func TestNewHTTPHandler_RejectsCrossOriginOAuthRequests(t *testing.T) {
	for _, path := range []string{"/register", "/token", "/mcp/.well-known/openid-configuration"} {
		t.Run(path, func(t *testing.T) {
			status, _ := serveHTTP(t, http.MethodPost, path, `{}`, "https://attacker.example")

			if status != http.StatusForbidden {
				t.Errorf("status = %d, want %d", status, http.StatusForbidden)
			}
		})
	}
}
