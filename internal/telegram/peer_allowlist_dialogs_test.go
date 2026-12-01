package telegram

import (
	"context"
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
	// folderRow puts the archive's dialogFolder row at the top of the first
	// page, in the place of one dialog: a full page that converts to one
	// dialog fewer than asked for.
	folderRow bool

	requests []*tg.MessagesGetDialogsRequest
}

func dialogUserID(idx int) int64 { return int64(1000 + idx) }

func (server *dialogServer) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	req, ok := input.(*tg.MessagesGetDialogsRequest)
	if !ok {
		return errUnexpectedRequest
	}

	server.requests = append(server.requests, req)

	return encodeAndDecode(server.page(server.start(req), req.Limit), output)
}

func (server *dialogServer) date(idx int) int { return 100000 - idx/max(server.perDate, 1) }

// start is the index the page begins at: after the cursor's dialog, found
// by its peer; or, with a date alone, at the first dialog older than it.
func (server *dialogServer) start(req *tg.MessagesGetDialogsRequest) int {
	if server.stuck || req.OffsetDate == 0 {
		return 0
	}

	if user, ok := req.OffsetPeer.(*tg.InputPeerUser); ok {
		idx := int(user.UserID - dialogUserID(0))
		if server.inclusive {
			return idx
		}

		return idx + 1
	}

	idx := 0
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
		slice.Dialogs = append(slice.Dialogs, &tg.Dialog{Peer: &tg.PeerUser{UserID: userID}, TopMessage: idx + 1})
		slice.Users = append(slice.Users, &tg.User{ID: userID, AccessHash: userID * 7})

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

// An entry that never turns up costs a bounded walk: 50 pages, 5000 dialogs.
func TestPeerAllowlist_DialogsStopAtThePageCap(t *testing.T) {
	server := &dialogServer{endless: true}
	list := allowlistOverServer(server, "1")

	dialogs, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("GetDialogs: %v", err)
	}

	if len(dialogs) != 0 || len(server.requests) != allowlistDialogsMaxPages {
		t.Errorf("dialogs = %v over %d request(s), want none over %d",
			dialogIDs(dialogs), len(server.requests), allowlistDialogsMaxPages)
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

// A last dialog without a date gives no cursor: a zero offset_date would
// start the list over, so the walk stops there.
func TestPeerAllowlist_DialogsStopOnAnUndatedLastDialog(t *testing.T) {
	server := &dialogServer{total: 250, undated: map[int]bool{99: true}}
	list := allowlistOverServer(server, "1")

	_, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("GetDialogs: %v", err)
	}

	if len(server.requests) != 1 {
		t.Errorf("requests = %d, want 1: dialog 99 has no date to page from", len(server.requests))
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

// An entry missing from the dialog list sends the first walk to the end;
// the walks after it, within the window, do not repeat that.
func TestPeerAllowlist_DialogsRememberAMissingEntry(t *testing.T) {
	server := &dialogServer{total: 150}
	list := allowlistOverServer(server, "1")

	for call := range 2 {
		dialogs, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
		if err != nil || len(dialogs) != 0 {
			t.Fatalf("call %d: dialogs = %v, err = %v; want none", call, dialogIDs(dialogs), err)
		}
	}

	if len(server.requests) != 2 {
		t.Errorf("requests = %d, want the first walk's 2 and none from the second call", len(server.requests))
	}
}

// With one entry in the list and one missing, a walk within the window
// stops past the oldest allowed chat the full walk found.
func TestPeerAllowlist_DialogsStopPastTheRememberedFloor(t *testing.T) {
	server := &dialogServer{total: 250}
	list := allowlistOverServer(server, "1005", "1")

	for call := range 2 {
		dialogs, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
		if ids := dialogIDs(dialogs); err != nil || len(ids) != 1 || ids[0] != 1005 {
			t.Fatalf("call %d: dialogs = %v, err = %v; want 1005", call, ids, err)
		}
	}

	if len(server.requests) != 4 {
		t.Errorf("requests = %d, want the first walk's 3 and 1 from the second call", len(server.requests))
	}
}

// The memory lasts allowlistWalkMemory; after it the list is read in full.
func TestPeerAllowlist_DialogsForgetTheWalkAfterTheWindow(t *testing.T) {
	server := &dialogServer{total: 150}
	list := allowlistOverServer(server, "1")
	now := time.Now()
	list.now = func() time.Time { return now }

	_, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("first call: %v", err)
	}

	now = now.Add(allowlistWalkMemory)

	_, err = list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("second call: %v", err)
	}

	if len(server.requests) != 4 {
		t.Errorf("requests = %d, want two full walks of 2", len(server.requests))
	}
}

// Only a walk from the top of the list says where the allowed chats are; a
// page further down that reads to the end is not remembered.
func TestPeerAllowlist_DialogsDoNotRememberAWalkFromACursor(t *testing.T) {
	server := &dialogServer{total: 150}
	list := allowlistOverServer(server, "1")

	_, err := list.GetDialogs(context.Background(), DialogOpts{Limit: 100, OffsetDate: server.date(10)})
	if err != nil {
		t.Fatalf("paged call: %v", err)
	}

	_, err = list.GetDialogs(context.Background(), DialogOpts{Limit: 100})
	if err != nil {
		t.Fatalf("top call: %v", err)
	}

	if len(server.requests) != 4 {
		t.Errorf("requests = %d, want the paged walk's 2 and a full walk of 2", len(server.requests))
	}
}
