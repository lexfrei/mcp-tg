package telegram

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

// dialogLister is either listing a tool can page: the Wrapper or the
// PeerAllowlist over it.
type dialogLister interface {
	GetDialogsResult(ctx context.Context, opts DialogOpts) (DialogResult, error)
}

// walkDialogPages follows Next from page to page the way a caller does and
// returns every dialog ID in the order it came.
func walkDialogPages(t *testing.T, lister dialogLister, limit int) []int64 {
	t.Helper()

	return walkDialogPagesFrom(t, lister, DialogOpts{Limit: limit})
}

func walkDialogPagesFrom(t *testing.T, lister dialogLister, opts DialogOpts) []int64 {
	t.Helper()

	var ids []int64

	limit := opts.Limit

	for range 1000 {
		result, err := lister.GetDialogsResult(t.Context(), opts)
		if err != nil {
			t.Fatalf("page after %v: %v", ids, err)
		}

		ids = append(ids, dialogIDs(result.Dialogs)...)

		if !result.HasMore {
			if result.Next != nil {
				t.Errorf("limit %d: a finished listing still has a cursor %+v", limit, *result.Next)
			}

			return ids
		}

		if result.Next == nil {
			t.Fatalf("limit %d: hasMore without a cursor after %v", limit, ids)
		}

		opts = *result.Next
	}

	t.Fatalf("limit %d: the pages never end", limit)

	return nil
}

func wantDialogIDs(total int) []int64 {
	ids := make([]int64, total)
	for idx := range ids {
		ids[idx] = dialogUserID(idx)
	}

	return ids
}

// Dialogs that share a second, and pinned dialogs older than all the rest,
// come exactly once whatever the page size, including pages that end inside
// the pinned ones.
func TestWrapper_DialogPagesListEveryDialogOnce(t *testing.T) {
	for _, limit := range []int{1, 2, 3, 5, 7, 100, 130, 1000} {
		wrapper := newWrapperWithInvoker(&dialogServer{total: 250, perDate: 4, pinned: 5})

		if ids := walkDialogPages(t, wrapper, limit); !slices.Equal(ids, wantDialogIDs(250)) {
			t.Errorf("limit %d: ids = %v, want each of the 250 dialogs once, in order", limit, ids)
		}
	}
}

func TestPeerAllowlist_DialogPagesListEveryAllowedDialogOnce(t *testing.T) {
	want := []int64{1001, 1004, 1006, 1007, 1150, 1249}
	entries := []string{"1001", "1004", "1006", "1007", "1150", "1249", "77"}

	for _, limit := range []int{1, 2, 3, 100} {
		list := allowlistOverServer(&dialogServer{total: 250, perDate: 4, pinned: 5}, entries...)

		if ids := walkDialogPages(t, list, limit); !slices.Equal(ids, want) {
			t.Errorf("limit %d: ids = %v, want %v", limit, ids, want)
		}
	}
}

// The archive can hold more pinned chats than one page: neither they nor the
// unpinned ones behind them may be lost.
func TestDialogPages_ReachPastAPageOfPinnedDialogs(t *testing.T) {
	for _, pinned := range []int{99, 100, 120} {
		for _, limit := range []int{1, 60, 100, 1000} {
			for _, archived := range []bool{false, true} {
				server := &dialogServer{total: 250, perDate: 4, pinned: pinned, archived: archived}
				opts := DialogOpts{Limit: limit, Archived: archived}

				if ids := walkDialogPagesFrom(t, newWrapperWithInvoker(server), opts); !slices.Equal(ids, wantDialogIDs(250)) {
					t.Errorf("%d pinned, %+v: ids = %v, want each of the 250 dialogs once, in order", pinned, opts, ids)
				}

				list := allowlistOverServer(server, "1098", "1110", "1130", "1249", "77")

				if ids := walkDialogPagesFrom(t, list, opts); !slices.Equal(ids, []int64{1098, 1110, 1130, 1249}) {
					t.Errorf("%d pinned, %+v: allowed ids = %v, want all four", pinned, opts, ids)
				}
			}
		}
	}
}

