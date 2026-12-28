package telegram

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

// dialogServer answers messages.getDialogs from a list of user dialogs,
// newest first, the way the server does: a MessagesDialogsSlice whose
// dialogs carry only the peer and the top message ID, with the message
// dates in the Messages array next to them. The PeerAllowlist under test
// wraps a real Wrapper over it, so every cursor field the walk uses has to
// come out of extractDialogs.
type dialogServer struct {
	// total is the number of dialogs; endless serves full pages forever.
	total   int
	endless bool
	// perDate dialogs share each timestamp, so a date-only cursor would
	// skip the rest of a group.
	perDate int
	// inclusive repeats the cursor's own dialog at the top of the next
	// page, as a server treating the boundary as non-strict would.
	inclusive bool
	// stuck ignores the cursor and serves the first page every time.
	stuck bool
	// undated leaves these dialogs' top messages out of the reply, so the
	// dialogs come out without a date.
	undated map[int]bool
	// hashless dialogs' users come without an access hash.
	hashless map[int]bool
	// folderRow puts the archive's dialogFolder row at the top of the first
	// page, in the place of one dialog: a full page that converts to one
	// dialog fewer than asked for.
	folderRow bool
	// pinned puts this many pinned dialogs at the top of the list, each
	// with a top message older than every other dialog's. The server repeats
	// them ahead of a later page unless the request excludes them.
	pinned int
	// archived makes this the archive: its dialogs carry the folder, and a
	// request for the main list is an error.
	archived bool
	// archivedAt files these dialogs of a main list under the archive, which
	// the server returns with it when the request names no folder.
	archivedAt func(idx int) bool
	// pinnedErr answers the request for the pinned list.
	pinnedErr error
	// newest dates the first unpinned dialogs; each later group is a second
	// older. Zero is a date long past.
	newest time.Time

	requests []*tg.MessagesGetDialogsRequest
}

func dialogUserID(idx int) int64 { return int64(1000 + idx) }

func (server *dialogServer) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	if pinnedReq, ok := input.(*tg.MessagesGetPinnedDialogsRequest); ok {
		if (pinnedReq.FolderID == warmArchiveFolderID) != server.archived {
			return errUnexpectedRequest
		}

		if server.pinnedErr != nil {
			return server.pinnedErr
		}

		pinned := server.page(0, server.pinned)

		return encodeAndDecode(&tg.MessagesPeerDialogs{
			Dialogs: pinned.Dialogs, Messages: pinned.Messages, Users: pinned.Users,
		}, output)
	}

	req, ok := input.(*tg.MessagesGetDialogsRequest)
	if !ok || (req.FolderID == warmArchiveFolderID) != server.archived {
		return errUnexpectedRequest
	}

	server.requests = append(server.requests, req)

	page := server.page(server.start(req), req.Limit)

	if req.OffsetDate != 0 && !req.ExcludePinned {
		pinned := server.page(0, server.pinned)
		page.Dialogs = append(pinned.Dialogs, page.Dialogs[:min(len(page.Dialogs), req.Limit-server.pinned)]...)
		page.Messages = append(pinned.Messages, page.Messages...)
		page.Users = append(pinned.Users, page.Users...)
	}

	return encodeAndDecode(page, output)
}

func (server *dialogServer) accessHash(idx int) int64 {
	if server.hashless[idx] {
		return 0
	}

	return dialogUserID(idx) * 7
}

func (server *dialogServer) date(idx int) int {
	if idx < server.pinned {
		return server.pinned - idx
	}

	newest := 100000
	if !server.newest.IsZero() {
		newest = int(server.newest.Unix())
	}

	return newest - idx/max(server.perDate, 1)
}

// start is the index the page begins at: after the cursor's dialog, found
// by its peer; or, with a date alone, at the first dialog older than it.
func (server *dialogServer) start(req *tg.MessagesGetDialogsRequest) int {
	if server.stuck || req.OffsetDate == 0 {
		return 0
	}

	if user, ok := req.OffsetPeer.(*tg.InputPeerUser); ok {
		idx := int(user.UserID - dialogUserID(0))
		if idx < server.pinned {
			return server.total
		}

		if server.inclusive {
			return idx
		}

		return idx + 1
	}

	idx := server.pinned
	for server.date(idx) >= req.OffsetDate {
		idx++
	}

	return idx
}

