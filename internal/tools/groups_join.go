package tools

import (
	"context"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// GroupsJoinParams defines the parameters for the tg_groups_join tool.
type GroupsJoinParams struct {
	Peer string `json:"peer" jsonschema:"@username, t.me/ link, or numeric ID"`
}

// GroupsJoinResult is the output of the tg_groups_join tool.
type GroupsJoinResult struct {
	Output string `json:"output"`
}

// NewGroupsJoinHandler creates a handler for the tg_groups_join tool.
func NewGroupsJoinHandler(client telegram.Client) mcp.ToolHandlerFor[GroupsJoinParams, GroupsJoinResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params GroupsJoinParams,
	) (*mcp.CallToolResult, GroupsJoinResult, error) {
		if params.Peer == "" {
			return &mcp.CallToolResult{IsError: true}, GroupsJoinResult{},
				validationErr(ErrPeerRequired)
		}

		peer, err := client.ResolvePeer(ctx, params.Peer)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, GroupsJoinResult{},
				telegramErr("failed to resolve peer", err)
		}

		err = client.JoinGroup(ctx, peer)
		if alreadyDone(err, "USER_ALREADY_PARTICIPANT") {
			return nil, GroupsJoinResult{Output: "Already a member of " + params.Peer}, nil
		}

		if err != nil {
			return &mcp.CallToolResult{IsError: true}, GroupsJoinResult{},
				telegramErr("failed to join group", err)
		}

		return nil, GroupsJoinResult{
			Output: "Joined group " + params.Peer,
		}, nil
	}
}

// GroupsJoinTool returns the MCP tool definition for tg_groups_join.
func GroupsJoinTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "tg_groups_join",
		Description: "Join a public Telegram channel or supergroup by ID or @username",
		Annotations: idempotentAnnotations(),
	}
}