// The cache warm reads the same list, and a peer it misses stays unresolvable
// by its ID.
func TestWarmFolder_ReachesPastAPageOfPinnedDialogs(t *testing.T) {
	for _, pinned := range []int{99, 100, 120} {
		for folderID, archived := range map[int]bool{0: false, warmArchiveFolderID: true} {
			wrapper := newWrapperWithInvoker(&dialogServer{total: 250, pinned: pinned, archived: archived})

			err := wrapper.warmFolder(t.Context(), folderID, time.Time{})
			if err != nil {
				t.Fatalf("%d pinned, folder %d: %v", pinned, folderID, err)
			}

			for idx := range 250 {
				if _, hit := wrapper.cache.Lookup(PeerUser, dialogUserID(idx)); !hit {
					t.Errorf("%d pinned, folder %d: dialog %d is not cached", pinned, folderID, idx)

					break
				}
			}
		}
	}
}

// A dialog without a top message has no date, and the fake server answers a
// request from date zero with the first page. The scan goes on from a dated
// dialog before it.
func TestWarmFolder_ReachesPastUndatedDialogs(t *testing.T) {
	for name, server := range map[string]*dialogServer{
		"at the page boundary":        {total: 250, undated: undatedDialogs(99, 100)},
		"several at the boundary":     {total: 250, perDate: 4, undated: undatedDialogs(95, 101)},
		"right after pinned dialogs":  {total: 250, pinned: 99, undated: undatedDialogs(99, 100)},
		"a page of pinned dialogs":    {total: 250, pinned: 100, undated: undatedDialogs(0, 100)},
		"at the end of the list":      {total: 250, undated: undatedDialogs(249, 250)},
		"at the end of a full page":   {total: 200, undated: undatedDialogs(199, 200)},
		"with the boundary repeated":  {total: 250, inclusive: true, undated: undatedDialogs(249, 250)},
		"a last page of nothing else": {total: 250, undated: undatedDialogs(200, 250)},
	} {
		for folderID, archived := range map[int]bool{0: false, warmArchiveFolderID: true} {
			server.archived = archived
			wrapper := newWrapperWithInvoker(server)

			err := wrapper.warmFolder(t.Context(), folderID, time.Time{})
			if err != nil {
				t.Errorf("%s, folder %d: %v", name, folderID, err)
			}

			for idx := range server.total {
				if _, hit := wrapper.cache.Lookup(PeerUser, dialogUserID(idx)); !hit {
					t.Errorf("%s, folder %d: dialog %d is not cached", name, folderID, idx)

					break
				}
			}
		}
	}
}

func undatedDialogs(from, to int) map[int]bool {
	undated := make(map[int]bool, to-from)
	for idx := from; idx < to; idx++ {
		undated[idx] = true
	}

	return undated
}

// A full page without a dated dialog hides whatever follows it, so the scan
// is held as a failure and not taken for a finished one.
func TestWarmDialogsCache_HoldsAScanStoppedByUndatedDialogs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopped := &dialogServer{total: 250, undated: undatedDialogs(100, 200)}
		wrapper := newWrapperWithInvoker(folderServers{main: stopped, archive: &dialogServer{archived: true}})

		for range 2 {
			err := wrapper.warmDialogsCache(t.Context())
			if !errors.Is(err, ErrDialogScanStalled) || wrapper.warmedAt.Load() != 0 || len(stopped.requests) != 2 {
				t.Errorf("err = %v, warmedAt = %d, requests = %d; want the failure held after one scan of two pages",
					err, wrapper.warmedAt.Load(), len(stopped.requests))
			}
		}

		stopped.undated = nil

		time.Sleep(warmRetryFirst)

		err := wrapper.warmDialogsCache(t.Context())
		if err != nil || wrapper.warmedAt.Load() == 0 {
			t.Errorf("err = %v, warmedAt = %d; want a completed scan on the retry", err, wrapper.warmedAt.Load())
		}
	})
}

// folderServers answers for the main list and the archive, each with its own
// server.
type folderServers struct {
	main, archive *dialogServer
}

