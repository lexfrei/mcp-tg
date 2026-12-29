package telegram

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// contactsInvoker answers contacts.getContacts with one user and hands every
// dialog request to dialogs.
type contactsInvoker struct {
	contact *tg.User
	err     error
	asked   atomic.Int32
	dialogs tg.Invoker
}

func (c *contactsInvoker) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	if _, ok := input.(*tg.ContactsGetContactsRequest); !ok {
		return c.dialogs.Invoke(ctx, input, output) //nolint:wrapcheck // a pass-through fake.
	}

	c.asked.Add(1)

	if c.err != nil {
		return c.err
	}

	return encodeAndDecode(&tg.ContactsContacts{Users: []tg.UserClass{c.contact}}, output)
}

func TestResolvePeer_ContactNeedsNoDialogRequest(t *testing.T) {
	dialogs := &fakeInvoker{response: &tg.MessagesDialogs{}}
	invoker := &contactsInvoker{contact: userWithHash(424242, 77), dialogs: dialogs}

	peer, err := newWrapperWithInvoker(invoker).ResolvePeer(t.Context(), "424242")
	if err != nil || peer.AccessHash != 77 {
		t.Errorf("ResolvePeer = %+v, %v; want the contact's hash", peer, err)
	}

	if got := dialogs.calls.Load(); got != 0 {
		t.Errorf("dialog requests = %d, want none", got)
	}
}

func TestResolvePeer_ContactsAreAskedOnceAMinute(t *testing.T) {
	for name, contactsErr := range map[string]error{"answered": nil, "failed": errTestBoom} {
		synctest.Test(t, func(t *testing.T) {
			invoker := &contactsInvoker{
				contact: userWithHash(1, 1), err: contactsErr, dialogs: &fakeInvoker{response: &tg.MessagesDialogs{}},
			}
			wrap := newWrapperWithInvoker(invoker)

			for step, want := range []int32{1, 1, 2} {
				_, err := wrap.ResolvePeer(t.Context(), "777001")
				if got := invoker.asked.Load(); err != nil || got != want {
					t.Errorf("%s, lookup %d: err = %v, contact requests = %d; want %d", name, step, err, got, want)
				}

				time.Sleep(contactsInterval / 2)
			}
		})
	}
}

// A rate limit on the contact list does not keep the dialogs from answering,
// and is reported only when they do not hold the user either.
func TestResolvePeer_FloodedContactsStillReachTheDialogs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		invoker := &contactsInvoker{
			err: tgerr.New(420, "FLOOD_WAIT_300"), dialogs: &warmUserInvoker{userID: 424242, userHash: 77},
		}
		wrap := newWrapperWithInvoker(invoker)

		peer, err := wrap.ResolvePeer(t.Context(), "424242")
		if err != nil || peer.AccessHash != 77 {
			t.Errorf("a user with a dialog = %+v, %v; want the dialog's hash", peer, err)
		}

		time.Sleep(200 * time.Second)

		_, err = wrap.ResolvePeer(t.Context(), "777001")
		if wait, flood := tgerr.AsFloodWait(err); !flood || wait != 100*time.Second {
			t.Errorf("an unknown user 200s into the wait: err = %v, want a FLOOD_WAIT of 100s", err)
		}

		if got := invoker.asked.Load(); got != 1 {
			t.Errorf("contact requests = %d, want none inside the FLOOD_WAIT", got-1)
		}
	})
}

// The user is found again only once both lists can be asked, so the longer of
// two rate limits is the one to report.
func TestResolvePeer_ReportsTheLongerFlood(t *testing.T) {
	for _, floods := range [][2]string{{"FLOOD_WAIT_300", "FLOOD_WAIT_40"}, {"FLOOD_WAIT_40", "FLOOD_WAIT_300"}} {
		wrap := newWrapperWithInvoker(&contactsInvoker{
			err: tgerr.New(420, floods[0]), dialogs: &fakeInvoker{err: tgerr.New(420, floods[1])},
		})

		_, err := wrap.ResolvePeer(t.Context(), "777001")
		if wait, flood := tgerr.AsFloodWait(err); !flood || wait != 300*time.Second {
			t.Errorf("contacts %s, dialogs %s: err = %v, want the 300s FLOOD_WAIT", floods[0], floods[1], err)
		}
	}
}

