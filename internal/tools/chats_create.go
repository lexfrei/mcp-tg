package tools

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ChatsCreateParams defines the parameters for the tg_chats_create tool.
type ChatsCreateParams struct {
	Title     string   `json:"title"               jsonschema:"Title for the new chat or channel"`
	IsChannel *bool    `json:"isChannel,omitempty" jsonschema:"Create a channel instead of a group"`
	UserPeers []string `json:"userPeers,omitempty" jsonschema:"Group members as @usernames or numeric IDs; not allowed with isChannel"`
}

// ChatsCreateResult is the output of the tg_chats_create tool.
type ChatsCreateResult struct {
	Title string `json:"title"`
	Type  string `json:"type"`
	// MissingInvitees are the userPeers Telegram did not add.
	MissingInvitees []string `json:"missingInvitees,omitempty"`
	Output          string   `json:"output"`
}

// NewChatsCreateHandler creates a handler for the tg_chats_create tool.
func NewChatsCreateHandler(client telegram.Client) mcp.ToolHandlerFor[ChatsCreateParams, ChatsCreateResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params ChatsCreateParams,
	) (*mcp.CallToolResult, ChatsCreateResult, error) {
		if params.Title == "" {
			return &mcp.CallToolResult{IsError: true}, ChatsCreateResult{},
				validationErr(ErrTitleRequired)
		}

		isChannel := deref(params.IsChannel)
		if isChannel && len(params.UserPeers) > 0 {
			return &mcp.CallToolResult{IsError: true}, ChatsCreateResult{},
				validationErr(ErrChannelWithUsers)
		}

		users, err := resolveUserPeers(ctx, client, params.UserPeers)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChatsCreateResult{},
				telegramErr("failed to resolve user peers", err)
		}

		info, missingIDs, err := client.CreateChat(ctx, params.Title, users, isChannel)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, ChatsCreateResult{},
				telegramErr("failed to create chat", err)
		}

		chatType := peerGroup
		if isChannel {
			chatType = peerChannel
		}

		title := params.Title
		if info != nil && info.Title != "" {
			title = info.Title
		}

		missing := missingInvitees(missingIDs, users, params.UserPeers)

		return nil, ChatsCreateResult{
			Title:           title,
			Type:            chatType,
			MissingInvitees: missing,
			Output:          createdOutput(chatType, title, distinctUsers(users), missing),
		}, nil
	}
}

// createdOutput is the text result of tg_chats_create.
func createdOutput(chatType, title string, requested int, missing []string) string {
	output := fmt.Sprintf("Created %s %q with %d invited user(s)", chatType, title, requested-len(missing))
	if len(missing) > 0 {
		output += "; Telegram did not add " + strings.Join(missing, ", ") +
			", usually because of their privacy settings or a Premium requirement"
	}

	return output
}

// distinctUsers counts the users behind peers, which may name one twice.
func distinctUsers(peers []telegram.InputPeer) int {
	ids := make(map[int64]bool, len(peers))
	for _, peer := range peers {
		ids[peer.ID] = true
	}

	return len(ids)
}

// missingInvitees names the users Telegram did not add as the caller named them.
func missingInvitees(ids []int64, peers []telegram.InputPeer, names []string) []string {
	missing := make([]string, 0, len(ids))

	for _, id := range ids {
		name := strconv.FormatInt(id, 10)

		idx := slices.IndexFunc(peers, func(peer telegram.InputPeer) bool { return peer.ID == id })
		if idx >= 0 {
			name = names[idx]
		}

		missing = append(missing, name)
	}

	return missing
}

// resolveUserPeers resolves a list of user identifier strings to InputPeer slices.
func resolveUserPeers(ctx context.Context, client telegram.Client, identifiers []string) ([]telegram.InputPeer, error) {
	peers := make([]telegram.InputPeer, 0, len(identifiers))

	for _, ident := range identifiers {
		peer, err := client.ResolvePeer(ctx, ident)
		if err != nil {
			return nil, fmt.Errorf("resolving %q: %w", ident, err)
		}

		peers = append(peers, peer)
	}

	return peers, nil
}

// ChatsCreateTool returns the MCP tool definition for tg_chats_create.
func ChatsCreateTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "tg_chats_create",
		Description: "Create a new Telegram group or channel. Users can be invited to a group only",
		Annotations: writeAnnotations(),
	}
}