func (servers folderServers) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	var folderID int

	switch req := input.(type) {
	case *tg.MessagesGetDialogsRequest:
		folderID = req.FolderID
	case *tg.MessagesGetPinnedDialogsRequest:
		folderID = req.FolderID
	}

	if folderID == warmArchiveFolderID {
		return servers.archive.Invoke(ctx, input, output)
	}

	return servers.main.Invoke(ctx, input, output)
}

// A warm that could not read the pinned list is incomplete: it is held and
// retried like one that failed on a page, never taken for a finished scan.
func TestWarmDialogsCache_HoldsAFailedPinnedList(t *testing.T) {
	for name, failsInArchive := range map[string]bool{"main": false, "archive": true} {
		synctest.Test(t, func(t *testing.T) {
			servers := folderServers{
				main:    &dialogServer{total: 150, pinned: 100},
				archive: &dialogServer{total: 150, pinned: 100, archived: true},
			}

			failing := servers.main
			if failsInArchive {
				failing = servers.archive
			}

			failing.pinnedErr = errTestBoom
			wrapper := newWrapperWithInvoker(servers)

			for range 2 {
				err := wrapper.warmDialogsCache(t.Context())
				if !errors.Is(err, errTestBoom) || wrapper.warmedAt.Load() != 0 || len(failing.requests) != 1 {
					t.Errorf("%s: err = %v, warmedAt = %d, requests = %d; want the failure held after one scan",
						name, err, wrapper.warmedAt.Load(), len(failing.requests))
				}
			}

			failing.pinnedErr = nil

			time.Sleep(warmRetryFirst)

			err := wrapper.warmDialogsCache(t.Context())
			if err != nil || wrapper.warmedAt.Load() == 0 {
				t.Errorf("%s: err = %v, warmedAt = %d; want a completed scan on the retry", name, err, wrapper.warmedAt.Load())
			}
		})
	}
}

// A listing without the pinned chats it could not read would look complete.
func TestDialogPages_FailWhenThePinnedListFails(t *testing.T) {
	for _, archived := range []bool{false, true} {
		server := &dialogServer{total: 250, pinned: 100, archived: archived, pinnedErr: errTestBoom}

		for name, lister := range map[string]dialogLister{
			"wrapper": newWrapperWithInvoker(server), "allowlist": allowlistOverServer(server, "1249"),
		} {
			result, err := lister.GetDialogsResult(t.Context(), DialogOpts{Limit: 1000, Archived: archived})
			if !errors.Is(err, errTestBoom) || len(result.Dialogs) != 0 {
				t.Errorf("%s, archived %v: %d dialogs, err = %v; want the failure alone", name, archived, len(result.Dialogs), err)
			}
		}
	}
}

// The place of a pinned dialog is the chat alone: neither its date nor its
// message, which it may not have, orders it.
func TestContinueAfter_NamesAPinnedDialogByPeerAlone(t *testing.T) {
	peer := InputPeer{Type: PeerUser, ID: 1, AccessHash: 7}

	for _, dlg := range []Dialog{
		{Peer: peer, Pinned: true},
		{Peer: peer, Pinned: true, TopMessageID: 5, LastMessageDate: 9},
	} {
		next := continueAfter(DialogOpts{Limit: 1}, []Dialog{dlg})
		if next == nil || next.OffsetDate != 0 || next.OffsetID != 0 || next.OffsetPeer == nil || *next.OffsetPeer != peer {
			t.Errorf("next = %+v, want the peer alone", next)
		}
	}
}

// Basic groups have no access hash by design, so its absence does not keep one
// from marking a place.
func TestContinueAfter_NamesABasicGroupWithoutAnAccessHash(t *testing.T) {
	peer := InputPeer{Type: PeerChat, ID: 1}

	next := continueAfter(DialogOpts{Limit: 1}, []Dialog{{Peer: peer, TopMessageID: 5, LastMessageDate: 9}})
	if next == nil || next.OffsetDate != 9 || next.OffsetID != 5 || next.OffsetPeer == nil || *next.OffsetPeer != peer {
		t.Errorf("next = %+v, want the date, the message and the group", next)
	}
}

