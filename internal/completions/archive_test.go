package completions

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type foldersClient struct {
	testutil.NoopClient

	main, archive       telegram.DialogResult
	mainErr, archiveErr error
	asked               *[]telegram.DialogOpts
	// archiveStalls makes the archive listing answer only when its context ends.
	archiveStalls bool
}

func (c foldersClient) GetDialogsResult(ctx context.Context, opts telegram.DialogOpts) (telegram.DialogResult, error) {
	*c.asked = append(*c.asked, opts)

	if opts.Archived {
		if c.archiveStalls {
			<-ctx.Done()

			return telegram.DialogResult{}, errors.Wrap(ctx.Err(), "listing the archive")
		}

		return c.archive, c.archiveErr
	}

	return c.main, c.mainErr
}

func newFoldersClient() foldersClient {
	return foldersClient{
		main:    telegram.DialogResult{Dialogs: []telegram.Dialog{userDialog(1, "inbox")}},
		archive: telegram.DialogResult{Dialogs: []telegram.Dialog{userDialog(2, "attic")}},
		asked:   new([]telegram.DialogOpts),
	}
}

func userDialog(id int64, username string) telegram.Dialog {
	return telegram.Dialog{Username: username, Peer: telegram.InputPeer{Type: telegram.PeerUser, ID: id}}
}

func suggest(t *testing.T, client telegram.Client) mcp.CompletionResultDetails {
	t.Helper()

	result, err := NewHandler(client)(t.Context(), &mcp.CompleteRequest{
		Params: &mcp.CompleteParams{Argument: mcp.CompleteParamsArgument{Name: "peer"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	return result.Completion
}

func TestHandler_SuggestsArchivedChatsAfterTheMainList(t *testing.T) {
	client := newFoldersClient()

	got := suggest(t, client)
	if want := []string{"@inbox", "@attic"}; !slices.Equal(got.Values, want) || got.HasMore {
		t.Errorf("completion = %+v, want %v and no more", got, want)
	}

	want := []telegram.DialogOpts{{Limit: listingSize}, {Limit: listingSize, Archived: true}}
	if !slices.Equal(*client.asked, want) {
		t.Errorf("listings = %+v, want %+v", *client.asked, want)
	}
}

// The two listings can name one chat, and its access hash need not match.
func TestHandler_SuggestsAChatInBothListingsOnce(t *testing.T) {
	client := newFoldersClient()
	moved := userDialog(1, "inbox")
	moved.Peer.AccessHash = 7
	client.archive.Dialogs = append([]telegram.Dialog{moved}, client.archive.Dialogs...)

	if got, want := suggest(t, client).Values, []string{"@inbox", "@attic"}; !slices.Equal(got, want) {
		t.Errorf("values = %v, want %v", got, want)
	}
}

func TestHandler_PartialArchiveReportsMore(t *testing.T) {
	client := newFoldersClient()
	client.archive.HasMore = true

	if got := suggest(t, client); !got.HasMore {
		t.Errorf("completion = %+v, want HasMore", got)
	}
}

func TestHandler_FailedArchiveKeepsTheMainList(t *testing.T) {
	client := newFoldersClient()
	client.archive, client.archiveErr = telegram.DialogResult{}, errors.New("unreachable")

	handle := NewHandler(client)

	for range 2 {
		result, err := handle(t.Context(), &mcp.CompleteRequest{
			Params: &mcp.CompleteParams{Argument: mcp.CompleteParamsArgument{Name: "peer"}},
		})
		if err != nil {
			t.Fatal(err)
		}

		got := result.Completion
		if want := []string{"@inbox"}; !slices.Equal(got.Values, want) || !got.HasMore {
			t.Errorf("completion = %+v, want %v with more", got, want)
		}
	}

	// Cached like a success: the next character does not list again.
	if len(*client.asked) != 2 {
		t.Errorf("listings = %d, want 2", len(*client.asked))
	}
}

func TestHandler_StalledArchiveHoldsTheMainListBrieflyOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newFoldersClient()
		client.archiveStalls = true
		start := time.Now()

		got := suggest(t, client)
		if want := []string{"@inbox"}; !slices.Equal(got.Values, want) || !got.HasMore {
			t.Errorf("completion = %+v, want %v with more", got, want)
		}

		if waited := time.Since(start); waited != listingArchiveTimeout {
			t.Errorf("waited %s, want %s", waited, listingArchiveTimeout)
		}
	})
}

func TestHandler_FailedMainListSkipsTheArchive(t *testing.T) {
	client := newFoldersClient()
	client.mainErr = errors.New("unreachable")

	if got := suggest(t, client); len(got.Values) != 0 || len(*client.asked) != 1 {
		t.Errorf("completion = %+v after %d listings, want nothing after one", got, len(*client.asked))
	}
}
