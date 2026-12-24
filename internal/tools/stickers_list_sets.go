package tools

import (
	"context"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	stickerSourceInstalled = "installed"
	stickerSourceFeatured  = "featured"
)

// StickersListSetsParams defines the parameters for the tg_stickers_list_sets tool.
type StickersListSetsParams struct {
	Type   string `json:"type,omitempty"   jsonschema:"Kind of set: stickers (default) or custom_emoji, for custom emoji packs"`
	Source string `json:"source,omitempty" jsonschema:"installed (default): sets this account has added; featured: sets Telegram showcases"`
}

// StickersListSetsResult is the output of the tg_stickers_list_sets tool.
type StickersListSetsResult struct {
	Count  int              `json:"count"`
	Sets   []StickerSetItem `json:"sets"`
	Output string           `json:"output"`
}

// NewStickersListSetsHandler creates a handler for the tg_stickers_list_sets tool.
func NewStickersListSetsHandler(client telegram.Client) mcp.ToolHandlerFor[StickersListSetsParams, StickersListSetsResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params StickersListSetsParams,
	) (*mcp.CallToolResult, StickersListSetsResult, error) {
		kind, err := stickerKind(params.Type)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, StickersListSetsResult{}, validationErr(err)
		}

		switch params.Source {
		case "", stickerSourceInstalled, stickerSourceFeatured:
		default:
			return &mcp.CallToolResult{IsError: true}, StickersListSetsResult{}, validationErr(ErrInvalidStickerSource)
		}

		sets, err := client.ListStickerSets(ctx, kind, params.Source == stickerSourceFeatured)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, StickersListSetsResult{},
				telegramErr("failed to list sticker sets", err)
		}

		return nil, StickersListSetsResult{
			Count:  len(sets),
			Sets:   stickerSetsToItems(sets),
			Output: formatStickerSets(sets),
		}, nil
	}
}

// StickersListSetsTool returns the MCP tool definition for tg_stickers_list_sets.
func StickersListSetsTool() *mcp.Tool {
	schema := inputSchemaWithEnum[StickersListSetsParams]("type", stickerKindEnum())
	schema.Properties["source"].Enum = []any{stickerSourceInstalled, stickerSourceFeatured}

	return &mcp.Tool{
		Name:        "tg_stickers_list_sets",
		Description: "List the sticker sets or custom emoji packs this account has installed, or the ones Telegram features",
		InputSchema: schema,
		Annotations: readOnlyAnnotations(),
	}
}
