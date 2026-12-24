package tools

import (
	"context"
	"strings"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ChatsSetUsernameParams defines the parameters for the tg_chats_set_username tool.
type ChatsSetUsernameParams struct {
	Peer     string `json:"peer"     jsonschema:"Channel or supergroup: @username, t.me/ link, or numeric ID"`
	Username string `json:"username" jsonschema:"New public username, leading @ optional; an empty string removes the editable username"`
}

// ChatsSetUsernameResult is the output of the tg_chats_set_username tool.
type ChatsSetUsernameResult struct {
	Peer     string `json:"peer"`
	Username string `json:"username"`
	Output   string `json:"output"`
}

// NewChatsSetUsernameHandler creates a handler for the tg_chats_set_username tool.
func NewChatsSetUsernameHandler(
	client telegram.Client,
) mcp.ToolHandlerFor[ChatsSetUsernameParams, ChatsSetUsernameResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params ChatsSetUsernameParams,
	) (*mcp.CallToolResult, ChatsSetUsernameResult, error) {
		if params.Peer == "" {
			return &mcp.CallToolResult{IsError: true}, ChatsSetUsernameResult{},
				validationErr(ErrPeerRequired)
		}

		username := strings.TrimPrefix(params.Username, "@")
		if username == "" && params.Username != "" {
			return &mcp.CallToolResult{IsError: true}, ChatsSetUsernameResult{},
				validationErr(ErrBareAtUsername)
		}

		peer, err := client.ResolvePeer(ctx, params.Peer)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChatsSetUsernameResult{},
				telegramErr("failed to resolve peer", err)
		}

		err = client.SetChatUsername(ctx, peer, username)
		if err != nil && !alreadyDone(err, "USERNAME_NOT_MODIFIED", "CHAT_NOT_MODIFIED") {
			return &mcp.CallToolResult{IsError: true}, ChatsSetUsernameResult{},
				groupErr("failed to set the public username", err)
		}

		// Worded as the state, which holds whether this call changed it or a
		// repeat found it already so.
		output := params.Peer + " has no editable username"
		if username != "" {
			output = "Public username of " + params.Peer + " is @" + username
		}

		return nil, ChatsSetUsernameResult{
			Peer:     params.Peer,
			Username: username,
			Output:   output,
		}, nil
	}
}

// ChatsSetUsernameTool returns the MCP tool definition for tg_chats_set_username.
func ChatsSetUsernameTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_chats_set_username",
		Description: "Set or remove the public @username of a Telegram channel or supergroup this account owns. " +
			"An empty username removes the editable username; collectible usernames stay active. " +
			"The old username stops resolving at once and anyone may take it",
		Annotations: destructiveAnnotations(),
	}
}
