package prompts

import (
	"context"
	"strings"
	"testing"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type historyClient struct {
	testutil.NoopClient

	msgs []telegram.Message // newest first
	opts telegram.HistoryOpts
}

func (client *historyClient) GetHistory(
	_ context.Context, _ telegram.InputPeer, opts telegram.HistoryOpts,
) ([]telegram.Message, int, bool, error) {
	client.opts = opts

	var page []telegram.Message

	for idx := range client.msgs {
		if len(page) < opts.Limit && (opts.OffsetID == 0 || client.msgs[idx].ID < opts.OffsetID) {
			page = append(page, client.msgs[idx])
		}
	}

	return page, len(client.msgs), false, nil
}

func getReplyPrompt(client telegram.Client, messageID string) (string, error) {
	result, err := replyHandler(client)(context.Background(), &mcp.GetPromptRequest{Params: &mcp.GetPromptParams{
		Arguments: map[string]string{argPeer: "@x", argMessageID: messageID},
	}})
	if err != nil {
		return "", err
	}

	text, _ := result.Messages[0].Content.(*mcp.TextContent)

	return text.Text, nil
}

func TestReplyPrompt_ReadsAroundTheMessage(t *testing.T) {
	client := &historyClient{}
	for id := 100; id > 0; id-- {
		client.msgs = append(client.msgs, telegram.Message{ID: id, Date: 1700000000, Text: "msg"})
	}

	for name, tt := range map[string]struct {
		target        string
		shown, hidden []string
	}{
		"older than the newest messages": {target: "50", shown: []string{"[45] ", "[50] ", "[55] "}, hidden: []string{"[100] ", "[20] "}},
		"the newest message":             {target: "100", shown: []string{"[95] ", "[100] "}, hidden: []string{"[50] "}},
		"the first message":              {target: "1", shown: []string{"[1] ", "[5] "}, hidden: []string{"[50] "}},
	} {
		out, err := getReplyPrompt(client, tt.target)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", name, err)
		}

		if !client.opts.SinglePage {
			t.Errorf("%s: history opts = %+v, want one page, or paging would fill up from older messages only", name, client.opts)
		}

		for _, want := range tt.shown {
			if !strings.Contains(out, want) {
				t.Errorf("%s: %q is missing from the prompt:\n%s", name, want, out)
			}
		}

		for _, extra := range tt.hidden {
			if strings.Contains(out, extra) {
				t.Errorf("%s: %q is far from the message but in the prompt", name, extra)
			}
		}
	}
}

// Asked to answer a message it was not shown, a model would make one up.
func TestReplyPrompt_FailsWithoutTheMessage(t *testing.T) {
	client := &historyClient{msgs: []telegram.Message{{ID: 7}, {ID: 5}}}

	const notANumber = "must be a positive number"

	for name, tt := range map[string]struct{ target, want string }{
		"no such message": {target: "6", want: errMessageNotShown.Error()},
		"not a number":    {target: "five", want: notANumber},
		"negative":        {target: "-5", want: notANumber},
		"zero":            {target: "0", want: notANumber},
	} {
		out, err := getReplyPrompt(client, tt.target)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want %q in it; prompt:\n%s", name, err, tt.want, out)
		}
	}
}

func TestHistoryPrompts_LeaveServiceMessagesOut(t *testing.T) {
	for name, handler := range map[string]func(telegram.Client) mcp.PromptHandler{
		promptReplyToMessage: replyHandler,
		promptSummarizeChat:  summarizeHandler,
	} {
		client := &historyClient{msgs: []telegram.Message{{ID: 5}}}

		_, err := handler(client)(context.Background(), &mcp.GetPromptRequest{Params: &mcp.GetPromptParams{
			Arguments: map[string]string{argPeer: "@x", "messageId": "5"},
		}})
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", name, err)
		}

		if client.opts.Limit == 0 || client.opts.IncludeService {
			t.Errorf("%s: history opts = %+v, want a read without service messages", name, client.opts)
		}
	}
}

func TestReplyPrompt_Definition(t *testing.T) {
	prompt := replyPrompt()
	if prompt.Name != "reply_to_message" {
		t.Errorf("Name = %q, want %q", prompt.Name, "reply_to_message")
	}

	if len(prompt.Arguments) != 2 {
		t.Fatalf("Arguments count = %d, want 2", len(prompt.Arguments))
	}

	if prompt.Arguments[0].Name != argPeer {
		t.Errorf("Arg[0].Name = %q, want %q", prompt.Arguments[0].Name, argPeer)
	}

	if prompt.Arguments[1].Name != "messageId" {
		t.Errorf("Arg[1].Name = %q, want %q", prompt.Arguments[1].Name, "messageId")
	}
}

func TestSummarizePrompt_Definition(t *testing.T) {
	prompt := summarizePrompt()
	if prompt.Name != "summarize_chat" {
		t.Errorf("Name = %q, want %q", prompt.Name, "summarize_chat")
	}

	if len(prompt.Arguments) != 1 {
		t.Fatalf("Arguments count = %d, want 1", len(prompt.Arguments))
	}

	if prompt.Arguments[0].Name != argPeer {
		t.Errorf("Arg[0].Name = %q, want %q", prompt.Arguments[0].Name, argPeer)
	}
}

func TestSearchAndReplyPrompt_Definition(t *testing.T) {
	prompt := searchAndReplyPrompt()
	if prompt.Name != "search_and_reply" {
		t.Errorf("Name = %q, want %q", prompt.Name, "search_and_reply")
	}

	if len(prompt.Arguments) != 2 {
		t.Fatalf("Arguments count = %d, want 2", len(prompt.Arguments))
	}

	if prompt.Arguments[0].Name != argPeer {
		t.Errorf("Arg[0].Name = %q, want %q", prompt.Arguments[0].Name, argPeer)
	}

	if prompt.Arguments[1].Name != "query" {
		t.Errorf("Arg[1].Name = %q, want %q", prompt.Arguments[1].Name, "query")
	}
}
