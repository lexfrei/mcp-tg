package completions

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
)

type countingClient struct {
	testutil.NoopClient

	calls *atomic.Int32
	limit *atomic.Int32
	delay time.Duration
	// failures is how many of the first calls fail.
	failures int32
}

func newCountingClient() countingClient {
	return countingClient{calls: new(atomic.Int32), limit: new(atomic.Int32)}
}

func (c countingClient) GetDialogsResult(ctx context.Context, opts telegram.DialogOpts) (telegram.DialogResult, error) {
	c.limit.Store(int32(opts.Limit))
	call := c.calls.Add(1)

	select {
	case <-time.After(c.delay):
	case <-ctx.Done():
		return telegram.DialogResult{}, errors.Wrap(ctx.Err(), "listing")
	}

	if call <= c.failures {
		return telegram.DialogResult{}, errors.New("unreachable")
	}

	if opts.Archived {
		return telegram.DialogResult{}, nil
	}

	return telegram.DialogResult{Dialogs: dialogsNamed(1)}, nil
}

func TestListing_CachedForItsTTL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newCountingClient()
		cache := newListingCache(client)

		fetch := func() {
			_, err := cache.get(t.Context())
			if err != nil {
				t.Fatal(err)
			}
		}

		fetch()
		time.Sleep(listingTTL - time.Second)
		fetch()

		// One refresh lists the main chat list and the archive.
		if got := client.calls.Load(); got != 2 {
			t.Errorf("calls within the TTL = %d, want 2", got)
		}

		time.Sleep(time.Second)
		fetch()

		if got := client.calls.Load(); got != 4 {
			t.Errorf("calls after the TTL = %d, want 4", got)
		}

		if got := client.limit.Load(); got != listingSize {
			t.Errorf("limit = %d, want %d", got, listingSize)
		}
	})
}

func TestListing_FailureIsNotCached(t *testing.T) {
	client := newCountingClient()
	client.failures = 1
	cache := newListingCache(client)

	_, err := cache.get(t.Context())
	if err == nil {
		t.Fatal("first fetch must fail")
	}

	result, err := cache.get(t.Context())
	if err != nil || len(result.Dialogs) != 1 {
		t.Errorf("second fetch = %+v, %v, want one dialog", result, err)
	}
}

// A client may cancel a completion when the next character is typed, so the
// first caller leaving must not take the shared fetch with it.
func TestListing_SharedFetchOutlivesACancelledCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newCountingClient()
		client.delay = time.Second
		cache := newListingCache(client)

		ctx, cancel := context.WithCancel(t.Context())
		first := make(chan error, 1)
		second := make(chan error, 1)

		go func() {
			_, err := cache.get(ctx)
			first <- err
		}()

		synctest.Wait()

		go func() {
			_, err := cache.get(t.Context())
			second <- err
		}()

		synctest.Wait()
		cancel()

		err := <-first
		if !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled caller got %v", err)
		}

		err = <-second
		if err != nil {
			t.Errorf("waiting caller got %v", err)
		}

		// One shared fetch is two listings.
		if got := client.calls.Load(); got != 2 {
			t.Errorf("calls = %d, want 2", got)
		}
	})
}

func TestListing_StuckFetchEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := newCountingClient()
		client.delay = 2 * listingFetchTimeout

		_, err := newListingCache(client).get(t.Context())
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v, want the fetch deadline", err)
		}
	})
}
