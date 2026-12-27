package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type noParams struct{}

// callUnder registers handler through AddTool under policy and calls it.
func callUnder[Out any](t *testing.T, policy ToolPolicy, handler mcp.ToolHandlerFor[noParams, Out]) *mcp.CallToolResult {
	t.Helper()

	server := mcp.NewServer(&mcp.Implementation{Name: "companions", Version: "0"}, nil)
	AddTool(server, NewRegistry(policy), nil, &mcp.Tool{Name: "tg_server_version"}, handler)

	ctx := context.Background()
	clientSide, serverSide := mcp.NewInMemoryTransports()

	_, err := server.Connect(ctx, serverSide, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}

	session, err := mcp.NewClient(&mcp.Implementation{Name: "companions", Version: "0"}, nil).Connect(ctx, clientSide, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}

	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "tg_server_version"})
	if err != nil {
		t.Fatalf("call: %v", err)
	}

	return result
}

// failureText calls a tool that fails with failure under policy and returns
// what the model would read.
func failureText(t *testing.T, policy ToolPolicy, failure error) string {
	t.Helper()

	result := callUnder(t, policy,
		func(context.Context, *mcp.CallToolRequest, noParams) (*mcp.CallToolResult, any, error) {
			return nil, nil, failure
		})

	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok || !result.IsError {
		t.Fatalf("result = %+v, want a text error", result)
	}

	return text.Text
}

func TestToolErrors_NameTheCompanionOnlyWhenRegistered(t *testing.T) {
	identity := sendAsChannel()

	for companion, failures := range map[string][]error{
		"tg_stickers_get_set": {telegram.ErrStickerNotCached, ErrInvalidStickerFileID},
		"tg_inline_query":     {ErrQueryIDRequired},
		"tg_groups_invite_link_create": {
			telegram.ErrNoPrimaryInviteLink, telegram.ErrInviteLinkIsJoinRequestOnly,
		},
		"tg_groups_upgrade":           {telegram.ErrFolderLinkBasicGroup},
		"tg_folders_invite_link_list": {telegram.ErrFolderLinkNotFound, telegram.ErrFolderLinkNotRevoked},
		"tg_folders_delete":           {telegram.ErrFolderNotShared},
		"tg_folders_invite_check":     {ErrChatNotInFolderLink},
		"tg_media_download":           {telegram.ErrViewTooLarge},
		"tg_dialogs_list":             {telegram.ErrNoChatInReply, ErrFromUnresolved},
		"tg_formatting_help": {
			validateTextMarkup("plain", false, "a **b** c"),
			validateTextMarkup("commonmark", false, "[a](mailto:a@example.com)"),
			validateTextMarkup("markdownv2", false, "a."),
			validateTextMarkup("html", false, "<b>a"),
		},
		"tg_privacy_get":        {ErrPrivacyExceptionUnresolved},
		"tg_groups_members_add": {ErrChannelWithUsers},
		"tg_chats_get_send_as": {
			ErrSendAsUnresolved,
			sendErr("failed to send", errors.New("rpc error code 400: CHAT_ADMIN_REQUIRED"), &identity),
			// The chat's saved identity is refused with no sendAs in the call.
			sendErr("failed to send", errors.New("rpc error code 400: SEND_AS_PEER_INVALID"), nil),
			telegramErr("failed to send", errors.New("rpc error code 400: SEND_AS_PEER_INVALID")),
		},
	} {
		for _, failure := range failures {
			// Handlers wrap the sentinel on the way out.
			wrapped := validationErr(errors.Wrap(failure, "context"))

			if got := failureText(t, ToolPolicy{}, wrapped); !strings.Contains(got, companion) {
				t.Errorf("error %q does not name %s", got, companion)
			}

			without := NewToolPolicy(false, nil, []string{companion}, false)
			if got := failureText(t, without, wrapped); strings.Contains(got, companion) {
				t.Errorf("error %q names %s, which is disabled", got, companion)
			}
		}
	}
}

func TestMessagesWaitHint_FollowsThePolicy(t *testing.T) {
	truncated := func(context.Context, *mcp.CallToolRequest, noParams) (*mcp.CallToolResult, MessagesWaitResult, error) {
		return nil, MessagesWaitResult{Truncated: true, Output: "older ones were not read"}, nil
	}

	for _, disabled := range [][]string{nil, {"tg_messages_list"}} {
		result := callUnder(t, NewToolPolicy(false, nil, disabled, false), truncated)

		got, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}

		if names := strings.Contains(string(got), "tg_messages_list"); names != (disabled == nil) {
			t.Errorf("result %s with %v disabled: names the history tool = %v", got, disabled, names)
		}
	}
}

// The message about skipped messages comes first: the companion's name adds
// nothing before the reader knows why history is mentioned.
func TestMessagesWaitHint_FollowsThePagingSentence(t *testing.T) {
	page := &NewMessagePage{Oldest: 5, Newest: 9, Truncated: true}
	result := buildMessagesWaitResult(page, false)
	paging, rest, _ := strings.Cut(result.Output, "\n")

	result.addCompanionHint(NewRegistry(ToolPolicy{}))

	if want := paging + "\ntg_messages_list reads the history.\n" + rest; result.Output != want {
		t.Errorf("output = %q, want %q", result.Output, want)
	}
}