// A cancelled contact request says nothing about the contacts.
func TestResolvePeer_CancelledContactsAreAskedAgain(t *testing.T) {
	invoker := &contactsInvoker{
		contact: userWithHash(424242, 77), err: context.Canceled,
		dialogs: &fakeInvoker{response: &tg.MessagesDialogs{}},
	}
	wrap := newWrapperWithInvoker(invoker)

	_, err := wrap.ResolvePeer(t.Context(), "424242")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want the cancellation", err)
	}

	invoker.err = nil

	peer, err := wrap.ResolvePeer(t.Context(), "424242")
	if err != nil || peer.AccessHash != 77 {
		t.Errorf("the next lookup = %+v, %v; want the contact", peer, err)
	}
}

func emptyArchive() *dialogServer { return &dialogServer{archived: true} }

func wantResolved(t *testing.T, wrap *Wrapper, server *dialogServer, idx int) {
	t.Helper()

	peer, err := wrap.ResolvePeer(t.Context(), int64ToString(dialogUserID(idx)))
	if err != nil || peer.AccessHash != server.accessHash(idx) {
		t.Errorf("dialog %d = %+v, %v; want its hash", idx, peer, err)
	}
}

func wantUnresolved(t *testing.T, wrap *Wrapper) {
	t.Helper()

	peer, err := wrap.ResolvePeer(t.Context(), "777001")
	if err != nil || peer.AccessHash != 0 {
		t.Errorf("an unknown user = %+v, %v; want the hash-0 fallback", peer, err)
	}
}

// Whoever wrote lately is on the newest page, so finding them does not take a
// scan of the whole list.
func TestResolvePeer_RecentDialogNeedsNoFullScan(t *testing.T) {
	for name, archived := range map[string]bool{"main": false, "archive": true} {
		holder := &dialogServer{total: 1000, newest: time.Now(), archived: archived}
		servers := folderServers{main: holder, archive: emptyArchive()}

		if archived {
			servers = folderServers{main: &dialogServer{}, archive: holder}
		}

		wantResolved(t, newWrapperWithInvoker(servers), holder, 99)

		if got := len(holder.requests); got != 1 {
			t.Errorf("%s: requests = %d, want the newest page alone", name, got)
		}
	}
}

// After a scan a lookup reads down to where the scan began, less the clock
// margin, however many pages that is, and the next one from there on.
func TestResolvePeer_ReadsDialogsNewSinceTheLastRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := &dialogServer{total: 1000, newest: time.Now()}
		wrap := newWrapperWithInvoker(folderServers{main: server, archive: emptyArchive()})

		wantUnresolved(t, wrap)

		time.Sleep(2 * time.Minute)

		// A dialog per second, so page n ends n*100 seconds back.
		for _, want := range []int{5, 4} {
			server.newest = time.Now()
			server.requests = nil

			wantUnresolved(t, wrap)

			if got := len(server.requests); got != want {
				t.Errorf("requests = %d, want %d pages", got, want)
			}
		}
	})
}

// failFirstInvoker fails the first dialog requests.
type failFirstInvoker struct {
	folderServers

	failures int
}

func (f *failFirstInvoker) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	if _, ok := input.(*tg.MessagesGetDialogsRequest); ok && f.failures > 0 {
		f.failures--

		return errTestBoom
	}

	return f.folderServers.Invoke(ctx, input, output)
}

