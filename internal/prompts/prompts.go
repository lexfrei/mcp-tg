// Package prompts provides MCP prompt templates for common Telegram operations.
package prompts

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	defaultContextMessages = 10
	replyContextRadius     = 10
)

var errMessageNotShown = errors.New("not found in the chat, or a service message, which this prompt leaves out")

// Argument and prompt names. Pulled into constants because the same names
// are referenced in the prompt definitions and in the handlers; keeping
// them in sync via a shared symbol prevents typos.
const (
	promptReplyToMessage  = "reply_to_message"
	promptSummarizeChat   = "summarize_chat"
	promptSearchAndReply  = "search_and_reply"
	argPeer               = "peer"
	argMessageID          = "messageId"
	argQuery              = "query"
	argPeerDescription    = "Chat ID or @username"
	promptMessageRoleUser = "user"
)

// Register adds all Telegram prompts to the MCP server.
func Register(server *mcp.Server, client telegram.Client) {
	server.AddPrompt(replyPrompt(), replyHandler(client))
	server.AddPrompt(summarizePrompt(), summarizeHandler(client))
	server.AddPrompt(searchAndReplyPrompt(), searchAndReplyHandler(client))
}

func replyPrompt() *mcp.Prompt {
	return &mcp.Prompt{
		Name:        promptReplyToMessage,
		Description: "Get context around a message to compose a reply",
		Arguments: []*mcp.PromptArgument{
			{Name: argPeer, Description: argPeerDescription, Required: true},
			{Name: argMessageID, Description: "Message ID to reply to", Required: true},
		},
	}
}

func summarizePrompt() *mcp.Prompt {
	return &mcp.Prompt{
		Name:        promptSummarizeChat,
		Description: "Get recent messages from a chat for summarization",
		Arguments: []*mcp.PromptArgument{
			{Name: argPeer, Description: argPeerDescription, Required: true},
		},
	}
}

func searchAndReplyPrompt() *mcp.Prompt {
	return &mcp.Prompt{
		Name:        promptSearchAndReply,
		Description: "Search for messages and prepare to reply",
		Arguments: []*mcp.PromptArgument{
			{Name: argPeer, Description: argPeerDescription, Required: true},
			{Name: argQuery, Description: "Search query", Required: true},
		},
	}
}

func replyHandler(client telegram.Client) mcp.PromptHandler {
	return func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		peerStr := req.Params.Arguments["peer"]
		msgIDStr := req.Params.Arguments["messageId"]

		if peerStr == "" || msgIDStr == "" {
			return nil, errors.New("peer and messageId are required")
		}

		msgID, err := strconv.Atoi(msgIDStr)
		if err != nil || msgID <= 0 {
			return nil, errors.Newf("messageId must be a positive number, got %q", msgIDStr)
		}

		peer, err := client.ResolvePeer(ctx, peerStr)
		if err != nil {
			return nil, errors.Wrap(err, "resolving peer")
		}

		msgs, err := messagesAround(ctx, client, peer, msgID)
		if err != nil {
			return nil, err
		}

		var buf strings.Builder

		fmt.Fprintf(&buf, "Messages around message %d in %s:\n\n", msgID, peerStr)

		buf.WriteString(tools.FormatMessageList(msgs))

		fmt.Fprintf(&buf, "\nPlease compose a reply to message %s.", msgIDStr)

		return &mcp.GetPromptResult{
			Description: "Reply to message " + msgIDStr + " in " + peerStr,
			Messages: []*mcp.PromptMessage{
				{Role: promptMessageRoleUser, Content: &mcp.TextContent{Text: buf.String()}},
			},
		}, nil
	}
}

// messagesAround reads the messages on both sides of msgID and fails when
// msgID itself is not among them: a prompt to answer a message it does not show
// invites a made-up reply.
func messagesAround(
	ctx context.Context, client telegram.Client, peer telegram.InputPeer, msgID int,
) ([]telegram.Message, error) {
	msgs, _, _, err := client.GetHistory(ctx, peer, telegram.HistoryOpts{
		Limit: 2*replyContextRadius + 1, OffsetID: msgID + replyContextRadius, SinglePage: true,
	})
	if err != nil {
		return nil, errors.Wrap(err, "getting message context")
	}

	if !slices.ContainsFunc(msgs, func(msg telegram.Message) bool { return msg.ID == msgID }) {
		return nil, errors.Wrapf(errMessageNotShown, "message %d", msgID)
	}

	return msgs, nil
}

func summarizeHandler(client telegram.Client) mcp.PromptHandler {
	return func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		peerStr := req.Params.Arguments["peer"]
		if peerStr == "" {
			return nil, errors.New("peer is required")
		}

		peer, err := client.ResolvePeer(ctx, peerStr)
		if err != nil {
			return nil, errors.Wrap(err, "resolving peer")
		}

		msgs, _, _, err := client.GetHistory(ctx, peer, telegram.HistoryOpts{Limit: 100})
		if err != nil {
			return nil, errors.Wrap(err, "getting messages")
		}

		var buf strings.Builder

		fmt.Fprintf(&buf, "Recent messages in %s:\n\n", peerStr)

		buf.WriteString(tools.FormatMessageList(msgs))

		buf.WriteString("\nPlease summarize this conversation.")

		return &mcp.GetPromptResult{
			Description: "Summarize conversation in " + peerStr,
			Messages: []*mcp.PromptMessage{
				{Role: promptMessageRoleUser, Content: &mcp.TextContent{Text: buf.String()}},
			},
		}, nil
	}
}

func searchAndReplyHandler(client telegram.Client) mcp.PromptHandler {
	return func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		peerStr := req.Params.Arguments["peer"]
		query := req.Params.Arguments["query"]

		if peerStr == "" || query == "" {
			return nil, errors.New("peer and query are required")
		}

		peer, err := client.ResolvePeer(ctx, peerStr)
		if err != nil {
			return nil, errors.Wrap(err, "resolving peer")
		}

		msgs, _, err := client.SearchMessages(ctx, peer, query, telegram.SearchOpts{Limit: defaultContextMessages})
		if err != nil {
			return nil, errors.Wrap(err, "searching messages")
		}

		var buf strings.Builder

		fmt.Fprintf(&buf, "Search results for %q in %s:\n\n", query, peerStr)

		buf.WriteString(tools.FormatMessageList(msgs))

		buf.WriteString("\nPlease compose a reply based on these search results.")

		return &mcp.GetPromptResult{
			Description: "Search and reply in " + peerStr,
			Messages: []*mcp.PromptMessage{
				{Role: promptMessageRoleUser, Content: &mcp.TextContent{Text: buf.String()}},
			},
		}, nil
	}
}
