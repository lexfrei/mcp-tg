package events

import (
	"context"
	"encoding/base64"
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func guardedCall(t *testing.T, method string, req mcp.Request) (bool, error) {
	t.Helper()

	reached := false
	handler := NewProtocolGuard()(func(context.Context, string, mcp.Request) (mcp.Result, error) {
		reached = true

		return &PollResult{}, nil
	})

	_, err := handler(context.Background(), method, req)

	return reached, err
}

func pollRequest(protocol string, header http.Header) *mcp.ServerRequest[*PollParams] {
	params := &PollParams{Name: MessageReceived}
	params.SetMeta(map[string]any{mcp.MetaKeyProtocolVersion: protocol})

	return &mcp.ServerRequest[*PollParams]{Params: params, Extra: &mcp.RequestExtra{Header: header}}
}

func TestProtocolGuard_RefusesOlderRevisions(t *testing.T) {
	for _, method := range []string{MethodList, MethodPoll} {
		reached, err := guardedCall(t, method, pollRequest("2025-11-25", nil))
		checkCode(t, err, jsonrpc.CodeMethodNotFound)

		if reached {
			t.Errorf("%s reached the handler", method)
		}
	}
}

func TestProtocolGuard_ToleratesMissingParams(t *testing.T) {
	_, err := guardedCall(t, MethodPoll, &mcp.ServerRequest[*PollParams]{})
	checkCode(t, err, jsonrpc.CodeMethodNotFound)
}

func TestProtocolGuard_NameHeader(t *testing.T) {
	wrapped := "=?base64?" + base64.StdEncoding.EncodeToString([]byte(MessageReceived)) + "?="

	tests := map[string]struct {
		header http.Header
		pass   bool
	}{
		"stdio has none": {pass: true},
		"matching":       {header: http.Header{"Mcp-Name": {MessageReceived}}, pass: true},
		"base64":         {header: http.Header{"Mcp-Name": {wrapped}}, pass: true},
		"missing":        {header: http.Header{}},
		"other":          {header: http.Header{"Mcp-Name": {"message.sent"}}},
		"repeated":       {header: http.Header{"Mcp-Name": {MessageReceived, MessageReceived}}},
		"broken base64":  {header: http.Header{"Mcp-Name": {"=?base64?%%%?="}}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			reached, err := guardedCall(t, MethodPoll, pollRequest(minProtocol, tt.header))
			if reached != tt.pass {
				t.Errorf("reached the handler = %v, want %v", reached, tt.pass)
			}

			if !tt.pass {
				checkCode(t, err, mcp.CodeHeaderMismatch)
			}
		})
	}
}

func TestProtocolGuard_ListNeedsNoNameHeader(t *testing.T) {
	reached, err := guardedCall(t, MethodList, pollRequest(minProtocol, http.Header{}))
	if !reached || err != nil {
		t.Errorf("reached = %v, err = %v", reached, err)
	}
}
