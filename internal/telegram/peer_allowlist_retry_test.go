package telegram

import (
	"context"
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
		expired bool
		err     error
	}{
		{name: "the caller's context ended", expired: true, err: context.DeadlineExceeded},
		{name: "the connection closed under a live request", err: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()

			if tc.expired {
				var cancel context.CancelFunc

				ctx, cancel = context.WithDeadline(ctx, time.Unix(0, 0))
				defer cancel()
			}

			fake := &flakyResolver{errs: []error{tc.err}}
			list := NewPeerAllowlist(fake, []string{"@friend"})
			_ = checkFriend(ctx, list)

			err := checkFriend(t.Context(), list)
			if err != nil || fake.calls != 2 {
				t.Fatalf("next live check: err = %v, calls = %d; want a fresh resolution", err, fake.calls)
			}
		})
	}
}

// Two checks racing on one failing entry both fail, but the wait doubles
// once: the failure recorded while the other attempt was in flight stands,
// even when that attempt outlives the wait it recorded.
func TestPeerAllowlist_RacingFailuresWaitOnce(t *testing.T) {
	for _, outerTakes := range []time.Duration{0, allowlistRetryFirst + time.Second} {
		t.Run(outerTakes.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fake := &flakyResolver{errs: []error{errFakeUnknownUsername, errFakeUnknownUsername}}
				list := NewPeerAllowlist(fake, []string{"@friend"})
				nested := false

				fake.onResolve = func() {
					if !nested {
						nested = true
						_ = checkFriend(t.Context(), list)

						time.Sleep(outerTakes)
					}
				}

				_ = checkFriend(t.Context(), list)

				time.Sleep(max(0, allowlistRetryFirst-outerTakes))

				err := checkFriend(t.Context(), list)
				if err != nil || fake.calls != 3 {
					t.Fatalf("at the first failure's retry: err = %v, calls = %d; want the retry it scheduled", err, fake.calls)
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
