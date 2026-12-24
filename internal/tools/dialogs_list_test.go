package tools

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

func TestDialogsListTool_Definition(t *testing.T) {
	tool := DialogsListTool()
	if tool.Name == "" {
		t.Error("tool name must not be empty")
	}
}

func TestDialogsListHandler_Success(t *testing.T) {
	mock := &mockClient{
		dialogs: []telegram.Dialog{
			{Title: "Chat 1", IsGroup: true},
			{Title: "Chat 2", IsChannel: true},
		},
	}
	handler := NewDialogsListHandler(mock)

	_, structured, err := handler(context.Background(), nil, DialogsListParams{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if structured.Count != 2 {
		t.Errorf("Count = %d, want 2", structured.Count)
	}
}

func TestDialogsListHandler_Error(t *testing.T) {
	mock := &mockClient{err: errors.New("fail")}
	handler := NewDialogsListHandler(mock)

	result, _, err := handler(context.Background(), nil, DialogsListParams{})
	if err == nil {
		t.Fatal("expected error")
	}

	if result == nil || !result.IsError {
		t.Error("result.IsError should be true")
	}
}

// The wrapper pages past the server's 100, so the cap bounds the round-trips
// one call makes. Both tools that page dialogs apply it.
func TestDialogsListHandlers_RejectALimitAboveTheCap(t *testing.T) {
	limit := maxDialogsLimit + 1

	_, _, err := NewDialogsListHandler(&mockClient{})(context.Background(), nil, DialogsListParams{Limit: &limit})
	if !errors.Is(err, ErrLimitTooLarge) {
		t.Errorf("tg_dialogs_list: err = %v, want ErrLimitTooLarge", err)
	}

	_, _, err = NewGroupsListHandler(&mockClient{})(context.Background(), nil, GroupsListParams{Limit: &limit})
	if !errors.Is(err, ErrLimitTooLarge) {
		t.Errorf("tg_groups_list: err = %v, want ErrLimitTooLarge", err)
	}
}

func TestDialogsListHandler_AcceptsTheCap(t *testing.T) {
	limit := maxDialogsLimit

	_, _, err := NewDialogsListHandler(&mockClient{})(context.Background(), nil, DialogsListParams{Limit: &limit})
	if err != nil {
		t.Errorf("limit %d: unexpected error %v", limit, err)
	}
}

func TestDialogsListHandler_ReportsLastMessageDate(t *testing.T) {
	mock := &mockClient{dialogs: []telegram.Dialog{{Title: "Chat", LastMessageDate: 1700000000}}}

	_, structured, err := NewDialogsListHandler(mock)(context.Background(), nil, DialogsListParams{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got := structured.Dialogs[0].LastMessageDate; got != 1700000000 {
		t.Errorf("LastMessageDate = %d, want 1700000000", got)
	}
}

// The description is the caller's only account of the cursor.
func TestDialogsListTool_ExplainsTheCursor(t *testing.T) {
	for _, field := range []string{"nextOffsetDate/nextOffsetId/nextOffsetPeer", "offsetDate/offsetId/offsetPeer", "larger limit"} {
		if desc := DialogsListTool().Description; !strings.Contains(desc, field) {
			t.Errorf("description leaves out %q: %q", field, desc)
		}
	}
}

// numberedDialogs returns total user dialogs with IDs from 1000, all dated
// the same second, which only the full cursor can tell apart.
func numberedDialogs(total int) []telegram.Dialog {
	all := make([]telegram.Dialog, total)
	for idx := range all {
		all[idx] = telegram.Dialog{
			Peer:            telegram.InputPeer{Type: telegram.PeerUser, ID: int64(1000 + idx), AccessHash: 7},
			Title:           "chat",
			LastMessageDate: 100000,
			TopMessageID:    idx + 1,
		}
	}

	return all
}

// numericPeer resolves the bot-API style ID of a user, the only kind
// numberedDialogs has.
func numericPeer(ref string) (telegram.InputPeer, error) {
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil {
		return telegram.InputPeer{}, errors.Wrap(err, "parsing the peer")
	}

	return telegram.InputPeer{Type: telegram.PeerUser, ID: id, AccessHash: 7}, nil
}

func optional(value int) *int {
	if value == 0 {
		return nil
	}

	return &value
}

// The cursor a result carries, copied back verbatim, reaches the next page.
func TestDialogsListHandler_CursorRoundTrips(t *testing.T) {
	client := telegram.NewPeerAllowlist(
		&pagingDialogsClient{mockClient: &mockClient{resolvePeerFn: numericPeer}, all: numberedDialogs(250)},
		[]string{"1003", "1150", "1240"},
	)
	limit := 1
	params := DialogsListParams{Limit: &limit}

	for _, want := range []string{"1003", "1150", "1240"} {
		_, page, err := NewDialogsListHandler(client)(context.Background(), nil, params)
		if err != nil || page.Count != 1 || page.Dialogs[0].Peer != want || page.HasMore != (page.NextOffsetPeer != "") {
			t.Fatalf("page = %+v, err = %v; want %s and a cursor while hasMore", page, err, want)
		}

		params.OffsetDate, params.OffsetID = optional(page.NextOffsetDate), optional(page.NextOffsetID)
		params.OffsetPeer = page.NextOffsetPeer
	}
}

// The groups page by the dialog list, so a page without a single group still
// carries the cursor to the ones further down.
func TestGroupsListHandler_ReachesGroupsPastAPageWithoutAny(t *testing.T) {
	all := numberedDialogs(250)
	all[240].IsGroup = true

	client := telegram.NewPeerAllowlist(
		&pagingDialogsClient{mockClient: &mockClient{resolvePeerFn: numericPeer}, all: all},
		[]string{"1003", "1150", "1240"},
	)
	limit := 2
	params := GroupsListParams{Limit: &limit}

	_, first, err := NewGroupsListHandler(client)(context.Background(), nil, params)
	if err != nil || first.Count != 0 || !first.HasMore || first.NextOffsetPeer != "1150" {
		t.Fatalf("first page = %+v, err = %v; want no groups and the cursor of 1150", first, err)
	}

	params.OffsetDate, params.OffsetID = optional(first.NextOffsetDate), optional(first.NextOffsetID)
	params.OffsetPeer = first.NextOffsetPeer

	_, second, err := NewGroupsListHandler(client)(context.Background(), nil, params)
	if err != nil || second.Count != 1 || second.Groups[0].Peer != "1240" || second.HasMore {
		t.Errorf("second page = %+v, err = %v; want the group 1240 and the end", second, err)
	}
}

func TestGroupsListHandler_PassesArchivedAndChecksTheCursor(t *testing.T) {
	mock := &mockClient{}
	archived, msgID := true, 42

	_, _, err := NewGroupsListHandler(mock)(context.Background(), nil, GroupsListParams{Archived: &archived})
	if err != nil || !mock.lastDialogOpts.Archived {
		t.Errorf("opts = %+v, err = %v; want the archive", mock.lastDialogOpts, err)
	}

	_, _, err = NewGroupsListHandler(mock)(context.Background(), nil, GroupsListParams{OffsetID: &msgID})
	if !errors.Is(err, ErrPartialDialogCursor) {
		t.Errorf("err = %v, want ErrPartialDialogCursor", err)
	}
}

func TestDialogsListHandler_PassesTheCursor(t *testing.T) {
	mock := &mockClient{resolvePeerFn: numericPeer}
	date, msgID := 1700000000, 42

	_, _, err := NewDialogsListHandler(mock)(context.Background(), nil, DialogsListParams{
		OffsetDate: &date, OffsetID: &msgID, OffsetPeer: "1005",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := mock.lastDialogOpts
	if got.OffsetDate != date || got.OffsetID != msgID || got.OffsetPeer == nil || got.OffsetPeer.ID != 1005 {
		t.Errorf("opts = %+v, want the whole cursor", got)
	}
}

// Every shape of cursor a listing hands out must pass the tool's own check.
func TestDialogsListHandler_AcceptsEveryCursorItHandsOut(t *testing.T) {
	peer := &telegram.InputPeer{Type: telegram.PeerUser, ID: 1005, AccessHash: 7}

	for name, next := range map[string]telegram.DialogOpts{
		"an unpinned dialog": {OffsetDate: 9, OffsetID: 5, OffsetPeer: peer},
		"a pinned dialog":    {OffsetPeer: peer},
		"the scan cap":       {OffsetDate: 9},
	} {
		date, msgID, ref := nextDialogCursor(&next)

		_, _, err := NewDialogsListHandler(&mockClient{resolvePeerFn: numericPeer})(context.Background(), nil,
			DialogsListParams{OffsetDate: optional(date), OffsetID: optional(msgID), OffsetPeer: ref})
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDialogsListHandler_RejectsABadCursor(t *testing.T) {
	value, negative := 42, -1

	for name, tt := range map[string]struct {
		params DialogsListParams
		want   error
	}{
		"id without peer": {DialogsListParams{OffsetDate: &value, OffsetID: &value}, ErrPartialDialogCursor},
		"id without date": {DialogsListParams{OffsetID: &value, OffsetPeer: "1005"}, ErrPartialDialogCursor},
		"peer without id": {DialogsListParams{OffsetDate: &value, OffsetPeer: "1005"}, ErrPartialDialogCursor},
		"negative date":   {DialogsListParams{OffsetDate: &negative}, ErrNegativeDate},
		"negative id":     {DialogsListParams{OffsetID: &negative, OffsetPeer: "1005"}, ErrNegativeOffset},
		"no access hash":  {DialogsListParams{OffsetPeer: "1005"}, ErrOffsetPeerUnresolved},
	} {
		mock := &mockClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 1005}}

		result, _, err := NewDialogsListHandler(mock)(context.Background(), nil, tt.params)
		if !errors.Is(err, tt.want) || result == nil || !result.IsError {
			t.Errorf("%s: err = %v, want %v", name, err, tt.want)
		}
	}
}

func TestDialogsListHandler_PassesArchived(t *testing.T) {
	mock := &mockClient{}
	handler := NewDialogsListHandler(mock)
	archived := true

	_, _, err := handler(context.Background(), nil, DialogsListParams{Archived: &archived})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !mock.lastDialogOpts.Archived {
		t.Error("archived: true did not reach the client")
	}
}

// pagingDialogsClient serves a long dialog list a page at a time, after the
// cursor's dialog, with the cursor of the next page while one is left, the
// way the wrapper does.
type pagingDialogsClient struct {
	*mockClient

	all []telegram.Dialog
}

func (p *pagingDialogsClient) GetDialogsPage(_ context.Context, opts telegram.DialogOpts) (telegram.DialogPage, error) {
	start := 0

	if opts.OffsetPeer != nil {
		for idx, dialog := range p.all {
			if dialog.Peer.ID == opts.OffsetPeer.ID {
				start = idx + 1
			}
		}
	}

	end := min(start+min(opts.Limit, 100), len(p.all))
	page := telegram.DialogPage{Dialogs: p.all[start:end]}

	if end < len(p.all) {
		last := p.all[end-1]
		next := opts
		next.OffsetDate, next.OffsetID, next.OffsetPeer = last.LastMessageDate, last.TopMessageID, &last.Peer
		page.Next = &next
	}

	return page, nil
}

// With TELEGRAM_ALLOWED_PEERS set, an allowed chat beyond the first source
// page is listed, and hasMore does not claim the list ended before it.
func TestDialogListingHandlers_AllowlistCapKeepsHasMore(t *testing.T) {
	all := make([]telegram.Dialog, 5001)
	for idx := range all {
		all[idx] = telegram.Dialog{
			Peer:            telegram.InputPeer{Type: telegram.PeerUser, ID: int64(1000 + idx)},
			Title:           "chat",
			LastMessageDate: 100000 - idx,
			TopMessageID:    idx + 1,
		}
	}

	client := telegram.NewPeerAllowlist(&pagingDialogsClient{mockClient: &mockClient{}, all: all}, []string{"1"})

	_, structured, err := NewDialogsListHandler(client)(context.Background(), nil, DialogsListParams{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if structured.Count != 0 || !structured.HasMore {
		t.Errorf("count = %d, hasMore = %v; want 0, true at the scan cap", structured.Count, structured.HasMore)
	}

	_, groups, err := NewGroupsListHandler(client)(context.Background(), nil, GroupsListParams{})
	if err != nil {
		t.Fatalf("groups list: %v", err)
	}
	if groups.Count != 0 || !groups.HasMore {
		t.Errorf("groups count = %d, hasMore = %v; want 0, true at the scan cap", groups.Count, groups.HasMore)
	}
}

func TestDialogsListHandler_AllowlistReachesPastTheFirstPage(t *testing.T) {
	all := make([]telegram.Dialog, 150)
	for idx := range all {
		all[idx] = telegram.Dialog{
			Peer:            telegram.InputPeer{Type: telegram.PeerUser, ID: int64(1000 + idx)},
			Title:           "chat",
			LastMessageDate: 100000 - idx,
			TopMessageID:    idx + 1,
		}
	}

	client := telegram.NewPeerAllowlist(&pagingDialogsClient{mockClient: &mockClient{}, all: all}, []string{"1149"})

	_, structured, err := NewDialogsListHandler(client)(context.Background(), nil, DialogsListParams{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if structured.Count != 1 || structured.Dialogs[0].Peer != "1149" || structured.HasMore {
		t.Errorf("count = %d, hasMore = %v, dialogs = %+v; want the one allowed chat and no more",
			structured.Count, structured.HasMore, structured.Dialogs)
	}
}

// The bracket label must carry the number a peer argument takes: a bare
// positive group or channel ID passed back as a peer names a user.
func TestDialogsListHandler_LabelsCarryThePeerArgument(t *testing.T) {
	mock := &mockClient{
		dialogs: []telegram.Dialog{
			{Title: "Alice", Peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 7}},
			{Title: "Devs", Peer: telegram.InputPeer{Type: telegram.PeerChat, ID: 42}, IsGroup: true},
			{Title: "News", Peer: telegram.InputPeer{Type: telegram.PeerChannel, ID: 1234567890}, IsChannel: true},
		},
	}

	_, result, err := NewDialogsListHandler(mock)(context.Background(), nil, DialogsListParams{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for idx, want := range []string{"Alice [user:7]", "Devs [group:-42]", "News [channel:-1001234567890]"} {
		if !strings.Contains(result.Output, want+"\n") {
			t.Errorf("output lacks %q:\n%s", want, result.Output)
		}

		if !strings.HasSuffix(want, ":"+result.Dialogs[idx].Peer+"]") {
			t.Errorf("label %q does not carry the dialog's peer %q", want, result.Dialogs[idx].Peer)
		}
	}
}
