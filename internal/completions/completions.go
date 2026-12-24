// Package completions provides MCP completion handlers for argument autocompletion.
package completions

import (
	"context"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxCompletions = 20

// NewHandler returns a CompletionHandler that provides peer autocompletion
// by searching the user's dialogs.
func NewHandler(client telegram.Client) func(context.Context, *mcp.CompleteRequest) (*mcp.CompleteResult, error) {
	return func(ctx context.Context, req *mcp.CompleteRequest) (*mcp.CompleteResult, error) {
		if req.Params.Argument.Name != "peer" {
			return &mcp.CompleteResult{}, nil
		}

		listing, err := listDialogs(ctx, client)
		if err != nil {
			return &mcp.CompleteResult{}, nil //nolint:nilerr // gracefully degrade on error.
		}

		completion := matchDialogs(listing.Dialogs, req.Params.Argument.Value)
		completion.HasMore = completion.HasMore || listing.HasMore

		return &mcp.CompleteResult{Completion: completion}, nil
	}
}

// listDialogs prefers the client's own paging signal: a count against the limit
// misses a walk that stopped short of the end of the list.
func listDialogs(ctx context.Context, client telegram.Client) (telegram.DialogResult, error) {
	opts := telegram.DialogOpts{Limit: telegram.DefaultLimit}

	if paged, ok := client.(interface {
		GetDialogsResult(ctx context.Context, opts telegram.DialogOpts) (telegram.DialogResult, error)
	}); ok {
		result, err := paged.GetDialogsResult(ctx, opts)

		return result, errors.Wrap(err, "listing dialogs")
	}

	dialogs, err := client.GetDialogs(ctx, opts)

	return telegram.DialogResult{Dialogs: dialogs, HasMore: len(dialogs) >= opts.Limit}, errors.Wrap(err, "listing dialogs")
}

// matchDialogs keeps the listing's order; an empty prefix matches every dialog
// that has a username or a title.
func matchDialogs(dialogs []telegram.Dialog, prefix string) mcp.CompletionResultDetails {
	lower := strings.ToLower(prefix)
	values := make([]string, 0, maxCompletions)

	for _, dlg := range dialogs {
		var value string

		switch {
		case matchesPrefix(dlg.Username, lower):
			value = "@" + dlg.Username
		case matchesPrefix(dlg.Title, lower):
			value = dlg.Title
		default:
			continue
		}

		if len(values) == maxCompletions {
			return mcp.CompletionResultDetails{Values: values, HasMore: true}
		}

		values = append(values, value)
	}

	return mcp.CompletionResultDetails{Values: values}
}

func matchesPrefix(val, lowerPrefix string) bool {
	return val != "" && strings.HasPrefix(strings.ToLower(val), lowerPrefix)
}