func (server *dialogServer) page(start, limit int) *tg.MessagesDialogsSlice {
	slice := &tg.MessagesDialogsSlice{Count: server.total}

	if server.folderRow && start == 0 {
		slice.Dialogs = append(slice.Dialogs, &tg.DialogFolder{
			Folder: tg.Folder{ID: warmArchiveFolderID, Title: "Archived Chats"},
			Peer:   &tg.PeerChannel{ChannelID: 1},
		})
		limit--
	}

	end := start + limit
	if !server.endless {
		end = min(end, server.total)
	}

	for idx := start; idx < end; idx++ {
		userID := dialogUserID(idx)
		dialog := &tg.Dialog{Peer: &tg.PeerUser{UserID: userID}, TopMessage: idx + 1, Pinned: idx < server.pinned}

		if server.archived || server.archivedAt != nil && server.archivedAt(idx) {
			dialog.SetFolderID(warmArchiveFolderID)
		}

		slice.Dialogs = append(slice.Dialogs, dialog)
		slice.Users = append(slice.Users, &tg.User{ID: userID, AccessHash: server.accessHash(idx)})

		if !server.undated[idx] {
			slice.Messages = append(slice.Messages, &tg.Message{
				ID: idx + 1, PeerID: &tg.PeerUser{UserID: userID}, Date: server.date(idx),
			})
		}
	}

	return slice
}

func allowlistOverServer(server *dialogServer, entries ...string) *PeerAllowlist {
	return NewPeerAllowlist(newWrapperWithInvoker(server), entries)
}

func dialogIDs(dialogs []Dialog) []int64 {
	ids := make([]int64, 0, len(dialogs))
	for _, dialog := range dialogs {
		ids = append(ids, dialog.Peer.ID)
	}

	return ids
}

// The dates of the top messages live next to the dialogs, not in them:
// extractDialogs must join them, matching the chat as well as the ID.
func TestExtractDialogs_TakesTheTopMessageDate(t *testing.T) {
	dialogs := extractDialogs(&tg.MessagesDialogsSlice{
		Dialogs: []tg.DialogClass{&tg.Dialog{Peer: &tg.PeerUser{UserID: 1}, TopMessage: 5}},
		Messages: []tg.MessageClass{
			&tg.Message{ID: 5, PeerID: &tg.PeerChannel{ChannelID: 1}, Date: 111},
			&tg.Message{ID: 5, PeerID: &tg.PeerUser{UserID: 1}, Date: 222},
		},
	})

	if len(dialogs) != 1 || dialogs[0].LastMessageDate != 222 || dialogs[0].TopMessageID != 5 {
		t.Errorf("dialogs = %+v, want the user's message 5 dated 222", dialogs)
	}
}

// A service message (a member joined, the group was created) is often a
// quiet chat's newest one, and dates the dialog just the same.
func TestExtractDialogs_DatesByAServiceTopMessage(t *testing.T) {
	dialogs := extractDialogs(&tg.MessagesDialogsSlice{
		Dialogs: []tg.DialogClass{&tg.Dialog{Peer: &tg.PeerChat{ChatID: 3}, TopMessage: 5}},
		Messages: []tg.MessageClass{
			&tg.MessageService{ID: 5, Date: 333, PeerID: &tg.PeerChat{ChatID: 3}, Action: &tg.MessageActionChatCreate{}},
		},
		Chats: []tg.ChatClass{&tg.Chat{ID: 3, Title: "group"}},
	})

	if len(dialogs) != 1 || dialogs[0].LastMessageDate != 333 {
		t.Errorf("dialogs = %+v, want the group dated 333 by its service message", dialogs)
	}
}

