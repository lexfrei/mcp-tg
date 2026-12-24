package telegram

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tgerr"
)

// flakyResolver fails its first resolutions with errs, in order, and then
// resolves every identifier to user 100.
type flakyResolver struct {
	Client

	errs      []error
	calls     int
	onResolve func()
}

func (fake *flakyResolver) ResolvePeer(context.Context, string) (InputPeer, error) {
	fake.calls++

	if fake.onResolve != nil {
		fake.onResolve()
	}

	if len(fake.errs) > 0 {
		err := fake.errs[0]
		fake.errs = fake.errs[1:]

		return InputPeer{}, err
	}

	return InputPeer{Type: PeerUser, ID: 100, AccessHash: 1}, nil
}

func (*flakyResolver) GetDialogsPage(context.Context, DialogOpts) (DialogPage, error) {
	return DialogPage{}, nil
}

func checkFriend(ctx context.Context, list *PeerAllowlist) error {
	allowed, err := list.Allows(ctx, InputPeer{Type: PeerUser, ID: 100})
	if err == nil && !allowed {
		return errors.New("the resolved entry was not admitted")
	}

	return err
}

// A caller telling a bad argument from a bad configuration has only this mark
// to go by: Telegram's code is the same for both.
func TestPeerAllowlist_EntryFailureIsMarked(t *testing.T) {
	broken := NewPeerAllowlist(&flakyResolver{errs: []error{errFakeUnknownUsername}}, []string{"@friend"})

	err := checkFriend(t.Context(), broken)
	if !errors.Is(err, ErrAllowlistEntry) || !errors.Is(err, errFakeUnknownUsername) {
		t.Errorf("err = %v, want it marked ErrAllowlistEntry over the cause", err)
	}

	_, err = NewPeerAllowlist(&flakyResolver{}, []string{"@friend"}).ResolvePeer(t.Context(), "-100")
	if !errors.Is(err, ErrPeerNotAllowed) || errors.Is(err, ErrAllowlistEntry) {
		t.Errorf("err = %v, want a refusal of the peer, not of an entry", err)
	}
}

// Each refusal doubles the wait before the next attempt, from
// allowlistRetryFirst up to allowlistRetryMax, and no check in between
// reaches the resolver.
func TestPeerAllowlist_RetryWaitDoublesUpToItsCap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &flakyResolver{}
		for range 20 {
			fake.errs = append(fake.errs, errFakeUnknownUsername)
		}

		list := NewPeerAllowlist(fake, []string{"@friend"})
		_ = checkFriend(t.Context(), list)

		wait, atCap := allowlistRetryFirst, 0
		for atCap < 2 {
			calls := fake.calls

			time.Sleep(wait - time.Second)

			err := checkFriend(t.Context(), list)
			if !errors.Is(err, errFakeUnknownUsername) || fake.calls != calls {
				t.Fatalf("a check %v before the %v retry: err = %v, resolver calls %d -> %d", time.Second, wait, err, calls, fake.calls)
			}

			time.Sleep(time.Second)

			_ = checkFriend(t.Context(), list)
			if fake.calls != calls+1 {
				t.Fatalf("after a %v wait: resolver calls %d -> %d, want one retry", wait, calls, fake.calls)
			}

			if wait == allowlistRetryMax {
				atCap++
			}

			wait = min(2*wait, allowlistRetryMax)
		}
	})
}

// A FLOOD_WAIT holds the entry for at least the delay Telegram named, and
// the checks in between still report a FLOOD_WAIT, restated with the time
// left, rather than an error that reads as a wrong entry.
func TestPeerAllowlist_FloodWaitHoldsTheEntryForItsDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &flakyResolver{errs: []error{tgerr.New(420, "FLOOD_WAIT_60")}}
		list := NewPeerAllowlist(fake, []string{"@friend"})
		_ = checkFriend(t.Context(), list)

		time.Sleep(20*time.Second + time.Second/2)

		err := checkFriend(t.Context(), list)
		if wait, ok := tgerr.AsFloodWait(err); !ok || wait != 40*time.Second {
			t.Fatalf("20.5s into a 60s FLOOD_WAIT: err = %v, want a FLOOD_WAIT of 40s, rounded up", err)
		}

		time.Sleep(39 * time.Second)

		_ = checkFriend(t.Context(), list)
		if fake.calls != 1 {
			t.Fatalf("resolver calls = %d inside the FLOOD_WAIT, want 1", fake.calls)
		}

		time.Sleep(time.Second / 2)

		err = checkFriend(t.Context(), list)
		if err != nil || fake.calls != 2 {
			t.Fatalf("after the FLOOD_WAIT: err = %v, calls = %d; want one retry that resolves", err, fake.calls)
		}
	})
}

