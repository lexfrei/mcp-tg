package telegram

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// chatlistInvoker answers the chatlists requests with scripted replies and
// records every request it got.
type chatlistInvoker struct {
	requests []bin.Encoder
	filters  []tg.DialogFilterClass
	exported *tg.ChatlistsExportedInvites
	check    tg.ChatlistsChatlistInviteClass
	join     tg.UpdatesClass
	edited   *tg.ExportedChatlistInvite
	refused  bool
	err      error
	// stall makes export and join wait for their context.
	stall bool
	// listErr refuses the listing of a folder's links.
	listErr error
	// onRequest, when set, runs before each request is answered.
	onRequest func()
}

func (c *chatlistInvoker) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	c.requests = append(c.requests, input)

	if c.onRequest != nil {
		c.onRequest()
	}

	switch input.(type) {
	case *tg.MessagesGetDialogFiltersRequest:
		return encodeAndDecode(&tg.MessagesDialogFilters{Filters: c.filters}, output)
	case *tg.ChatlistsGetExportedInvitesRequest:
		if c.listErr != nil {
			return c.listErr
		}

		return encodeAndDecode(c.exported, output)
	case *tg.ChatlistsCheckChatlistInviteRequest:
		return encodeAndDecode(c.check, output)
	}

	if c.err != nil {
		return c.err
	}

	if c.stall {
		<-ctx.Done()

		return errors.Wrap(ctx.Err(), "stalled")
	}

	return c.write(input, output)
}

func (c *chatlistInvoker) write(input bin.Encoder, output bin.Decoder) error {
	switch input.(type) {
	case *tg.ChatlistsExportChatlistInviteRequest:
		return encodeAndDecode(&tg.ChatlistsExportedChatlistInvite{
			Filter: &tg.DialogFilterChatlist{ID: 5}, Invite: *c.edited,
		}, output)
	case *tg.ChatlistsEditExportedInviteRequest:
		return encodeAndDecode(c.edited, output)
	case *tg.ChatlistsDeleteExportedInviteRequest:
		if c.refused {
			return encodeAndDecode(&tg.BoolFalse{}, output)
		}

		return encodeAndDecode(&tg.BoolTrue{}, output)
	case *tg.ChatlistsJoinChatlistInviteRequest, *tg.ChatlistsLeaveChatlistRequest:
		return encodeAndDecode(c.join, output)
	default:
		return errors.Wrapf(errUnexpectedRequest, "%T", input)
	}
}

// lastRequest returns the last recorded request, which must be a T.
func lastRequest[T bin.Encoder](t *testing.T, invoker *chatlistInvoker) T {
	t.Helper()

	if len(invoker.requests) == 0 {
		t.Fatal("no request was sent")
	}

	req, ok := invoker.requests[len(invoker.requests)-1].(T)
	if !ok {
		t.Fatalf("last request = %T, want %T", invoker.requests[len(invoker.requests)-1], req)
	}

	return req
}

var (
	linkChannel = InputPeer{Type: PeerChannel, ID: 10, AccessHash: 100}
	linkInvite  = tg.ExportedChatlistInvite{
		Title: "Work", URL: "https://t.me/addlist/abc_-1", Peers: []tg.PeerClass{&tg.PeerChannel{ChannelID: 10}},
	}
)

func TestFolderLinkSlug(t *testing.T) {
	for link, want := range map[string]string{
		"https://t.me/addlist/abc_-1":      "abc_-1",
		"http://t.me/addlist/abc_-1/":      "abc_-1",
		"t.me/addlist/abc_-1?x=1":          "abc_-1",
		" https://T.me/addlist/abc_-1 ":    "abc_-1",
		"https://telegram.me/addlist/abc":  "abc",
		"tg://addlist?slug=abc_-1":         "abc_-1",
		"tg:addlist?slug=abc_-1":           "abc_-1",
		"abc_-1":                           "abc_-1",
		"":                                 "",
		"https://t.me/+abc":                "",
		"+abc":                             "",
		"https://t.me/joinchat/abc":        "",
		"https://t.me/somechannel":         "",
		"https://t.me/addlist/":            "",
		"https://t.me/addlist/a/b":         "",
		"https://example.com/addlist/abc":  "",
		"tg://join?invite=abc":             "",
		"https://t.me/addlist/a%20b":       "",
		"https://t.me/%zz":                 "",
		"https://t.me.example/addlist/abc": "",
	} {
		got, err := folderLinkSlug(link)
		if got != want {
			t.Errorf("folderLinkSlug(%q) = %q, want %q", link, got, want)
		}

		if (want == "") != errors.Is(err, ErrFolderLinkInvalid) {
			t.Errorf("folderLinkSlug(%q) error = %v", link, err)
		}
	}
}