// A finished scan marks where the next read may stop, also when the look at the
// recent dialogs before it failed.
func TestResolvePeer_ReadsDialogsNewSinceTheScan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := &dialogServer{total: 1000, newest: time.Now()}
		invoker := &failFirstInvoker{folderServers: folderServers{main: server, archive: emptyArchive()}, failures: 2}
		wrap := newWrapperWithInvoker(invoker)

		wantUnresolved(t, wrap)

		time.Sleep(2 * time.Minute)

		server.newest = time.Now()
		server.requests = nil

		wantUnresolved(t, wrap)

		if got := len(server.requests); got != 5 {
			t.Errorf("requests = %d, want the 5 pages down to the scan", got)
		}
	})
}

// A look that cannot reach its floor is not repeated in full by every lookup.
// Until it is due again, each reads the newest page alone.
func TestResolvePeer_IncompleteRecentReadIsHeld(t *testing.T) {
	stalledArchive := &dialogServer{archived: true, total: 200, undated: undatedDialogs(0, 200)}

	for name, tc := range map[string]struct {
		main, brokenArchive *dialogServer
		deep                int
	}{
		"list over the cap": {&dialogServer{total: 1 << 20, perDate: 90}, emptyArchive(), warmDialogsMaxPages},
		"stalled archive":   {&dialogServer{total: 3000, perDate: 90}, stalledArchive, 31},
	} {
		synctest.Test(t, func(t *testing.T) {
			first := &dialogServer{total: 1}
			wrap := newWrapperWithInvoker(folderServers{main: first, archive: emptyArchive()})

			wantUnresolved(t, wrap)

			time.Sleep(warmScanInterval)

			wrap.api = tg.NewClient(folderServers{main: tc.main, archive: tc.brokenArchive})
			lookup := func(want int, when string) {
				t.Helper()

				tc.main.newest = time.Now()
				tc.main.requests = nil

				wantUnresolved(t, wrap)

				if got := len(tc.main.requests); got != want {
					t.Errorf("%s, %s: requests = %d, want %d", name, when, got, want)
				}
			}

			lookup(2*tc.deep, "the look and the scan")
			lookup(1, "at once")
			time.Sleep(time.Second)
			lookup(1, "a second later")
			time.Sleep(warmDialogsThrottle)
			lookup(2*tc.deep, "once both are due")
		})
	}
}

// What a read of the recent dialogs leaves behind decides how deep the next one
// goes and when.
func TestRecordRecent_EveryOutcome(t *testing.T) {
	errFlood := tgerr.New(420, "FLOOD_WAIT_300")

	synctest.Test(t, func(t *testing.T) {
		for name, tc := range map[string]struct {
			newestOnly, capped bool
			err                error
			wait               time.Duration // until the next whole read, 0 for none
			read               bool          // the floor moved
		}{
			"read":                      {read: true},
			"failed":                    {err: errTestBoom, wait: 2 * warmRetryFirst},
			"capped":                    {capped: true, err: ErrDialogScanLimit, wait: warmDialogsThrottle},
			"flooded":                   {err: errFlood, wait: 300 * time.Second},
			"cancelled":                 {err: context.Canceled, wait: warmRetryFirst},
			"newest page read":          {newestOnly: true, wait: warmRetryFirst},
			"newest page failed":        {newestOnly: true, err: errTestBoom, wait: warmRetryFirst},
			"newest page flooded":       {newestOnly: true, err: errFlood, wait: 300 * time.Second},
			"newest page was cancelled": {newestOnly: true, err: context.Canceled, wait: warmRetryFirst},
		} {
			wrap := newWrapperWithInvoker(&fakeInvoker{})
			before := holdFailure(errTestBoom, warmRetryFirst)
			wrap.recentFailure.Store(&before)

			wrap.recordRecent(t.Context(), time.Now(), tc.newestOnly, tc.capped, tc.err)

			var wait time.Duration
			if held := wrap.recentFailure.Load(); held != nil {
				wait = time.Until(held.retryAt)
			}

			if read := wrap.dialogsRead.Load() != 0; wait != tc.wait || read != tc.read {
				t.Errorf("%s: wait = %v, floor moved = %v; want %v, %v", name, wait, read, tc.wait, tc.read)
			}

			if _, flood := tgerr.AsFloodWait(wrap.heldDialogsFlood()); flood != errors.Is(tc.err, errFlood) {
				t.Errorf("%s: later requests held = %v", name, flood)
			}
		}
	})
}