// An allowed chat past the first source page is found, paging by the full
// cursor: dialogs 99 to 101 share a date, and a date-only cursor would skip
// 100 and 101.
func TestPeerAllowlist_DialogsPageThroughTheWrapper(t *testing.T) {
	server := &dialogServer{total: 250, perDate: 3}
	list := allowlistOverServer(server, "1100", "1149")

	dialogs, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("GetDialogs: %v", err)
	}

	if ids := dialogIDs(dialogs); len(ids) != 2 || ids[0] != 1100 || ids[1] != 1149 {
		t.Fatalf("dialogs = %v, want 1100 and 1149", ids)
	}

	if len(server.requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(server.requests))
	}

	second := server.requests[1]
	peer, _ := second.OffsetPeer.(*tg.InputPeerUser)

	if second.OffsetDate != server.date(99) || second.OffsetID != 100 || peer == nil ||
		peer.UserID != 1099 || peer.AccessHash != 1099*7 {
		t.Errorf("second request cursor = (%d, %d, %v), want dialog 99's (%d, 100, user 1099)",
			second.OffsetDate, second.OffsetID, second.OffsetPeer, server.date(99))
	}
}

// Once every entry has turned up, the walk stops, though the page is short
// of the limit and the dialog list goes on.
func TestPeerAllowlist_DialogsStopOnceEveryEntryTurnedUp(t *testing.T) {
	server := &dialogServer{total: 250}
	list := allowlistOverServer(server, "1005")

	dialogs, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("GetDialogs: %v", err)
	}

	if len(dialogs) != 1 || len(server.requests) != 1 {
		t.Errorf("dialogs = %v over %d request(s), want 1005 from one", dialogIDs(dialogs), len(server.requests))
	}
}

// Once the page holds limit allowed dialogs, nothing more is read.
func TestPeerAllowlist_DialogsStopAtTheLimit(t *testing.T) {
	server := &dialogServer{total: 250}
	list := allowlistOverServer(server, "1000", "1001", "1200")

	dialogs, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 2})
	if err != nil {
		t.Fatalf("GetDialogs: %v", err)
	}

	if len(dialogs) != 2 || len(server.requests) != 1 {
		t.Errorf("dialogs = %v over %d request(s), want 2 from one", dialogIDs(dialogs), len(server.requests))
	}
}

func TestPeerAllowlist_DialogsReportsOverflowAtSourceEnd(t *testing.T) {
	server := &dialogServer{total: 2}
	list := allowlistOverServer(server, "1000", "1001")

	result, err := list.GetDialogsResult(context.Background(), DialogOpts{Limit: 1})
	if err != nil {
		t.Fatalf("GetDialogsResult: %v", err)
	}
	if len(result.Dialogs) != 1 || !result.HasMore {
		t.Errorf("dialogs = %v, hasMore = %v; want one dialog with another allowed one left",
			dialogIDs(result.Dialogs), result.HasMore)
	}
}

// An entry that never turns up costs a bounded walk: 50 pages, 5000 dialogs.
func TestPeerAllowlist_DialogsStopAtThePageCap(t *testing.T) {
	server := &dialogServer{endless: true}
	list := allowlistOverServer(server, "1")

	result, err := list.GetDialogsResult(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("GetDialogsResult: %v", err)
	}

	if len(result.Dialogs) != 0 || !result.HasMore || len(server.requests) != allowlistDialogsMaxPages {
		t.Errorf("dialogs = %v, hasMore = %v over %d request(s), want none, true over %d",
			dialogIDs(result.Dialogs), result.HasMore, len(server.requests), allowlistDialogsMaxPages)
	}
}

// A cursor that does not move would read the same page forever.
func TestPeerAllowlist_DialogsStopOnAStuckCursor(t *testing.T) {
	server := &dialogServer{total: 250, stuck: true}
	list := allowlistOverServer(server, "1")

	_, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("GetDialogs: %v", err)
	}

	if len(server.requests) != 2 {
		t.Errorf("requests = %d, want 2: the repeat shows the cursor is stuck", len(server.requests))
	}
}