func TestCreateFolderLink_SendsTheChatsAndReturnsTheLink(t *testing.T) {
	invoker := &chatlistInvoker{edited: &linkInvite}

	link, err := newWrapperWithInvoker(invoker).CreateFolderLink(t.Context(), 5, "Work", []InputPeer{linkChannel})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	req := lastRequest[*tg.ChatlistsExportChatlistInviteRequest](t, invoker)
	if req.Chatlist.FilterID != 5 || req.Title != "Work" || len(req.Peers) != 1 {
		t.Errorf("request = %+v, want folder 5, the title and one chat", req)
	}

	if link.Link != linkInvite.URL || link.Title != "Work" || len(link.Peers) != 1 || link.Peers[0].ID != 10 {
		t.Errorf("link = %+v, want the exported one", link)
	}
}

// Telegram upgrades a basic group it is asked to share, for good, and shares
// no private chat at all.
func TestFolderLink_RefusesChatsALinkCannotHold(t *testing.T) {
	for want, peer := range map[error]InputPeer{
		ErrFolderLinkBasicGroup: {Type: PeerChat, ID: 7},
		ErrFolderLinkUser:       {Type: PeerUser, ID: 8, AccessHash: 1},
	} {
		invoker := &chatlistInvoker{edited: &linkInvite}
		wrap := newWrapperWithInvoker(invoker)

		_, createErr := wrap.CreateFolderLink(t.Context(), 5, "", []InputPeer{linkChannel, peer})
		_, editErr := wrap.EditFolderLink(t.Context(), 5, "abc", nil, []InputPeer{linkChannel, peer})

		if !errors.Is(createErr, want) || !errors.Is(editErr, want) {
			t.Errorf("create = %v, edit = %v; want %v", createErr, editErr, want)
		}

		if len(invoker.requests) != 0 {
			t.Errorf("%v: %d request(s) were sent, want none", want, len(invoker.requests))
		}
	}
}

func TestEditFolderLink_SendsOnlyWhatWasGiven(t *testing.T) {
	invoker := &chatlistInvoker{edited: &linkInvite}
	wrap := newWrapperWithInvoker(invoker)
	title := ""

	_, err := wrap.EditFolderLink(t.Context(), 5, linkInvite.URL, &title, nil)
	if err != nil {
		t.Fatalf("title edit: %v", err)
	}

	req := lastRequest[*tg.ChatlistsEditExportedInviteRequest](t, invoker)

	_, hasTitle := req.GetTitle()
	_, hasPeers := req.GetPeers()

	if req.Slug != "abc_-1" || !hasTitle || hasPeers {
		t.Errorf("title edit = %+v, want the slug and the title alone", req)
	}

	_, err = wrap.EditFolderLink(t.Context(), 5, linkInvite.URL, nil, []InputPeer{linkChannel})
	if err != nil {
		t.Fatalf("chat edit: %v", err)
	}

	req = lastRequest[*tg.ChatlistsEditExportedInviteRequest](t, invoker)

	_, hasTitle = req.GetTitle()
	peers, hasPeers := req.GetPeers()

	if hasTitle || !hasPeers || len(peers) != 1 {
		t.Errorf("chat edit = %+v, want the chats alone", req)
	}
}

func TestListFolderLinks_CachesTheChatsItNames(t *testing.T) {
	invoker := &chatlistInvoker{exported: &tg.ChatlistsExportedInvites{
		Invites: []tg.ExportedChatlistInvite{linkInvite},
		Chats:   []tg.ChatClass{exampleChannel(10, 100)},
	}}
	wrap := newWrapperWithInvoker(invoker)

	links, err := wrap.ListFolderLinks(t.Context(), 5)
	if err != nil || len(links) != 1 || links[0].Link != linkInvite.URL {
		t.Fatalf("links = %+v, err = %v; want the one link", links, err)
	}

	if peer, ok := wrap.cache.Lookup(PeerChannel, 10); !ok || peer.AccessHash != 100 {
		t.Errorf("cached peer = %+v, %v; want the channel with its hash", peer, ok)
	}
}

