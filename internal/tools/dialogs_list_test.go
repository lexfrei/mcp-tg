package tools

import (
	"context"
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

// lastMessageDate is the cursor a caller pages with, so it must reach the item.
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

// A page that ends on a pinned chat yields an old cursor, so the description
// warns about it next to the paging instructions.
func TestDialogsListTool_WarnsAboutPinnedCursor(t *testing.T) {
	if desc := DialogsListTool().Description; !strings.Contains(desc, "Pinned dialogs come first") {
		t.Errorf("description does not warn about paging from a pinned dialog: %q", desc)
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
			if dialog.Peer == *opts.OffsetPeer {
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