// A server that repeats the boundary dialog must not list it twice.
func TestPeerAllowlist_DialogsDedupeOverlappingPages(t *testing.T) {
	server := &dialogServer{total: 250, inclusive: true}
	list := allowlistOverServer(server, "1099", "1150")

	dialogs, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("GetDialogs: %v", err)
	}

	if ids := dialogIDs(dialogs); len(ids) != 2 || ids[0] != 1099 || ids[1] != 1150 {
		t.Errorf("dialogs = %v, want 1099 and 1150 once each", ids)
	}

	if len(server.requests) != 2 {
		t.Errorf("requests = %d, want 2", len(server.requests))
	}
}

// The list ends on a short page: an entry that never turns up costs the
// pages up to it, not one more request for an empty page.
func TestPeerAllowlist_DialogsEndOnAShortPage(t *testing.T) {
	server := &dialogServer{total: 150}
	list := allowlistOverServer(server, "1")

	dialogs, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("GetDialogs: %v", err)
	}

	if len(dialogs) != 0 || len(server.requests) != 2 {
		t.Errorf("dialogs = %v over %d request(s), want none over 2", dialogIDs(dialogs), len(server.requests))
	}
}

// A full page whose cursor cannot advance (stuck, or no dialog on it that is
// dated or pinned) stops the walk without reaching the end of the list, so it
// must not read as "no more": later listed chats may exist past it.
func TestPeerAllowlist_DialogsStalledCursorKeepsHasMore(t *testing.T) {
	for name, server := range map[string]*dialogServer{
		"stuck":   {total: 250, stuck: true},
		"undated": {total: 250, undated: undatedDialogs(0, 100)},
	} {
		result, err := allowlistOverServer(server, "1").GetDialogsResult(context.Background(), DialogOpts{Limit: 100})
		if err != nil || !result.HasMore || result.Next != nil {
			t.Errorf("%s: hasMore = %v, next = %v, err = %v; want more and no cursor after a stall", name, result.HasMore, result.Next, err)
		}
	}
}

// Without the allowlist the same stall must not read as the end either.
func TestWrapper_DialogsStalledCursorKeepsHasMore(t *testing.T) {
	for name, tc := range map[string]struct {
		server *dialogServer
		want   bool
	}{
		"stuck":   {server: &dialogServer{total: 250, stuck: true}, want: true},
		"undated": {server: &dialogServer{total: 250, undated: undatedDialogs(100, 200)}, want: true},
		"ended":   {server: &dialogServer{total: 150}, want: false},
	} {
		result, err := newWrapperWithInvoker(tc.server).GetDialogsResult(context.Background(), DialogOpts{Limit: 300})
		if err != nil || result.HasMore != tc.want {
			t.Errorf("%s: %d dialogs, hasMore = %v, err = %v; want hasMore %v",
				name, len(result.Dialogs), result.HasMore, err, tc.want)
		}
	}
}

// A last dialog without a date gives no usable cursor: a zero offset_date
// is what the first page is requested with. The listing goes on from a dated
// dialog before it, or from the first unpinned one when only pinned dialogs
// are, in one call and with every dialog once.
func TestDialogPages_ReachPastAnUndatedLastDialog(t *testing.T) {
	for name, server := range map[string]*dialogServer{
		"at the page boundary":       {total: 250, undated: undatedDialogs(99, 100)},
		"several at the boundary":    {total: 250, perDate: 4, undated: undatedDialogs(95, 101)},
		"right after pinned dialogs": {total: 250, pinned: 99, undated: undatedDialogs(99, 100)},
		"a page of pinned dialogs":   {total: 250, pinned: 100, undated: undatedDialogs(0, 100)},
		"at the end of a full page":  {total: 200, undated: undatedDialogs(199, 200)},
	} {
		for _, archived := range []bool{false, true} {
			server.archived = archived
			last := dialogUserID(server.total - 1)

			result, err := newWrapperWithInvoker(server).GetDialogsResult(t.Context(), DialogOpts{Limit: 1000, Archived: archived})
			if ids := dialogIDs(result.Dialogs); err != nil || result.HasMore || !slices.Equal(ids, wantDialogIDs(server.total)) {
				t.Errorf("%s, archived %v: hasMore = %v, err = %v, ids = %v; want the whole list once",
					name, archived, result.HasMore, err, ids)
			}

			list := allowlistOverServer(server, strconv.FormatInt(last, 10), "77")

			result, err = list.GetDialogsResult(t.Context(), DialogOpts{Limit: 100, Archived: archived})
			if ids := dialogIDs(result.Dialogs); err != nil || result.HasMore || !slices.Equal(ids, []int64{last}) {
				t.Errorf("%s, archived %v: hasMore = %v, err = %v, allowed ids = %v; want the last dialog",
					name, archived, result.HasMore, err, ids)
			}
		}
	}
}