// The archive's folder row takes a place on the page but is no dialog, so a
// page of one must read past it.
func TestWrapper_DialogPagesReadPastTheFolderRow(t *testing.T) {
	wrapper := newWrapperWithInvoker(&dialogServer{total: 3, folderRow: true})

	if ids := walkDialogPages(t, wrapper, 1); !slices.Equal(ids, wantDialogIDs(3)) {
		t.Errorf("ids = %v, want all three dialogs", ids)
	}
}

// An unpinned dialog without a date, or one without an access hash, cannot
// mark a place in the list.
// The cursor steps back to one that can, so the next page repeats it and
// skips nothing.
func TestWrapper_DialogCursorStepsBackToAUsableDialog(t *testing.T) {
	for name, server := range map[string]*dialogServer{
		"undated":  {total: 6, undated: map[int]bool{2: true}},
		"hashless": {total: 6, hashless: map[int]bool{2: true}},
	} {
		wrapper := newWrapperWithInvoker(server)

		if ids := walkDialogPages(t, wrapper, 3); !slices.Equal(ids, []int64{1000, 1001, 1002, 1002, 1003, 1004, 1005}) {
			t.Errorf("%s: ids = %v, want 1002 repeated and nothing skipped", name, ids)
		}
	}
}

func TestWrapper_DialogCursorIsAbsentWithoutAUsableDialog(t *testing.T) {
	wrapper := newWrapperWithInvoker(&dialogServer{total: 6, undated: map[int]bool{0: true}})

	result, err := wrapper.GetDialogsResult(t.Context(), DialogOpts{Limit: 1})
	if err != nil || !result.HasMore || result.Next != nil {
		t.Errorf("hasMore = %v, next = %v, err = %v; want more and no cursor", result.HasMore, result.Next, err)
	}
}

// A list that ends exactly at the limit has nothing to continue to.
func TestWrapper_DialogsEndingAtTheLimitHaveNoMore(t *testing.T) {
	result, err := newWrapperWithInvoker(&dialogServer{total: 3}).GetDialogsResult(t.Context(), DialogOpts{Limit: 3})
	if err != nil || result.HasMore || result.Next != nil {
		t.Errorf("hasMore = %v, next = %v, err = %v; want the end of the list", result.HasMore, result.Next, err)
	}
}

// A cursor of a peer alone names a pinned chat. Once the chat is unpinned its
// place says nothing about the pinned ones: going on from it would skip the
// newer chats, and starting over silently would list everything again.
func TestWrapper_DialogCursorWhoseChatIsNotPinnedFails(t *testing.T) {
	wrapper := newWrapperWithInvoker(&dialogServer{total: 250, pinned: 2})

	for name, idx := range map[string]int{"on the first page": 50, "past it": 200} {
		unpinned := &InputPeer{Type: PeerUser, ID: dialogUserID(idx), AccessHash: 1}

		_, err := wrapper.GetDialogsResult(t.Context(), DialogOpts{Limit: 10, OffsetPeer: unpinned})
		if !errors.Is(err, ErrDialogCursorLost) {
			t.Errorf("%s: err = %v, want ErrDialogCursorLost", name, err)
		}
	}
}

// Where the scan stopped is marked by an unlisted chat, which the caller may
// not address and should not learn of: the cursor is a date alone. Dialogs
// sharing the second at the boundary must not fall between the two calls.
func TestPeerAllowlist_DialogCursorAtTheScanCapNamesNoPeer(t *testing.T) {
	// The cap falls after dialog 4999, which shares its second with 5000.
	server := &dialogServer{total: 5300, perDate: 3}
	list := allowlistOverServer(server, "1000", "6000", "6200", "77")

	first, err := list.GetDialogsResult(t.Context(), DialogOpts{Limit: 100})
	if err != nil || !first.HasMore || first.Next == nil {
		t.Fatalf("hasMore = %v, next = %v, err = %v; want a cursor at the cap", first.HasMore, first.Next, err)
	}

	if first.Next.OffsetPeer != nil || first.Next.OffsetID != 0 || first.Next.OffsetDate == 0 {
		t.Errorf("next = %+v, want a date alone", *first.Next)
	}

	if ids := walkDialogPages(t, list, 100); !slices.Equal(ids, []int64{1000, 6000, 6200}) {
		t.Errorf("ids = %v, want the dialogs past the cap too", ids)
	}
}