// Telegram answers FILTER_ID_INVALID for a folder that is not shared, so the
// folder itself has to tell that from an ID the account has no folder for.
func TestListFolderLinks_RefusedIDIsJudgedByTheFolder(t *testing.T) {
	invoker := &chatlistInvoker{
		filters: []tg.DialogFilterClass{&tg.DialogFilter{ID: 4}, &tg.DialogFilterChatlist{ID: 5}},
		listErr: tgerr.New(400, "FILTER_ID_INVALID"),
	}
	wrap := newWrapperWithInvoker(invoker)

	links, err := wrap.ListFolderLinks(t.Context(), 4)
	if err != nil || len(links) != 0 {
		t.Errorf("not shared: links = %+v, err = %v; want none", links, err)
	}

	err = wrap.RevokeFolderLink(t.Context(), 4, linkInvite.URL)
	if !errors.Is(err, ErrFolderLinkNotFound) {
		t.Errorf("revoke in a folder that is not shared: %v, want ErrFolderLinkNotFound", err)
	}

	_, err = wrap.ListFolderLinks(t.Context(), 3)
	if !errors.Is(err, ErrFolderNotFound) {
		t.Errorf("no such folder: %v, want ErrFolderNotFound", err)
	}

	_, err = wrap.ListFolderLinks(t.Context(), 5)
	if !tgerr.Is(err, "FILTER_ID_INVALID") {
		t.Errorf("shared folder: %v, want Telegram's refusal", err)
	}
}

func exampleChannel(id, hash int64) *tg.Channel {
	channel := &tg.Channel{ID: id, Title: "News", Username: "news", Photo: &tg.ChatPhotoEmpty{}}
	channel.SetAccessHash(hash)

	return channel
}

// A mistyped link must not read as revoked while the real one keeps working.
func TestRevokeFolderLink_ReadsTheFoldersLinksFirst(t *testing.T) {
	invoker := &chatlistInvoker{exported: &tg.ChatlistsExportedInvites{Invites: []tg.ExportedChatlistInvite{linkInvite}}}
	wrap := newWrapperWithInvoker(invoker)

	err := wrap.RevokeFolderLink(t.Context(), 5, "https://t.me/addlist/other")
	if !errors.Is(err, ErrFolderLinkNotFound) {
		t.Errorf("unknown link: %v, want ErrFolderLinkNotFound", err)
	}

	lastRequest[*tg.ChatlistsGetExportedInvitesRequest](t, invoker)

	err = wrap.RevokeFolderLink(t.Context(), 5, "tg://addlist?slug=abc_-1")
	if err != nil {
		t.Fatalf("revoke: %v", err)
	}

	req := lastRequest[*tg.ChatlistsDeleteExportedInviteRequest](t, invoker)
	if req.Slug != "abc_-1" || req.Chatlist.FilterID != 5 {
		t.Errorf("request = %+v, want the slug and folder 5", req)
	}

	invoker.refused = true

	err = wrap.RevokeFolderLink(t.Context(), 5, linkInvite.URL)
	if !errors.Is(err, ErrFolderLinkNotRevoked) {
		t.Errorf("a false reply = %v, want ErrFolderLinkNotRevoked", err)
	}
}