// A full server page that converts short (the archive's folder row is not a
// dialog) is not the end of the list: the walk goes on to the next page.
func TestPeerAllowlist_DialogsReadPastAPageThatConvertsShort(t *testing.T) {
	server := &dialogServer{total: 250, folderRow: true}
	list := allowlistOverServer(server, "1150")

	dialogs, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("GetDialogs: %v", err)
	}

	if ids := dialogIDs(dialogs); len(ids) != 1 || ids[0] != 1150 || len(server.requests) != 2 {
		t.Errorf("dialogs = %v over %d request(s), want 1150 from the second page", ids, len(server.requests))
	}
}

// GetDialogsPage hands back the cursor of the next page while the reply is
// a full page, and none once a page comes back short.
func TestWrapper_GetDialogsPageEndsOnTheRawReply(t *testing.T) {
	server := &dialogServer{total: 150, folderRow: true}
	wrapper := newWrapperWithInvoker(server)

	first, err := wrapper.GetDialogsPage(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}

	if len(first.Dialogs) != 99 || first.Next == nil {
		t.Fatalf("first page = %d dialogs, next %v; want 99 and a cursor", len(first.Dialogs), first.Next)
	}

	if first.Next.OffsetDate != server.date(98) || first.Next.OffsetID != 99 || first.Next.OffsetPeer == nil ||
		first.Next.OffsetPeer.ID != dialogUserID(98) {
		t.Errorf("next = %+v, want dialog 98's cursor", *first.Next)
	}

	second, err := wrapper.GetDialogsPage(context.Background(), *first.Next)
	if err != nil {
		t.Fatalf("second page: %v", err)
	}

	if len(second.Dialogs) != 51 || second.Next != nil {
		t.Errorf("second page = %d dialogs, next %v; want the last 51 and no cursor", len(second.Dialogs), second.Next)
	}
}

// No missing-entry result is remembered: every call pays for a fresh scan.
func TestPeerAllowlist_DialogsMissingEntryScansEveryCall(t *testing.T) {
	server := &dialogServer{total: 150}
	list := allowlistOverServer(server, "1")

	for call := range 2 {
		dialogs, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
		if err != nil || len(dialogs) != 0 {
			t.Fatalf("call %d: dialogs = %v, err = %v; want none", call, dialogIDs(dialogs), err)
		}
	}

	if len(server.requests) != 4 {
		t.Errorf("requests = %d, want two full walks of 2", len(server.requests))
	}
}

// A cursor walk cannot count entries above its cursor as passed, so it reads
// to the end but still returns only allowed dialogs below the cursor.
func TestPeerAllowlist_DialogsCursorWalkReadsToEnd(t *testing.T) {
	server := &dialogServer{total: 300}
	list := allowlistOverServer(server, "1000", "1001", "1002")

	first, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 2})
	if ids := dialogIDs(first); err != nil || len(ids) != 2 || len(server.requests) != 1 {
		t.Fatalf("first page = %v over %d request(s), err = %v; want 2 dialogs from one", ids, len(server.requests), err)
	}

	second, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 2, OffsetDate: first[1].LastMessageDate})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}

	if ids := dialogIDs(second); len(ids) != 1 || ids[0] != 1002 || len(server.requests) != 4 {
		t.Errorf("second page = %v over %d total request(s), want 1002 from 4", ids, len(server.requests))
	}
}

