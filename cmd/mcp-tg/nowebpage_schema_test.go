package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	tgclient "github.com/lexfrei/mcp-tg/internal/telegram"
	"github.com/lexfrei/mcp-tg/internal/testutil"
)

func noWebpageTools() []string {
	return []string{"tg_messages_send", "tg_messages_edit"}
}

// The default lives in two places, the schema an MCP client reads and the
// handler a direct call reaches, so the wire is pinned on its own.
func TestNoWebpageSchema_DefaultsToTrueOnTheWire(t *testing.T) {
	found := 0

	for _, tool := range listRegisteredTools(t) {
		if !slices.Contains(noWebpageTools(), tool.Name) {
			continue
		}

		found++

		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("%s: marshal InputSchema: %v", tool.Name, err)
		}

		var schema struct {
			Required   []string `json:"required"`
			Properties map[string]struct {
				Default     json.RawMessage `json:"default"`
				Description string          `json:"description"`
			} `json:"properties"`
		}

		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("%s: unmarshal InputSchema: %v", tool.Name, err)
		}

		prop, ok := schema.Properties["noWebpage"]
		if !ok {
			t.Errorf("%s: no noWebpage property", tool.Name)

			continue
		}

		if string(prop.Default) != "true" {
			t.Errorf("%s: noWebpage default = %s, want true", tool.Name, prop.Default)
		}

		if slices.Contains(schema.Required, "noWebpage") {
			t.Errorf("%s: noWebpage is required; the SDK ignores defaults on required properties", tool.Name)
		}

		if !strings.Contains(prop.Description, "false") {
			t.Errorf("%s: noWebpage description does not say how to get a preview: %q", tool.Name, prop.Description)
		}
	}

	if found != len(noWebpageTools()) {
		t.Errorf("found %d of the %d noWebpage tools", found, len(noWebpageTools()))
	}
}

// previewRecorder records the no_webpage choice each text tool hands the
// client, after the SDK has applied the schema and decoded the arguments.
type previewRecorder struct {
	testutil.NoopClient

	noWebpage *bool
}

func (p *previewRecorder) SendMessage(
	_ context.Context, _ tgclient.InputPeer, _ string, opts tgclient.SendOpts,
) (*tgclient.Message, error) {
	p.noWebpage = &opts.NoWebpage

	return &tgclient.Message{ID: 1}, nil
}

func (p *previewRecorder) EditMessage(
	_ context.Context, _ tgclient.InputPeer, msgID int, _, _ string, noWebpage bool,
) (*tgclient.Message, error) {
	p.noWebpage = &noWebpage

	return &tgclient.Message{ID: msgID}, nil
}

// Runs every value through the SDK's own default filling and decoding:
// a missing key and a JSON null take different paths to the handler.
func TestNoWebpage_SDKAndHandlerAgree(t *testing.T) {
	baseArgs := map[string]map[string]any{
		"tg_messages_send": {"peer": "@x", "text": "see https://example.com", "parseMode": "plain"},
		"tg_messages_edit": {"peer": "@x", "messageId": 1, "text": "see https://example.com", "parseMode": "plain"},
	}

	cases := []struct {
		name  string
		value any
		want  bool
	}{
		{name: "omitted", value: nil, want: true},
		{name: "null", value: json.RawMessage("null"), want: true},
		{name: "false", value: false, want: false},
		{name: "true", value: true, want: true},
		{name: "string false", value: "false", want: false},
	}

	for _, tool := range noWebpageTools() {
		for _, tc := range cases {
			args := map[string]any{}
			for k, v := range baseArgs[tool] {
				args[k] = v
			}

			if tc.name != "omitted" {
				args["noWebpage"] = tc.value
			}

			recorder := &previewRecorder{}

			res := callToolOn(t, recorder, tool, args)
			if res.IsError {
				t.Errorf("%s/%s: call failed: %+v", tool, tc.name, res.Content)

				continue
			}

			if recorder.noWebpage == nil {
				t.Errorf("%s/%s: the client was never called", tool, tc.name)
			} else if *recorder.noWebpage != tc.want {
				t.Errorf("%s/%s: noWebpage reached the client as %v, want %v", tool, tc.name, *recorder.noWebpage, tc.want)
			}
		}
	}
}