// A rate limit on the dialog list ends with its delay.
func TestResolvePeer_DialogFloodEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		wrap := newWrapperWithInvoker(&fakeInvoker{err: tgerr.New(420, "FLOOD_WAIT_300")})

		_, err := wrap.ResolvePeer(t.Context(), "777001")
		if _, flood := tgerr.AsFloodWait(err); !flood {
			t.Fatalf("err = %v, want the FLOOD_WAIT", err)
		}

		time.Sleep(300 * time.Second)

		server := &dialogServer{total: 1000, newest: time.Now()}
		wrap.api = tg.NewClient(folderServers{main: server, archive: emptyArchive()})

		wantResolved(t, wrap, server, 5)

		if got := len(server.requests); got != 1 {
			t.Errorf("requests = %d, want the newest page", got)
		}
	})
}

// failLaterPagesInvoker fails every dialog page but the first of a list.
type failLaterPagesInvoker struct{ folderServers }

func (f failLaterPagesInvoker) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	if req, ok := input.(*tg.MessagesGetDialogsRequest); ok && req.OffsetDate != 0 {
		return errTestBoom
	}

	return f.folderServers.Invoke(ctx, input, output)
}

// A scan that failed has not read the list, so the next look still goes down to
// where the last complete read began.
func TestWarmDialogsCache_FailureKeepsTheFloor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		servers := folderServers{main: &dialogServer{total: 1000, newest: time.Now()}, archive: emptyArchive()}
		wrap := newWrapperWithInvoker(servers)

		wantUnresolved(t, wrap)

		floor := wrap.dialogsRead.Load()

		time.Sleep(warmScanInterval)

		wrap.api = tg.NewClient(failLaterPagesInvoker{servers})

		err := wrap.warmDialogsCache(t.Context())
		if !errors.Is(err, errTestBoom) || wrap.dialogsRead.Load() != floor {
			t.Errorf("err = %v, floor moved by %d; want the failure and the floor kept", err, wrap.dialogsRead.Load()-floor)
		}
	})
}

// A request that failed because its caller ran out of time says nothing about
// the list, whatever the error.
func TestLookupFailures_AreNotHeldForADeadCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		wrap := newWrapperWithInvoker(&fakeInvoker{err: errTestBoom})

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()

		time.Sleep(2 * time.Second)

		_ = wrap.refreshContacts(ctx)
		_ = wrap.readRecentDialogs(ctx)
		_ = wrap.warmDialogsCache(ctx)

		synctest.Wait()

		if wrap.contacts.Load() != nil || wrap.recentFailure.Load() != nil || wrap.warmFailure.Load() != nil {
			t.Errorf("held: contacts %v, recent dialogs %v, scan %v; want none",
				wrap.contacts.Load(), wrap.recentFailure.Load(), wrap.warmFailure.Load())
		}
	})
}

func TestResolvePeer_ScansTheWholeListOnceAnHour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := &dialogServer{total: 1000}
		wrap := newWrapperWithInvoker(folderServers{main: server, archive: emptyArchive()})

		// The newest page, then a scan: ten full pages and the
		// empty one that ends the list.
		for step, want := range []int{12, 1, 12} {
			server.requests = nil

			wantUnresolved(t, wrap)

			if got := len(server.requests); got != want {
				t.Errorf("lookup %d: requests = %d, want %d", step, got, want)
			}

			time.Sleep(warmScanInterval / 2)
		}
	})
}

