// Package completions provides MCP completion handlers for argument autocompletion.
package completions

import (
	"context"
	"strings"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxCompletions = 20

// NewHandler returns a CompletionHandler that provides peer autocompletion
// by searching the user's dialogs.
func NewHandler(client telegram.Client) func(context.Context, *mcp.CompleteRequest) (*mcp.CompleteResult, error) {
	cache := newListingCache(client)

	return func(ctx context.Context, req *mcp.CompleteRequest) (*mcp.CompleteResult, error) {
		if req.Params.Argument.Name != "peer" {
			return &mcp.CompleteResult{}, nil
		}

		listing, err := cache.get(ctx)
		if err != nil {
			return &mcp.CompleteResult{}, nil //nolint:nilerr // gracefully degrade on error.
		}

		completion := matchDialogs(listing.Dialogs, req.Params.Argument.Value)
		completion.HasMore = completion.HasMore || listing.HasMore

		return &mcp.CompleteResult{Completion: completion}, nil
	}
}

// matchDialogs keeps the listing's order and matches on username or title; an
// empty prefix matches every dialog that has either. A value is always a form a
// peer argument resolves, never the title.
func matchDialogs(dialogs []telegram.Dialog, prefix string) mcp.CompletionResultDetails {
	lower := strings.ToLower(prefix)
	handle := strings.TrimPrefix(lower, "@")
	values := make([]string, 0, maxCompletions)

	for _, dlg := range dialogs {
		// A title may itself start with "@".
		if !matchesPrefix(dlg.Username, handle) && !matchesPrefix(dlg.Title, lower) &&
			!matchesPrefix(dlg.Title, handle) {
			continue
		}

		if len(values) == maxCompletions {
			return mcp.CompletionResultDetails{Values: values, HasMore: true}
		}

		values = append(values, peerValue(&dlg))
	}

	return mcp.CompletionResultDetails{Values: values}
}

func peerValue(dlg *telegram.Dialog) string {
	if dlg.Username != "" {
		return "@" + dlg.Username
	}

	return tools.FormatPeer(dlg.Peer)
}

func matchesPrefix(val, lowerPrefix string) bool {
	return val != "" && strings.HasPrefix(strings.ToLower(val), lowerPrefix)
}
