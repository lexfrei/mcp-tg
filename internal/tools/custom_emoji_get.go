package tools

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ErrCustomEmojiIDsRequired is returned when a custom emoji lookup gets no ids.
var ErrCustomEmojiIDsRequired = errors.New("ids is required")

// ErrTooManyCustomEmojiIDs is returned when a custom emoji lookup gets more
// ids than one request may carry.
var ErrTooManyCustomEmojiIDs = errors.New("ids must not hold more than " + strconv.Itoa(telegram.MaxCustomEmojiIDs))

// ErrInvalidCustomEmojiID is returned for a custom emoji id that is not a
// positive decimal integer.
var ErrInvalidCustomEmojiID = errors.New("a custom emoji id must be a positive decimal integer string")

// CustomEmojiGetParams defines the parameters for the tg_custom_emoji_get tool.
type CustomEmojiGetParams struct {
	IDs []string `json:"ids" jsonschema:"Custom emoji document IDs as decimal strings, up to 200"`
}

// CustomEmojiGetResult is the output of the tg_custom_emoji_get tool.
type CustomEmojiGetResult struct {
	Count       int           `json:"count"`
	CustomEmoji []StickerItem `json:"customEmoji"`
	NotFound    []string      `json:"notFound,omitempty" jsonschema:"Requested ids Telegram returned nothing or an ordinary sticker for"`
	Output      string        `json:"output"`
}

// NewCustomEmojiGetHandler creates a handler for the tg_custom_emoji_get tool.
func NewCustomEmojiGetHandler(client telegram.Client) mcp.ToolHandlerFor[CustomEmojiGetParams, CustomEmojiGetResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params CustomEmojiGetParams,
	) (*mcp.CallToolResult, CustomEmojiGetResult, error) {
		ids, err := parseCustomEmojiIDs(params.IDs)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, CustomEmojiGetResult{}, validationErr(err)
		}

		found, err := client.GetCustomEmoji(ctx, ids)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, CustomEmojiGetResult{},
				telegramErr("failed to get custom emoji", err)
		}

		notFound := missingCustomEmoji(ids, found)

		var buf strings.Builder

		writeStickers(&buf, found)

		if len(notFound) > 0 {
			fmt.Fprintf(&buf, "Not found: %s\n", strings.Join(notFound, ", "))
		}

		return nil, CustomEmojiGetResult{
			Count:       len(found),
			CustomEmoji: stickersToItems(found),
			NotFound:    notFound,
			Output:      buf.String(),
		}, nil
	}
}

// parseCustomEmojiIDs converts the ids, keeping the first of each repeated one.
func parseCustomEmojiIDs(values []string) ([]int64, error) {
	if len(values) == 0 {
		return nil, ErrCustomEmojiIDsRequired
	}

	if len(values) > telegram.MaxCustomEmojiIDs {
		return nil, ErrTooManyCustomEmojiIDs
	}

	ids := make([]int64, 0, len(values))

	for _, value := range values {
		docID, err := strconv.ParseInt(value, 10, 64)
		if err != nil || docID <= 0 {
			return nil, errors.Wrapf(ErrInvalidCustomEmojiID, "%q", value)
		}

		if !slices.Contains(ids, docID) {
			ids = append(ids, docID)
		}
	}

	return ids, nil
}

func missingCustomEmoji(ids []int64, found []telegram.Sticker) []string {
	var missing []string

	for _, docID := range ids {
		if !slices.ContainsFunc(found, func(emoji telegram.Sticker) bool { return emoji.FileID == docID }) {
			missing = append(missing, strconv.FormatInt(docID, 10))
		}
	}

	return missing
}

// CustomEmojiGetTool returns the MCP tool definition for tg_custom_emoji_get.
func CustomEmojiGetTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_custom_emoji_get",
		Description: "Look up custom emoji by document id: the customEmojiId of a message entity, or the number in a " +
			"custom:<id> reaction. Returns the plain emoji each one stands for and whether non-Premium users can send it",
		Annotations: readOnlyAnnotations(),
	}
}
