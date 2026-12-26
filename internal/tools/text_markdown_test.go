package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func markdownMessages() []telegram.Message {
	bold := []telegram.Entity{{Type: telegram.EntityTypeBold, Offset: 2, Length: 1}}

	return []telegram.Message{
		{ID: 1, Text: "a b", Entities: bold},
		{ID: 2, Text: "a b", Entities: []telegram.Entity{{Type: telegram.EntityTypeMentionName, Length: 1, UserID: 1}}},
		{ID: 3, Text: "a b", Entities: bold, HasOtherFormatting: true},
		{ID: 4},
		{ID: 5, Text: "2 * 3"},
	}
}

// readMessages calls every read tool that has a format, and returns the
// messages and the output of each.
func readMessages(t *testing.T, include *bool, format string) map[string][]byte {
	t.Helper()

	client := &mockClient{
		peer:     telegram.InputPeer{Type: telegram.PeerUser, ID: 1},
		total:    5,
		messages: markdownMessages(),
	}
	ctx := context.Background()
	results := map[string]any{}

	var errs [5]error

	_, results["list"], errs[0] = NewMessagesListHandler(client)(
		ctx, nil, MessagesListParams{Peer: "@x", Format: format, IncludeMarkdown: include})
	_, results["get"], errs[1] = NewMessagesGetHandler(client)(
		ctx, nil, MessagesGetParams{Peer: "@x", IDs: []int{1}, Format: format, IncludeMarkdown: include})
	_, results["context"], errs[2] = NewMessagesContextHandler(client)(
		ctx, nil, MessagesContextParams{Peer: "@x", MessageID: 1, Format: format, IncludeMarkdown: include})
	_, results["search"], errs[3] = NewMessagesSearchHandler(client)(
		ctx, &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{}},
		MessagesSearchParams{Peer: "@x", Query: "a", Format: format, IncludeMarkdown: include})
	_, results["search_global"], errs[4] = NewMessagesSearchGlobalHandler(client)(
		ctx, nil, MessagesSearchGlobalParams{Query: "a", Format: format, IncludeMarkdown: include})

	encoded := map[string][]byte{}

	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	for name, result := range results {
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}

		encoded[name] = raw
	}

	return encoded
}

func TestReadTools_IncludeMarkdown(t *testing.T) {
	include := true
	plain := readMessages(t, nil, "")

	for name, raw := range readMessages(t, &include, "") {
		var result, without struct {
			Messages []MessageItem `json:"messages"`
			Output   string        `json:"output"`
		}

		err := errors.Join(json.Unmarshal(raw, &result), json.Unmarshal(plain[name], &without))
		if err != nil {
			t.Fatal(err)
		}

		if result.Output != without.Output {
			t.Errorf("%s: output changed to %q", name, result.Output)
		}

		if len(result.Messages) != 5 {
			t.Fatalf("%s: got %d messages", name, len(result.Messages))
		}

		want := map[int]string{1: "a **b**", 5: `2 \* 3`}
		for _, item := range result.Messages {
			if item.TextMarkdown != want[item.ID] {
				t.Errorf("%s: message %d has textMarkdown %q, want %q", name, item.ID, item.TextMarkdown, want[item.ID])
			}
		}
	}
}

func TestReadTools_NoMarkdownUnlessAskedFor(t *testing.T) {
	include, exclude := true, false

	for name, raw := range readMessages(t, nil, "") {
		if strings.Contains(string(raw), "textMarkdown") {
			t.Errorf("%s: textMarkdown without includeMarkdown: %s", name, raw)
		}

		if other := readMessages(t, &exclude, "")[name]; string(other) != string(raw) {
			t.Errorf("%s: false differs from the default: %s", name, other)
		}
	}

	for name, raw := range readMessages(t, &include, formatText) {
		if other := readMessages(t, nil, formatText)[name]; string(other) != string(raw) {
			t.Errorf("%s: includeMarkdown changes the text shape: %s", name, raw)
		}
	}
}
