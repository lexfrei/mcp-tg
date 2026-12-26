package tools

import (
	"context"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MessagesGetParams defines the parameters for the tg_messages_get tool.
type MessagesGetParams struct {
	Peer           string `json:"peer"                     jsonschema:"@username, t.me/ link, or numeric ID"`
	IDs            []int  `json:"ids"                      jsonschema:"Message IDs to retrieve"`
	Format         string `json:"format,omitempty"         jsonschema:"Output shape: full (default), json (messages only), text (output only)"`
	ResolveReplies *bool  `json:"resolveReplies,omitempty" jsonschema:"Fetch parent message text for replies (default false, extra API call)"`

	IncludeMarkdown *bool `json:"includeMarkdown,omitempty" jsonschema:"Add textMarkdown: text as commonmark, to send again (default false)"`
}

// MessagesGetResult is the output of the tg_messages_get tool.
type MessagesGetResult struct {
	Count        int               `json:"count"`
	Participants []ParticipantItem `json:"participants,omitempty"`
	Messages     []MessageItem     `json:"messages,omitempty"`
	Output       string            `json:"output,omitempty"`
}

// NewMessagesGetHandler creates a handler for the tg_messages_get tool.
func NewMessagesGetHandler(client telegram.Client) mcp.ToolHandlerFor[MessagesGetParams, MessagesGetResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params MessagesGetParams,
	) (*mcp.CallToolResult, MessagesGetResult, error) {
		if params.Peer == "" {
			return &mcp.CallToolResult{IsError: true}, MessagesGetResult{},
				validationErr(ErrPeerRequired)
		}

		if len(params.IDs) == 0 {
			return &mcp.CallToolResult{IsError: true}, MessagesGetResult{},
				validationErr(ErrMessageIDRequired)
		}

		idErr := validateIDCount(params.IDs)
		if idErr != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesGetResult{},
				validationErr(idErr)
		}

		peer, err := client.ResolvePeer(ctx, params.Peer)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesGetResult{},
				telegramErr("failed to resolve peer", err)
		}

		msgs, err := client.GetMessages(ctx, peer, params.IDs)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesGetResult{},
				telegramErr("failed to get messages", err)
		}

		items := messagesToItems(msgs)

		if shouldResolveReplies(params.ResolveReplies, params.Format) {
			resolveReplyParents(ctx, client, peer, items, msgs)
		}

		addTextMarkdown(params.IncludeMarkdown, params.Format, items, msgs)

		result := buildMessagesGetResult(msgs, items)
		result.Messages = messagesForFormat(params.Format, result.Messages)
		result.Output = outputForFormat(params.Format, result.Output)

		return nil, result, nil
	}
}

func buildMessagesGetResult(msgs []telegram.Message, items []MessageItem) MessagesGetResult {
	return MessagesGetResult{
		Count:        len(msgs),
		Participants: participantsFromMessages(msgs),
		Messages:     items,
		Output:       formatMessages(msgs),
	}
}

// MessagesGetTool returns the MCP tool definition for tg_messages_get.
func MessagesGetTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "tg_messages_get",
		Description: "Get specific messages by their IDs from a Telegram chat",
		InputSchema: inputSchemaWithEnum[MessagesGetParams]("format", formatEnum()),
		Annotations: readOnlyAnnotations(),
	}
}
