package telegram

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tgerr"
)

const (
	// contactsInterval is how long one read of the contact list answers for.
	contactsInterval = time.Minute
	// clockSkew is how far this machine's clock may run ahead of Telegram's,
	// which dates the messages, without a recent dialog being passed over.
	clockSkew = 5 * time.Minute
)

// lookupStep names what answered a numeric lookup, for the log.
type lookupStep string

const (
	stepNone     lookupStep = "nothing"
	stepCache    lookupStep = "cache"
	stepChannel  lookupStep = "channel request"
	stepSelf     lookupStep = "own profile"
	stepMessage  lookupStep = "message"
	stepContacts lookupStep = "contacts"
	stepRecent   lookupStep = "recent dialogs"
	stepScan     lookupStep = "full scan"
)

// requestCountKey is the context key of the counter lookupByID logs.
type requestCountKey struct{}

// countRequest counts a request towards the numeric lookup it is sent for. A
// lookup that waited for another one's request counts nothing.
func countRequest(ctx context.Context) {
	if count, ok := ctx.Value(requestCountKey{}).(*atomic.Int32); ok {
		count.Add(1)
	}
}

// lookupByID finds the access hash of a peer known by its numeric ID, in the
// cache or from the server.
func (w *Wrapper) lookupByID(ctx context.Context, peer InputPeer) (InputPeer, bool, error) {
	var requests atomic.Int32

	found, step := InputPeer{}, stepCache

	cached, hit := w.cache.Lookup(peer.Type, peer.ID)
	if hit {
		found = cached
	}

	var err error
	if !hit {
		found, step, err = w.resolveByID(context.WithValue(ctx, requestCountKey{}, &requests), peer)
	}

	if w.logger != nil && peer.Type != PeerChat {
		w.logger.DebugContext(ctx, "numeric peer looked up",
			slog.Int64("peer_id", peer.ID), slog.String("found_in", string(step)),
			slog.Int("requests", int(requests.Load())), slog.Any("error", err))
	}

	return found, err == nil && step != stepNone, err
}

// resolveUserByID looks for a user's access hash where the account can have
// one, the cheapest place first: its own profile, a message, the contact list, the
// dialogs that are new since they were last read, the whole dialog list. What
// a failed step did read is cached, so its error matters only when the user is
// not found.
func (w *Wrapper) resolveUserByID(ctx context.Context, userID int64) (InputPeer, lookupStep, error) {
	self, err := w.selfPeer(ctx)
	if err != nil {
		return InputPeer{}, stepNone, err
	}

	if self.ID == userID && self.AccessHash != 0 {
		return self, stepSelf, nil
	}

	var failed error

	for _, step := range []struct {
		name lookupStep
		run  func(context.Context) error
	}{
		{stepMessage, func(ctx context.Context) error { return w.fetchMinUser(ctx, userID) }},
		{stepContacts, w.refreshContacts},
		{stepRecent, w.readRecentDialogs},
		{stepScan, w.warmDialogsCache},
	} {
		err = step.run(ctx)
		if cached, hit := w.cache.Lookup(PeerUser, userID); hit {
			return cached, step.name, nil
		}

		if !operational(ctx, err) {
			continue
		}

		failed = longerFlood(failed, err)

		// The scan sends the request that just failed the recent dialogs.
		if step.name == stepRecent {
			break
		}
	}

	return InputPeer{}, stepNone, failed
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

		countRequest(ctx)

		_, err := w.ListContacts(ctx)
		if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
			held := holdFailure(err, contactsInterval)
			w.contacts.Store(&held)
		}

		return err
	})
}

// readRecentDialogs caches the dialogs with a message since the last time both
// lists were read down to where the read before had left off, or their newest
// page when there is no such time. It has no interval of its own, so a user who
// wrote a second ago is found, and it works on a list too long to scan. A
// FLOOD_WAIT, its own or the scan's, is waited out. After any other failure the
// newest page alone is read until the whole read is due again, since it would
// likely stop at the same place after as many requests.
func (w *Wrapper) readRecentDialogs(ctx context.Context) error {
	held := w.heldDialogsFlood()
	if held != nil {
		return held
	}

	return w.shared(ctx, "recent dialogs", func(ctx context.Context) error {
		// A FLOOD_WAIT a racing caller just drew holds ours too.
		err := w.heldDialogsFlood()
		if err != nil {
			return err
		}

		started := time.Now()
		floor := started

		last := w.recentFailure.Load()
		newestOnly := last != nil && started.Before(last.retryAt)

		if read := w.dialogsRead.Load(); read != 0 && !newestOnly {
			floor = time.Unix(0, read).Add(-clockSkew)
		}

		capped, err := w.paginateWarmDialogs(ctx, floor)
		w.recordRecent(ctx, started, newestOnly, capped, err)

		return errors.Wrap(err, "reading recent dialogs")
	})
}

// recordRecent moves the floor of the next read up to started, or holds a
// failure. Reading the newest page alone settles neither: what is below it is
// still unread. Only a FLOOD_WAIT it draws is held.
func (w *Wrapper) recordRecent(ctx context.Context, started time.Time, newestOnly, capped bool, err error) {
	_, flood := tgerr.AsFloodWait(err)

	switch {
	case ctx.Err() != nil || errors.Is(err, context.Canceled):
	case err == nil && !newestOnly:
		w.dialogsRead.Store(started.UnixNano())
		w.recentFailure.Store(nil)
	case flood || err != nil && !newestOnly:
		w.recentFailure.Store(holdDialogsFailure(w.recentFailure.Load(), capped, err))
	}
}

// heldDialogsFlood returns the FLOOD_WAIT that keeps the dialog list from being
// asked for now, or nil.
func (w *Wrapper) heldDialogsFlood() error {
	now := time.Now()

	var held error

	for _, failure := range []*heldFailure{w.warmFailure.Load(), w.recentFailure.Load()} {
		if failure == nil || !now.Before(failure.retryAt) {
			continue
		}

		if _, flood := tgerr.AsFloodWait(failure.err); flood {
			held = longerFlood(held, failure.answer(now))
		}
	}

	return held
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
