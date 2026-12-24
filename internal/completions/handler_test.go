package completions

import (
	"context"
	"slices"
	"strconv"
	"testing"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type listingClient struct {
	testutil.NoopClient

	listing telegram.DialogResult
}

func (c listingClient) GetDialogsResult(_ context.Context, opts telegram.DialogOpts) (telegram.DialogResult, error) {
	if opts.Archived {
		return telegram.DialogResult{}, nil
	}

	return c.listing, nil
}

func dialogsNamed(count int) []telegram.Dialog {
	dialogs := make([]telegram.Dialog, count)
	for idx := range dialogs {
		dialogs[idx] = telegram.Dialog{Username: "user" + strconv.Itoa(idx)}
	}

	return dialogs
}

func complete(t *testing.T, listing telegram.DialogResult, prefix string) mcp.CompletionResultDetails {
	t.Helper()

	result, err := NewHandler(listingClient{listing: listing})(context.Background(), &mcp.CompleteRequest{
		Params: &mcp.CompleteParams{Argument: mcp.CompleteParamsArgument{Name: "peer", Value: prefix}},
	})
	if err != nil {
		t.Fatal(err)
	}

	return result.Completion
}

func TestHandler_EmptyPrefixListsTheLeadingDialogs(t *testing.T) {
	got := complete(t, telegram.DialogResult{Dialogs: dialogsNamed(2)}, "")

	if want := []string{"@user0", "@user1"}; !slices.Equal(got.Values, want) || got.HasMore {
		t.Errorf("completion = %+v, want %v and no more", got, want)
	}
}

func TestHandler_HasMore(t *testing.T) {
	tests := []struct {
		name    string
		listing telegram.DialogResult
		want    bool
	}{
		{"every match fits", telegram.DialogResult{Dialogs: dialogsNamed(maxCompletions)}, false},
		{"matches cut off", telegram.DialogResult{Dialogs: dialogsNamed(maxCompletions + 1)}, true},
		{"listing is partial", telegram.DialogResult{Dialogs: dialogsNamed(1), HasMore: true}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := complete(t, tt.listing, "user"); got.HasMore != tt.want {
				t.Errorf("hasMore = %v, want %v", got.HasMore, tt.want)
			}
		})
	}
}

func TestHandler_ListingErrorSuggestsNothing(t *testing.T) {
	client := newCountingClient()
	client.failures = 1

	result, err := NewHandler(client)(t.Context(), &mcp.CompleteRequest{
		Params: &mcp.CompleteParams{Argument: mcp.CompleteParamsArgument{Name: "peer", Value: ""}},
	})
	if err != nil || len(result.Completion.Values) != 0 {
		t.Errorf("result = %+v, err = %v; want no values and no error", result, err)
	}
}