// A cancellation says nothing about the entry. Remembering it would fail the
// next caller, whose request is alive, with someone else's cancellation.
func TestPeerAllowlist_CancellationIsNotRemembered(t *testing.T) {
	for _, tc := range []struct {
		name    string
		expires bool
		err     error
	}{
		{name: "the caller's context ended", expires: true, err: context.DeadlineExceeded},
		{name: "the connection closed under a live request", err: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()

				if tc.expires {
					var cancel context.CancelFunc

					ctx, cancel = context.WithTimeout(ctx, time.Second)
					defer cancel()
				}

				fake := &flakyResolver{errs: []error{tc.err}, onResolve: func() { time.Sleep(2 * time.Second) }}
				list := NewPeerAllowlist(fake, []string{"@friend"})
				_ = checkFriend(ctx, list)

				time.Sleep(2 * time.Second)

				err := checkFriend(t.Context(), list)
				if err != nil || fake.calls != 2 {
					t.Fatalf("next live check: err = %v, calls = %d; want a fresh resolution", err, fake.calls)
				}
			})
		})
	}
}

// raceChecks starts count checks at once and returns their errors.
func raceChecks(ctx context.Context, list *PeerAllowlist, count int) []error {
	var group sync.WaitGroup

	errs := make([]error, count)
	for idx := range errs {
		group.Go(func() { errs[idx] = checkFriend(ctx, list) })
	}

	group.Wait()

	return errs
}

// Checks that arrive while an entry is being resolved share that resolution,
// on the first attempt and on the one that ends a failure's wait.
func TestPeerAllowlist_RacingChecksShareOneResolution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &flakyResolver{
			errs:      []error{errFakeUnknownUsername, errFakeUnknownUsername},
			onResolve: func() { time.Sleep(time.Second) },
		}
		list := NewPeerAllowlist(fake, []string{"@friend"})

		for round, wait := range []time.Duration{allowlistRetryFirst, 2 * allowlistRetryFirst} {
			for _, err := range raceChecks(t.Context(), list, 8) {
				if !errors.Is(err, errFakeUnknownUsername) {
					t.Errorf("round %d: err = %v, want the shared failure", round, err)
				}
			}

			if fake.calls != round+1 {
				t.Fatalf("round %d: resolver calls = %d, want %d", round, fake.calls, round+1)
			}

			time.Sleep(wait)
		}

		for _, err := range raceChecks(t.Context(), list, 8) {
			if err != nil {
				t.Errorf("after the last failure's wait: err = %v, want the entry admitted", err)
			}
		}

		if fake.calls != 3 {
			t.Errorf("resolver calls = %d, want 3", fake.calls)
		}
	})
}

// ctxResolver takes a second to resolve and gives up when its context ends.
type ctxResolver struct {
	flakyResolver
}

func (fake *ctxResolver) ResolvePeer(ctx context.Context, identifier string) (InputPeer, error) {
	select {
	case <-ctx.Done():
		fake.calls++

		return InputPeer{}, errors.Wrap(ctx.Err(), "resolving peer")
	case <-time.After(time.Second):
		return fake.flakyResolver.ResolvePeer(ctx, identifier)
	}
}

