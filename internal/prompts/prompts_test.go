package prompts

import (
	"context"
	"testing"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type historyClient struct {
	testutil.NoopClient

	opts telegram.HistoryOpts
}

func (client *historyClient) GetHistory(
	_ context.Context, _ telegram.InputPeer, opts telegram.HistoryOpts,
) ([]telegram.Message, int, bool, error) {
	client.opts = opts

	return nil, 0, false, nil
}

func TestHistoryPrompts_LeaveServiceMessagesOut(t *testing.T) {
	for name, handler := range map[string]func(telegram.Client) mcp.PromptHandler{
		promptReplyToMessage: replyHandler,
		promptSummarizeChat:  summarizeHandler,
	} {
		client := &historyClient{}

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
