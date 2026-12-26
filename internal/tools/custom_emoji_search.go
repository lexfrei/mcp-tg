package tools

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ErrQueryOrEmojiRequired is returned when a custom emoji search names
// nothing to look for.
var ErrQueryOrEmojiRequired = errors.New("query or emoji is required")

// ErrCustomEmojiLimit is returned when a custom emoji search asks for more
// than one page holds.
var ErrCustomEmojiLimit = errors.New("limit must not exceed " + strconv.Itoa(telegram.MaxCustomEmojiSearch))

// CustomEmojiSearchParams defines the parameters for the tg_custom_emoji_search tool.
type CustomEmojiSearchParams struct {
	Query  string `json:"query,omitempty"  jsonschema:"Keywords; needed unless emoji is given"`
	Emoji  string `json:"emoji,omitempty"  jsonschema:"Plain emoji to match, several separated by spaces; needed unless query is given"`
	Limit  *int   `json:"limit,omitempty"  jsonschema:"Page size, up to 100 (default 100)"`
	Offset *int   `json:"offset,omitempty" jsonschema:"nextOffset from the previous page"`
}

// CustomEmojiSearchResult is the output of the tg_custom_emoji_search tool.
type CustomEmojiSearchResult struct {
	Count       int           `json:"count"`
	CustomEmoji []StickerItem `json:"customEmoji"`
	NextOffset  int           `json:"nextOffset,omitempty"`
	Output      string        `json:"output"`
}

// NewCustomEmojiSearchHandler creates a handler for the tg_custom_emoji_search tool.
func NewCustomEmojiSearchHandler(
	client telegram.Client,
) mcp.ToolHandlerFor[CustomEmojiSearchParams, CustomEmojiSearchResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params CustomEmojiSearchParams,
	) (*mcp.CallToolResult, CustomEmojiSearchResult, error) {
		search := telegram.CustomEmojiSearch{
			Query:  strings.TrimSpace(params.Query),
			Emoji:  strings.TrimSpace(params.Emoji),
			Limit:  deref(params.Limit),
			Offset: deref(params.Offset),
		}

		err := validateCustomEmojiSearch(search)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, CustomEmojiSearchResult{}, validationErr(err)
		}

		page, err := client.SearchCustomEmoji(ctx, search)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, CustomEmojiSearchResult{},
				telegramErr("failed to search custom emoji", err)
		}

		var buf strings.Builder

		fmt.Fprintf(&buf, "Found %d custom emoji\n", len(page.Emoji))
		writeStickers(&buf, page.Emoji)

		return nil, CustomEmojiSearchResult{
			Count:       len(page.Emoji),
			CustomEmoji: stickersToItems(page.Emoji),
			NextOffset:  page.NextOffset,
			Output:      buf.String(),
		}, nil
	}
}

func validateCustomEmojiSearch(search telegram.CustomEmojiSearch) error {
	if search.Query == "" && search.Emoji == "" {
		return ErrQueryOrEmojiRequired
	}

	if search.Limit > telegram.MaxCustomEmojiSearch {
		return ErrCustomEmojiLimit
	}

	if search.Offset < 0 {
		return ErrNegativeOffset
	}

	return validateLimit(search.Limit)
}

// CustomEmojiSearchTool returns the MCP tool definition for tg_custom_emoji_search.
func CustomEmojiSearchTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_custom_emoji_search",
		Description: "Search single custom emoji by keywords, by plain emoji, or both. The id of a result goes into " +
			"commonmark or markdownv2 text as ![🤖](tg://emoji?id=<id>), " +
			"into html text as <tg-emoji emoji-id=\"<id>\">🤖</tg-emoji>, and into a reaction as custom:<id>. " +
			"When the result carries nextOffset, pass it back as offset to get the next page",
		Annotations: readOnlyAnnotations(),
	}
}