// Each check answers to its own context: one that is cancelled returns at
// once, and one sharing the cancelled check's resolution starts its own.
func TestPeerAllowlist_SharedResolutionKeepsEachCallersContext(t *testing.T) {
	for _, tc := range []struct {
		name         string
		leaderCancel bool
		calls        int
	}{
		{name: "the resolving check is cancelled", leaderCancel: true, calls: 2},
		{name: "the waiting check is cancelled", calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake := &ctxResolver{}
				list := NewPeerAllowlist(fake, []string{"@friend"})
				doomed, cancel := context.WithCancel(t.Context())

				defer cancel()

				leader, waiter := t.Context(), doomed
				if tc.leaderCancel {
					leader, waiter = doomed, t.Context()
				}

				results := map[context.Context]chan error{leader: make(chan error, 1), waiter: make(chan error, 1)}

				for _, ctx := range []context.Context{leader, waiter} {
					go func() { results[ctx] <- checkFriend(ctx, list) }()

					synctest.Wait()
				}

				start := time.Now()

				cancel()

				err := <-results[doomed]
				if !errors.Is(err, context.Canceled) || time.Since(start) != 0 {
					t.Errorf("cancelled check: err = %v after %v, want its cancellation at once", err, time.Since(start))
				}

				err = <-results[t.Context()]
				if err != nil || fake.calls != tc.calls {
					t.Errorf("live check: err = %v, calls = %d; want the entry admitted in %d", err, fake.calls, tc.calls)
				}
			})
		})
	}
}

// A FLOOD_WAIT shorter than the entry's wait does not cut the wait short,
// and is restated with the time left of the wait.
func TestPeerAllowlist_ShortFloodWaitKeepsTheLongerWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &flakyResolver{errs: []error{tgerr.New(420, "FLOOD_WAIT_3")}}
		list := NewPeerAllowlist(fake, []string{"@friend"})
		_ = checkFriend(t.Context(), list)

		time.Sleep(3 * time.Second)

		err := checkFriend(t.Context(), list)
		if wait, ok := tgerr.AsFloodWait(err); !ok || wait != allowlistRetryFirst-3*time.Second || fake.calls != 1 {
			t.Fatalf("3s into the wait after FLOOD_WAIT_3: err = %v, calls = %d; want the rest of the wait, no request", err, fake.calls)
		}
	})
}

// Only an answer that the entry itself is wrong grows the wait. Anything
// else, such as a request deadline or a Telegram-side failure, is retried
// after the base wait every time, so a recovered connection is used within
// seconds.
func TestPeerAllowlist_OnlyARefusalGrowsTheWait(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		refused bool
	}{
		{name: "username not occupied", err: tgerr.New(400, "USERNAME_NOT_OCCUPIED"), refused: true},
		{name: "invite expired", err: tgerr.New(406, "INVITE_HASH_EXPIRED"), refused: true},
		{name: "invite not joined", err: errors.Wrap(ErrInviteNotJoined, "resolving peer"), refused: true},
		{name: "no matching record", err: errors.Wrap(ErrPeerNotFound, "resolving peer"), refused: true},
		{name: "connection layer", err: tgerr.New(400, "CONNECTION_LAYER_INVALID")},
		{name: "connection not initialized", err: tgerr.New(400, "CONNECTION_NOT_INITED")},
		{name: "server error", err: tgerr.New(500, "INTERDC_2_CALL_ERROR")},
		{name: "request deadline", err: context.DeadlineExceeded},
		{name: "unknown", err: errors.New("connection reset by peer")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake := &flakyResolver{errs: []error{tc.err, tc.err}}
				list := NewPeerAllowlist(fake, []string{"@friend"})
				_ = checkFriend(t.Context(), list)

				time.Sleep(allowlistRetryFirst - time.Second)

				err := checkFriend(t.Context(), list)
				if !errors.Is(err, tc.err) || fake.calls != 1 {
					t.Fatalf("before the first retry: err = %v, calls = %d; want the remembered error, no request", err, fake.calls)
				}

				time.Sleep(time.Second)

				_ = checkFriend(t.Context(), list)

				time.Sleep(allowlistRetryFirst)

				err = checkFriend(t.Context(), list)
				if retried := fake.calls == 3; retried == tc.refused || retried != (err == nil) {
					t.Fatalf("%v after a second failure: err = %v, calls = %d; refused = %v", allowlistRetryFirst, err, fake.calls, tc.refused)
				}
			})
		})
	}
}
