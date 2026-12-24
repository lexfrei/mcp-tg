package main

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	tgclient "github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
)

func noWebpageTools() []string {
	return []string{"tg_messages_send", "tg_messages_edit"}
}

type noWebpageSchema struct {
	Required   []string `json:"required"`
	Properties map[string]struct {
		Default     json.RawMessage `json:"default"`
		Description string          `json:"description"`
	} `json:"properties"`
}

// noWebpageSchemas returns, as an MCP client receives it, the input
// schema of every registered tool that takes noWebpage.
func noWebpageSchemas(t *testing.T) map[string]noWebpageSchema {
	t.Helper()

	schemas := make(map[string]noWebpageSchema)

	for _, tool := range listRegisteredTools(t) {
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("%s: marshal InputSchema: %v", tool.Name, err)
		}

		var schema noWebpageSchema
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("%s: unmarshal InputSchema: %v", tool.Name, err)
		}

		if _, ok := schema.Properties["noWebpage"]; ok {
			schemas[tool.Name] = schema
		}
	}

	return schemas
}

// The default lives in two places, the schema an MCP client reads and the
// handler a direct call reaches, so the wire is pinned on its own. Any
// tool that takes noWebpage is held to the same default.
func TestNoWebpageSchema_DefaultsToTrueOnTheWire(t *testing.T) {
	schemas := noWebpageSchemas(t)

	for _, name := range noWebpageTools() {
		if _, ok := schemas[name]; !ok {
			t.Errorf("%s: no noWebpage property", name)
		}
	}

	for name, schema := range schemas {
		prop := schema.Properties["noWebpage"]

		if string(prop.Default) != "true" {
			t.Errorf("%s: noWebpage default = %s, want true", name, prop.Default)
		}

		if slices.Contains(schema.Required, "noWebpage") {
			t.Errorf("%s: noWebpage is required; the SDK ignores defaults on required properties", name)
		}

		if !strings.Contains(prop.Description, "false") {
			t.Errorf("%s: noWebpage description does not say how to get a preview: %q", name, prop.Description)
		}
	}
}

var (
	docsNoWebpageDefault = regexp.MustCompile("`noWebpage` defaults to `(true|false)`")
	docsToolName         = regexp.MustCompile("`(tg_[a-z0-9_]+)`")
)

func TestDocsNoWebpage_MatchesTheSchemaDefault(t *testing.T) {
	var sentence, value string

	for line := range strings.Lines(readDocsPage(t, docsMessagesPage)) {
		if match := docsNoWebpageDefault.FindStringSubmatch(line); match != nil {
			sentence, value = line, match[1]

			break
		}
	}

	if sentence == "" {
		t.Fatalf("%s no longer states noWebpage's default", docsMessagesPage)
	}

	schemas := noWebpageSchemas(t)

	for _, match := range docsToolName.FindAllStringSubmatch(sentence, -1) {
		if _, ok := schemas[match[1]]; !ok {
			t.Errorf("%s states noWebpage's default for %s, which takes no noWebpage", docsMessagesPage, match[1])
		}
	}

	for name, schema := range schemas {
		if !strings.Contains(sentence, "`"+name+"`") {
			t.Errorf("%s states noWebpage's default without naming %s", docsMessagesPage, name)
		}

		if got := string(schema.Properties["noWebpage"].Default); got != value {
			t.Errorf("%s says noWebpage defaults to %s, %s's schema says %s", docsMessagesPage, value, name, got)
		}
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