// A list over the scan cap is never read in full, but new dialogs are still
// found while the next scan is held off.
func TestResolvePeer_CappedScanStillFindsNewDialogs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := &dialogServer{endless: true, total: 1 << 20, newest: time.Now()}
		wrap := newWrapperWithInvoker(folderServers{main: server, archive: emptyArchive()})

		wantUnresolved(t, wrap)

		wrap.cache = NewPeerCache()
		server.requests = nil

		wantResolved(t, wrap, server, 99)

		if got := len(server.requests); got > 4 {
			t.Errorf("requests = %d, want the recent pages alone", got)
		}
	})
}

// Peers seen in replies and updates must not push out what a scan stored: the
// next scan may be an hour away.
func TestResolvePeer_SeenUsersDoNotEvictAScannedDialog(t *testing.T) {
	server := &dialogServer{total: 1000}
	wrap := newWrapperWithInvoker(folderServers{main: server, archive: emptyArchive()})

	wantUnresolved(t, wrap)

	seen := make([]InputPeer, 3*maxCacheEntries)
	for idx := range seen {
		seen[idx] = InputPeer{Type: PeerUser, ID: int64(5_000_000 + idx), AccessHash: 1}
	}

	for batch := range slices.Chunk(seen, 100) {
		wrap.cache.StoreSeen(batch)
	}

	server.requests = nil

	wantResolved(t, wrap, server, 999)

	if got := len(server.requests); got != 0 {
		t.Errorf("requests = %d, want the cached hash", got)
	}
}

// floodAfterInvoker answers dialog requests with an empty list, and with a
// FLOOD_WAIT once the first few are through.
type floodAfterInvoker struct{ allowed, asked int }

func (f *floodAfterInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	if _, ok := input.(*tg.MessagesGetDialogsRequest); !ok {
		return errUnexpectedRequest
	}

	f.asked++
	if f.asked > f.allowed {
		return tgerr.New(420, "FLOOD_WAIT_300")
	}

	return encodeAndDecode(&tg.MessagesDialogs{}, output)
}

// A FLOOD_WAIT on the dialog list stops the lookup that drew it and holds the
// next one, whether the recent dialogs or the full scan ran into it.
func TestResolvePeer_DialogFloodHoldsEveryDialogRequest(t *testing.T) {
	for name, tc := range map[string]struct{ allowed, asked int }{
		"recent dialogs": {0, 2},
		"full scan":      {2, 4},
	} {
		invoker := &floodAfterInvoker{allowed: tc.allowed}
		wrap := newWrapperWithInvoker(invoker)

		for range 2 {
			_, err := wrap.ResolvePeer(t.Context(), "777001")
			if _, flood := tgerr.AsFloodWait(err); !flood || invoker.asked != tc.asked {
				t.Errorf("%s: err = %v, dialog requests = %d; want the FLOOD_WAIT after %d", name, err, invoker.asked, tc.asked)
			}
		}
	}
}

func TestResolvePeer_LogsWhereANumericPeerWasFound(t *testing.T) {
	var out bytes.Buffer

	dialogs := folderServers{main: &dialogServer{total: 1000, newest: time.Now()}, archive: emptyArchive()}
	wrap := newWrapperWithInvoker(&contactsInvoker{contact: userWithHash(424242, 77), dialogs: dialogs})
	wrap.LogTo(slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug})))

	for _, step := range []struct{ peer, want string }{
		{"424242", "found_in=contacts requests=2"}, // the own profile fails, so every lookup asks for it
		{"424242", "found_in=cache requests=0"},
		{int64ToString(dialogUserID(5)), `found_in="recent dialogs" requests=3`},
		{int64ToString(dialogUserID(500)), `found_in="full scan" requests=18`},
		{"777001", "found_in=nothing requests=6"},
	} {
		out.Reset()

		_, err := wrap.ResolvePeer(t.Context(), step.peer)
		if err != nil || !strings.Contains(out.String(), step.want) || strings.Count(out.String(), "\n") != 1 {
			t.Errorf("peer %s: err = %v, log = %q; want one record with %q", step.peer, err, out.String(), step.want)
		}
	}
}