// A dialog sharing the cursor's second is still listed when the server
// returns it; entries above the cursor are not remembered as passed.
func TestPeerAllowlist_DialogsCursorWalkKeepsAnEntryAtTheCursorDate(t *testing.T) {
	server := &dialogServer{total: 250, perDate: 2}
	list := allowlistOverServer(server, "1002", "1003")

	_, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("first call: %v", err)
	}

	cursor := &InputPeer{Type: PeerUser, ID: dialogUserID(2), AccessHash: dialogUserID(2) * 7}

	dialogs, err := list.GetDialogs(context.Background(), DialogOpts{
		Limit: 100, OffsetDate: server.date(2), OffsetID: 3, OffsetPeer: cursor,
	})
	if err != nil {
		t.Fatalf("paged call: %v", err)
	}

	if ids := dialogIDs(dialogs); len(ids) != 1 || ids[0] != 1003 || len(server.requests) != 4 {
		t.Errorf("dialogs = %v over %d total request(s), want 1003 from 4", ids, len(server.requests))
	}
}

// A full cursor orders by peer within a shared timestamp too. An allowed
// dialog after the cursor can sit beyond the first same-date source page.
func TestPeerAllowlist_DialogsFullCursorFindsAPeerBeyondTheSameDatePage(t *testing.T) {
	server := &dialogServer{total: 300, perDate: 300}
	list := allowlistOverServer(server, "1000", "1250")

	cursor := &InputPeer{Type: PeerUser, ID: 1000, AccessHash: 7000}
	dialogs, err := list.GetDialogs(context.Background(), DialogOpts{
		Limit: 100, OffsetDate: server.date(0), OffsetID: 1, OffsetPeer: cursor,
	})
	if ids := dialogIDs(dialogs); err != nil || len(ids) != 1 || ids[0] != 1250 {
		t.Errorf("dialogs = %v, err = %v; want 1250 after the cursor", ids, err)
	}
}

// A listed chat that moved below the cursor is found by reading on, without
// any sighting from an earlier call marking it as passed.
func TestPeerAllowlist_DialogsCursorWalkFindsAChatThatMovedDown(t *testing.T) {
	server := &dialogServer{total: 5000}
	list := allowlistOverServer(server, "1000", "1001", "1200")

	first, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 2})
	if err != nil || len(first) != 2 {
		t.Fatalf("first page = %v, err = %v; want 2 dialogs", dialogIDs(first), err)
	}

	second, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 2, OffsetDate: first[1].LastMessageDate})
	if ids := dialogIDs(second); err != nil || len(ids) != 1 || ids[0] != 1200 {
		t.Errorf("second page = %v, err = %v; want 1200, which now sits below the cursor", ids, err)
	}
}

// A walk from the top lists every allowed entry again on every call.
func TestPeerAllowlist_DialogsTopWalkListsEntriesSeenBefore(t *testing.T) {
	server := &dialogServer{total: 250}
	list := allowlistOverServer(server, "1005", "1150")

	for call := range 2 {
		dialogs, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
		if ids := dialogIDs(dialogs); err != nil || len(ids) != 2 || ids[0] != 1005 || ids[1] != 1150 {
			t.Fatalf("call %d: dialogs = %v, err = %v; want 1005 and 1150", call, ids, err)
		}
	}
}

// An undated allowed dialog is reached on every call, without a remembered
// floor or a cursor sighting deciding where it belongs.
func TestPeerAllowlist_DialogsUndatedEntryIsListedOnEveryWalk(t *testing.T) {
	server := &dialogServer{total: 250, undated: map[int]bool{150: true}}
	list := allowlistOverServer(server, "1005", "1150", "1")

	for call := range 2 {
		dialogs, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
		if ids := dialogIDs(dialogs); err != nil || len(ids) != 2 || ids[0] != 1005 || ids[1] != 1150 {
			t.Fatalf("call %d: dialogs = %v, err = %v; want 1005 and 1150", call, ids, err)
		}
	}
}
