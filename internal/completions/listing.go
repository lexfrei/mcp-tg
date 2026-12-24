package completions

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
	"golang.org/x/sync/singleflight"
)

const (
	listingSize = 500
	listingTTL  = time.Minute
	// listingFetchTimeout bounds the shared fetch, which no caller's context
	// can end.
	listingFetchTimeout = time.Minute
	// listingArchiveTimeout is shorter: the main list is already read by then,
	// and every waiting caller is held until the archive answers.
	listingArchiveTimeout = 10 * time.Second
)

// listingCache keeps the main and archive listings, as one, for listingTTL: a completion fires on
// every typed character, and a listing costs several requests. It stores only
// what the client returned, so the client's peer filtering applies to it.
type listingCache struct {
	client telegram.Client
	group  singleflight.Group

	mu      sync.Mutex
	listing telegram.DialogResult
	expires time.Time
}

func newListingCache(client telegram.Client) *listingCache {
	return &listingCache{client: client}
}

func (c *listingCache) get(ctx context.Context) (telegram.DialogResult, error) {
	if listing, ok := c.fresh(); ok {
		return listing, nil
	}

	// Detached: a cancelled completion must not abort the fetch the next one
	// is waiting for.
	done := c.group.DoChan("dialogs", func() (any, error) {
		return c.fetch(context.WithoutCancel(ctx))
	})

	select {
	case <-ctx.Done():
		return telegram.DialogResult{}, errors.Wrap(ctx.Err(), "waiting for the dialog listing")
	case res := <-done:
		listing, _ := res.Val.(telegram.DialogResult)

		return listing, errors.Wrap(res.Err, "listing dialogs")
	}
}

func (c *listingCache) fresh() (telegram.DialogResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.listing, time.Now().Before(c.expires)
}

func (c *listingCache) fetch(ctx context.Context) (telegram.DialogResult, error) {
	// A caller that missed just before the previous fetch stored its result.
	if listing, ok := c.fresh(); ok {
		return listing, nil
	}

	ctx, cancel := context.WithTimeout(ctx, listingFetchTimeout)
	defer cancel()

	listing, err := tools.GetDialogs(ctx, c.client, telegram.DialogOpts{Limit: listingSize})
	if err != nil {
		return telegram.DialogResult{}, errors.Wrap(err, "fetching dialogs")
	}

	// A failed archive listing keeps the main one; HasMore says it is partial.
	archiveCtx, stop := context.WithTimeout(ctx, listingArchiveTimeout)
	defer stop()

	archive, err := tools.GetDialogs(archiveCtx, c.client, telegram.DialogOpts{Limit: listingSize, Archived: true})
	listing.Dialogs = appendUnlisted(listing.Dialogs, archive.Dialogs)
	listing.HasMore = listing.HasMore || archive.HasMore || err != nil

	c.mu.Lock()
	defer c.mu.Unlock()

	c.listing, c.expires = listing, time.Now().Add(listingTTL)

	return listing, nil
}

// appendUnlisted adds the archived dialogs the main listing did not return. A
// chat can move between the two requests, and whether the main request leaves
// the archive out has not been checked against a live account.
func appendUnlisted(main, archive []telegram.Dialog) []telegram.Dialog {
	listed := make(map[telegram.InputPeer]bool, len(main))
	for idx := range main {
		listed[telegram.InputPeer{Type: main[idx].Peer.Type, ID: main[idx].Peer.ID}] = true
	}

	unlisted := slices.DeleteFunc(slices.Clone(archive), func(dlg telegram.Dialog) bool {
		return listed[telegram.InputPeer{Type: dlg.Peer.Type, ID: dlg.Peer.ID}]
	})

	return slices.Concat(main, unlisted)
}