func TestCheckFolderLink_SplitsTheChats(t *testing.T) {
	chats := []tg.ChatClass{
		exampleChannel(10, 100),
		&tg.ChannelForbidden{ID: 11, AccessHash: 110, Title: "Closed"},
		&tg.Chat{ID: 10, Title: "Same number", Photo: &tg.ChatPhotoEmpty{}},
	}
	invoker := &chatlistInvoker{
		check: &tg.ChatlistsChatlistInvite{
			Title: tg.TextWithEntities{Text: "Work"},
			Peers: []tg.PeerClass{&tg.PeerChannel{ChannelID: 10}, &tg.PeerChannel{ChannelID: 11}, &tg.PeerChannel{ChannelID: 12}},
			Chats: chats,
		},
	}
	wrap := newWrapperWithInvoker(invoker)

	invite, err := wrap.CheckFolderLink(t.Context(), linkInvite.URL)
	if err != nil {
		t.Fatalf("check: %v", err)
	}

	want := []FolderLinkChat{
		{Peer: linkChannel, Title: "News", Username: "news", Accessible: true},
		{Peer: InputPeer{Type: PeerChannel, ID: 11}, Title: "Closed"},
		{Peer: InputPeer{Type: PeerChannel, ID: 12}},
	}
	if invite.Title != "Work" || invite.FolderID != 0 || !slices.Equal(invite.Missing, want) || invite.Already != nil {
		t.Errorf("invite = %+v, want %+v missing in no folder", invite, want)
	}

	if _, ok := wrap.cache.Lookup(PeerChannel, 10); !ok {
		t.Error("the channel was not cached, so its numeric ID cannot be joined")
	}

	invoker.check = &tg.ChatlistsChatlistInviteAlready{
		FilterID: 5, MissingPeers: []tg.PeerClass{&tg.PeerChannel{ChannelID: 11}},
		AlreadyPeers: []tg.PeerClass{&tg.PeerChannel{ChannelID: 10}}, Chats: chats,
	}

	invite, err = wrap.CheckFolderLink(t.Context(), linkInvite.URL)
	if err != nil {
		t.Fatalf("check of a joined folder: %v", err)
	}

	if invite.FolderID != 5 || !slices.Equal(invite.Missing, want[1:2]) || !slices.Equal(invite.Already, want[:1]) {
		t.Errorf("joined invite = %+v, want folder 5 with one chat on each side", invite)
	}
}

func TestJoinFolderLink_ReadsTheFolderFromTheReply(t *testing.T) {
	update := &tg.UpdateDialogFilter{ID: 6}
	update.SetFilter(&tg.DialogFilterChatlist{ID: 6})

	for name, tc := range map[string]struct {
		reply tg.UpdatesClass
		want  int
	}{
		"named":     {&tg.Updates{Updates: []tg.UpdateClass{&tg.UpdateDialogFilter{ID: 3}, update}}, 6},
		"not named": {&tg.Updates{}, 0},
	} {
		invoker := &chatlistInvoker{join: tc.reply}

		got, err := newWrapperWithInvoker(invoker).JoinFolderLink(t.Context(), linkInvite.URL, []InputPeer{linkChannel})
		if err != nil || got != tc.want {
			t.Errorf("%s: folder = %d, err = %v; want %d", name, got, err, tc.want)
		}

		req := lastRequest[*tg.ChatlistsJoinChatlistInviteRequest](t, invoker)
		if req.Slug != "abc_-1" || len(req.Peers) != 1 {
			t.Errorf("%s: request = %+v, want the slug and one chat", name, req)
		}
	}
}

func TestLeaveFolder_LeavesOnlyChatsOfASharedFolder(t *testing.T) {
	invoker := &chatlistInvoker{
		filters: []tg.DialogFilterClass{
			&tg.DialogFilter{ID: 4},
			&tg.DialogFilterChatlist{
				ID:           5,
				PinnedPeers:  []tg.InputPeerClass{&tg.InputPeerChannel{ChannelID: 9, AccessHash: 90}},
				IncludePeers: []tg.InputPeerClass{&tg.InputPeerChannel{ChannelID: 10, AccessHash: 100}},
			},
		},
		join: &tg.Updates{},
	}
	wrap := newWrapperWithInvoker(invoker)

	for want, call := range map[error]func() error{
		ErrFolderNotFound:  func() error { return wrap.LeaveFolder(t.Context(), 3, nil) },
		ErrFolderNotShared: func() error { return wrap.LeaveFolder(t.Context(), 4, nil) },
		ErrChatNotInFolder: func() error {
			return wrap.LeaveFolder(t.Context(), 5, []InputPeer{{Type: PeerChannel, ID: 99}})
		},
	} {
		err := call()
		if !errors.Is(err, want) {
			t.Errorf("err = %v, want %v", err, want)
		}

		lastRequest[*tg.MessagesGetDialogFiltersRequest](t, invoker)
	}

	err := wrap.LeaveFolder(t.Context(), 5, []InputPeer{{Type: PeerChannel, ID: 99}})
	if err == nil || !strings.Contains(err.Error(), "-1000000000099") {
		t.Errorf("err = %v, want it to name the chat by its bot-API ID", err)
	}

	// A hash the caller's peer lacks comes from the folder itself.
	err = wrap.LeaveFolder(t.Context(), 5, []InputPeer{{Type: PeerChannel, ID: 9}})
	if err != nil {
		t.Fatalf("leave: %v", err)
	}

	req := lastRequest[*tg.ChatlistsLeaveChatlistRequest](t, invoker)

	left, ok := req.Peers[0].(*tg.InputPeerChannel)
	if req.Chatlist.FilterID != 5 || len(req.Peers) != 1 || !ok || left.AccessHash != 90 {
		t.Errorf("request = %+v, want folder 5 and the pinned chat with its hash", req)
	}

	err = wrap.LeaveFolder(t.Context(), 5, nil)
	if err != nil {
		t.Fatalf("leave keeping the chats: %v", err)
	}

	if req := lastRequest[*tg.ChatlistsLeaveChatlistRequest](t, invoker); len(req.Peers) != 0 {
		t.Errorf("leave without chats named %d of them", len(req.Peers))
	}
}

