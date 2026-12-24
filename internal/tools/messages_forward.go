package tools

import (
	"context"
	"fmt"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MessagesForwardParams defines the parameters for the tg_messages_forward tool.
type MessagesForwardParams struct {
	FromPeer string  `json:"fromPeer"         jsonschema:"Source: @username, t.me/ link, or numeric ID"`
	ToPeer   string  `json:"toPeer"           jsonschema:"Destination: @username, t.me/ link, or numeric ID"`
	IDs      []int   `json:"ids"              jsonschema:"Message IDs to forward"`
	SendAs   *string `json:"sendAs,omitempty" jsonschema:"Forward as this channel; see tg_chats_get_send_as. Omit to use the chat default"`
}

// MessagesForwardResult is the output of the tg_messages_forward tool.
type MessagesForwardResult struct {
	Forwarded int           `json:"forwarded"`
	Messages  []MessageItem `json:"messages"`
	Output    string        `json:"output"`
}

// NewMessagesForwardHandler creates a handler for the tg_messages_forward tool.
func NewMessagesForwardHandler(client telegram.Client) mcp.ToolHandlerFor[MessagesForwardParams, MessagesForwardResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params MessagesForwardParams,
	) (*mcp.CallToolResult, MessagesForwardResult, error) {
		if params.FromPeer == "" || params.ToPeer == "" {
			return &mcp.CallToolResult{IsError: true}, MessagesForwardResult{},
				validationErr(ErrPeerRequired)
		}

		if len(params.IDs) == 0 {
			return &mcp.CallToolResult{IsError: true}, MessagesForwardResult{},
				validationErr(ErrMessageIDRequired)
		}

		idErr := validateIDCount(params.IDs)
		if idErr != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesForwardResult{},
				validationErr(idErr)
		}

		from, err := client.ResolvePeer(ctx, params.FromPeer)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesForwardResult{},
				telegramErr("failed to resolve source peer", err)
		}

		dest, err := client.ResolvePeer(ctx, params.ToPeer)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesForwardResult{},
				telegramErr("failed to resolve destination peer", err)
		}

		sendAs, err := resolveSendAs(ctx, client, deref(params.SendAs))
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesForwardResult{}, err
		}

		msgs, err := client.ForwardMessages(ctx, from, dest, params.IDs, sendAs)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesForwardResult{},
				sendErr("failed to forward messages", err, sendAs)
		}

		return nil, MessagesForwardResult{
			Forwarded: len(msgs),
			Messages:  messagesToItems(msgs),
			Output:    fmt.Sprintf("Forwarded %d message(s)", len(msgs)),
		}, nil
	}
}

// MessagesForwardTool returns the MCP tool definition for tg_messages_forward.
func MessagesForwardTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "tg_messages_forward",
		Description: "Forward messages from one Telegram chat to another",
		Annotations: writeAnnotations(),
	}
}
