package telegram

import (
	"context"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tgerr"
)

// contactsInterval is how long one read of the contact list answers for.
const contactsInterval = time.Minute

// resolveUserByID looks for a user's access hash where the account can have
// one, the cheapest place first: its own profile, the contact list, the
// dialogs. A failed step matters only when no step finds the user.
func (w *Wrapper) resolveUserByID(ctx context.Context, userID int64) (InputPeer, bool, error) {
	self, err := w.selfPeer(ctx)
	if err != nil {
		return InputPeer{}, false, err
	}

	if self.ID == userID && self.AccessHash != 0 {
		return self, true, nil
	}

	contactsErr := w.refreshContacts(ctx)
	if !operational(ctx, contactsErr) {
		contactsErr = nil
	}

	if cached, hit := w.cache.Lookup(PeerUser, userID); hit {
		return cached, true, nil
	}

	// Whether the answer below rests on a scan this call did NOT run.
	stale := w.warmThrottled()

	// Whatever pages did land are cached, so a failed scan matters only when
	// the user is not among them.
	scanErr := w.warmDialogsCache(ctx)

	cached, hit := w.cache.Lookup(PeerUser, userID)
	if hit {
		return cached, true, nil
	}

	err = longerFlood(contactsErr, scanErr)
	if operational(ctx, err) {
		return InputPeer{}, false, err
	}

	// A miss drawn from a scan the throttle skipped proves nothing — a user
	// first messaged on another device since would stay unresolvable for the
	// rest of the window — so unlatch and let the retry rescan. A miss from
	// a scan that DID run this call is as good an answer as the dialog list
	// can give, and unlatching there would make every repeat of the same
	// unknown ID pay for a full scan.
	if stale {
		w.warmedAt.Store(0)
	}

	return InputPeer{}, false, nil
}

// refreshContacts caches the contact list unless the last read, answered or
// failed, was less than contactsInterval ago. A held failure is answered
// again, except for a cancellation, which says nothing about the contacts.
func (w *Wrapper) refreshContacts(ctx context.Context) error {
	settled := func() (bool, error) {
		now, last := time.Now(), w.contacts.Load()
		if last == nil || !now.Before(last.retryAt) {
			return false, nil
		}

		if last.err == nil {
			return true, nil
		}

		return true, last.answer(now)
	}

	if done, err := settled(); done {
		return err
	}

	return w.shared(ctx, "contacts", func(ctx context.Context) error {
		if done, err := settled(); done {
			return err
		}

		_, err := w.ListContacts(ctx)
		if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
			held := holdFailure(err, contactsInterval)
			w.contacts.Store(&held)
		}

		return err
	})
}

// longerFlood returns the failure to report of two: the first one, unless the
// other is a FLOOD_WAIT with a longer delay, which a retry has to wait out.
func longerFlood(first, other error) error {
	firstWait, _ := tgerr.AsFloodWait(first)
	otherWait, _ := tgerr.AsFloodWait(other)

	if first == nil || otherWait > firstWait {
		return other
	}

	return first
}