// Export and join get no request deadline, and they hold the folder lock: a
// connection that never answers must not keep that lock forever.
func TestFolderLink_AnUnansweredWriteReleasesTheFolderLock(t *testing.T) {
	for name, call := range map[string]func(*Wrapper) error{
		"create": func(w *Wrapper) error {
			_, err := w.CreateFolderLink(context.Background(), 5, "", []InputPeer{linkChannel})

			return err
		},
		"join": func(w *Wrapper) error {
			_, err := w.JoinFolderLink(context.Background(), linkInvite.URL, []InputPeer{linkChannel})

			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				wrap := newWrapperWithInvoker(&chatlistInvoker{stall: true})
				start := time.Now()

				err := call(wrap)
				if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != folderLinkTimeout {
					t.Errorf("err = %v after %s, want the deadline after %s", err, time.Since(start), folderLinkTimeout)
				}

				if !wrap.folderMu.TryLock() {
					t.Error("the folder lock is still held")
				}
			})
		})
	}
}

// An edit writes back the filter it read. A create that turns the folder into
// a shared one in between would be undone by it, and a join or a leave moves
// the IDs a create picks from.
func TestFolderLink_WritesHoldTheFolderLock(t *testing.T) {
	invoker := &chatlistInvoker{
		edited: &linkInvite, join: &tg.Updates{}, filters: []tg.DialogFilterClass{&tg.DialogFilterChatlist{ID: 5}},
	}
	wrap := newWrapperWithInvoker(invoker)
	unlocked := 0

	invoker.onRequest = func() {
		if wrap.folderMu.TryLock() {
			unlocked++

			wrap.folderMu.Unlock()
		}
	}

	_, createErr := wrap.CreateFolderLink(t.Context(), 5, "", []InputPeer{linkChannel})
	_, joinErr := wrap.JoinFolderLink(t.Context(), linkInvite.URL, []InputPeer{linkChannel})

	leaveErr := wrap.LeaveFolder(t.Context(), 5, nil)
	if createErr != nil || joinErr != nil || leaveErr != nil {
		t.Fatalf("create = %v, join = %v, leave = %v", createErr, joinErr, leaveErr)
	}

	if len(invoker.requests) != 4 || unlocked != 0 {
		t.Errorf("%d of %d request(s) went out without the folder lock, want 0 of 4", unlocked, len(invoker.requests))
	}
}

func TestFolderLink_PassesTelegramsRefusalThrough(t *testing.T) {
	invoker := &chatlistInvoker{
		err:      tgerr.New(400, "CHATLISTS_TOO_MUCH"),
		exported: &tg.ChatlistsExportedInvites{Invites: []tg.ExportedChatlistInvite{linkInvite}},
		filters:  []tg.DialogFilterClass{&tg.DialogFilterChatlist{ID: 5}},
	}
	wrap := newWrapperWithInvoker(invoker)

	_, createErr := wrap.CreateFolderLink(t.Context(), 5, "", []InputPeer{linkChannel})
	_, editErr := wrap.EditFolderLink(t.Context(), 5, "abc", nil, []InputPeer{linkChannel})
	_, joinErr := wrap.JoinFolderLink(t.Context(), "abc", []InputPeer{linkChannel})

	for name, err := range map[string]error{
		"create": createErr, "edit": editErr, "join": joinErr,
		"revoke": wrap.RevokeFolderLink(t.Context(), 5, linkInvite.URL), "leave": wrap.LeaveFolder(t.Context(), 5, nil),
	} {
		if !tgerr.Is(err, "CHATLISTS_TOO_MUCH") {
			t.Errorf("%s = %v, want Telegram's code kept", name, err)
		}
	}
}
