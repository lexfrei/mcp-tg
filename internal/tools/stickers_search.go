package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// StickersSearchParams defines the parameters for the tg_stickers_search tool.
type StickersSearchParams struct {
	Query string `json:"query"          jsonschema:"Search query for sticker sets"`
	Type  string `json:"type,omitempty" jsonschema:"Kind of set: stickers (default) or custom_emoji, for custom emoji packs"`
}

// StickersSearchResult is the output of the tg_stickers_search tool.
type StickersSearchResult struct {
	Count  int              `json:"count"`
	Sets   []StickerSetItem `json:"sets"`
	Output string           `json:"output"`
}

// NewStickersSearchHandler creates a handler for the tg_stickers_search tool.
func NewStickersSearchHandler(client telegram.Client) mcp.ToolHandlerFor[StickersSearchParams, StickersSearchResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params StickersSearchParams,
	) (*mcp.CallToolResult, StickersSearchResult, error) {
		if params.Query == "" {
			return &mcp.CallToolResult{IsError: true}, StickersSearchResult{},
				validationErr(ErrQueryRequired)
		}

		kind, err := stickerKind(params.Type)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, StickersSearchResult{}, validationErr(err)
		}

		sets, err := client.SearchStickerSets(ctx, kind, params.Query)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, StickersSearchResult{},
				telegramErr("failed to search sticker sets", err)
		}

		return nil, StickersSearchResult{
			Count:  len(sets),
			Sets:   stickerSetsToItems(sets),
			Output: formatStickerSets(sets),
		}, nil
	}
}

func formatStickerSets(sets []telegram.StickerSet) string {
	var buf strings.Builder

	for _, set := range sets {
		fmt.Fprintf(&buf, "[%s] %s (%d stickers)\n", set.Name, set.Title, set.Count)
	}

	return buf.String()
}

// stickerKindEnum locks a tool's type schema property to the known kinds.
func stickerKindEnum() []any {
	return []any{string(telegram.StickerKindSticker), string(telegram.StickerKindCustomEmoji)}
}

func stickerKind(value string) (telegram.StickerKind, error) {
	switch kind := telegram.StickerKind(value); kind {
	case "":
		return telegram.StickerKindSticker, nil
	case telegram.StickerKindSticker, telegram.StickerKindCustomEmoji:
		return kind, nil
	default:
		return "", ErrInvalidStickerType
	}
}

// StickersSearchTool returns the MCP tool definition for tg_stickers_search.
func StickersSearchTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "tg_stickers_search",
		Description: "Search for Telegram sticker sets, or custom emoji packs with type custom_emoji, by keyword",
		InputSchema: inputSchemaWithEnum[StickersSearchParams]("type", stickerKindEnum()),
		Annotations: readOnlyAnnotations(),
	}
}
