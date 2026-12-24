package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
)

// groupInvoker records the group-admin requests and answers each with a
// scripted reply.
type groupInvoker struct {
	banned      []*tg.ChannelsEditBannedRequest
	editPhoto   []*tg.ChannelsEditPhotoRequest
	chatPhoto   []*tg.MessagesEditChatPhotoRequest
	topicDelete int
	offsets     []int
	adminLog    *tg.ChannelsAdminLogResults
	migrate     tg.UpdatesClass
	join        tg.MessagesChatInviteJoinResultClass
	usernames   []*tg.ChannelsUpdateUsernameRequest
	joins       []*tg.ChannelsJoinChannelRequest
}

func (g *groupInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	switch req := input.(type) {
	case *tg.ChannelsEditBannedRequest:
		g.banned = append(g.banned, req)

		return encodeAndDecode(&tg.Updates{}, output)
	case *tg.ChannelsEditPhotoRequest:
		g.editPhoto = append(g.editPhoto, req)

		return encodeAndDecode(&tg.Updates{}, output)
	case *tg.MessagesEditChatPhotoRequest:
		g.chatPhoto = append(g.chatPhoto, req)

		return encodeAndDecode(&tg.Updates{}, output)
	case *tg.MessagesDeleteTopicHistoryRequest:
		g.topicDelete++
		offset := g.offsets[min(g.topicDelete, len(g.offsets))-1]

		return encodeAndDecode(&tg.MessagesAffectedHistory{Offset: offset}, output)
	case *tg.ChannelsGetAdminLogRequest:
		return encodeAndDecode(g.adminLog, output)
	case *tg.MessagesMigrateChatRequest:
		return encodeAndDecode(g.migrate, output)
	case *tg.MessagesImportChatInviteRequest:
		return encodeAndDecode(g.join, output)
	case *tg.ChannelsUpdateUsernameRequest:
		g.usernames = append(g.usernames, req)

		return encodeAndDecode(&tg.BoolTrue{}, output)
	case *tg.ChannelsJoinChannelRequest:
		g.joins = append(g.joins, req)

		return encodeAndDecode(&tg.MessagesChatInviteJoinResultOk{Updates: &tg.Updates{}}, output)
	default:
		return errors.Wrapf(errUnexpectedRequest, "%T", input)
	}
}

var (
	adminGroup  = InputPeer{Type: PeerChannel, ID: 10, AccessHash: 100}
	adminMember = InputPeer{Type: PeerUser, ID: 20, AccessHash: 200}
)

func TestBanMember_SendsTheRightsForBanAndUnban(t *testing.T) {
	invoker := &groupInvoker{}
	wrap := newWrapperWithInvoker(invoker)

	err := wrap.BanMember(t.Context(), adminGroup, adminMember, 1800000000, false)
	if err != nil {
		t.Fatalf("ban: %v", err)
	}

	err = wrap.BanMember(t.Context(), adminGroup, adminMember, 0, true)
	if err != nil {
		t.Fatalf("unban: %v", err)
	}

	ban, unban := invoker.banned[0].BannedRights, invoker.banned[1].BannedRights
	if !ban.ViewMessages || ban.UntilDate != 1800000000 {
		t.Errorf("ban rights = %+v, want view_messages until 1800000000", ban)
	}

	if unban.ViewMessages || unban.UntilDate != 0 {
		t.Errorf("unban rights = %+v, want no restriction", unban)
	}
}

func TestDeleteChatPhoto_PicksTheRequestByPeerKind(t *testing.T) {
	invoker := &groupInvoker{}
	wrap := newWrapperWithInvoker(invoker)

	err := wrap.DeleteChatPhoto(t.Context(), adminGroup)
	if err != nil {
		t.Fatalf("channel: %v", err)
	}

	err = wrap.DeleteChatPhoto(t.Context(), InputPeer{Type: PeerChat, ID: 7})
	if err != nil {
		t.Fatalf("basic group: %v", err)
	}

	if len(invoker.editPhoto) != 1 || len(invoker.chatPhoto) != 1 || invoker.chatPhoto[0].ChatID != 7 {
		t.Errorf("channel requests = %d, chat requests = %+v; want one of each, the chat one for 7",
			len(invoker.editPhoto), invoker.chatPhoto)
	}
}

// chatOpsInvoker records the type of every request, uploads included. The
// group requests get an empty reply of the shape they expect; every other
// request gets Updates, which a method expecting another reply fails to decode
// after the request was sent.
type chatOpsInvoker struct {
	sent []string
}

func (c *chatOpsInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	c.sent = append(c.sent, fmt.Sprintf("%T", input))

	switch input.(type) {
	case *tg.UploadSaveFilePartRequest:
		return encodeAndDecode(&tg.BoolTrue{}, output)
	case *tg.ChannelsInviteToChannelRequest, *tg.MessagesAddChatUserRequest:
		return encodeAndDecode(&tg.MessagesInvitedUsers{Updates: &tg.Updates{}}, output)
	default:
		return encodeAndDecode(&tg.Updates{}, output)
	}
}

// groupOps calls each wrapper method guarded by requireGroup, with
// adminMember as the member where one is needed.
func groupOps(t *testing.T) map[string]func(*Wrapper, InputPeer) error {
	t.Helper()

	photo := writeTempFile(t, "photo.jpg", 16)

	return map[string]func(*Wrapper, InputPeer) error{
		"LeaveGroup":        func(w *Wrapper, p InputPeer) error { return w.LeaveGroup(t.Context(), p) },
		"RenameGroup":       func(w *Wrapper, p InputPeer) error { return w.RenameGroup(t.Context(), p, "New title") },
		"AddGroupMember":    func(w *Wrapper, p InputPeer) error { return w.AddGroupMember(t.Context(), p, adminMember) },
		"RemoveGroupMember": func(w *Wrapper, p InputPeer) error { return w.RemoveGroupMember(t.Context(), p, adminMember) },
		"SetChatPhoto":      func(w *Wrapper, p InputPeer) error { return w.SetChatPhoto(t.Context(), p, photo) },
		"DeleteChatPhoto":   func(w *Wrapper, p InputPeer) error { return w.DeleteChatPhoto(t.Context(), p) },
	}
}

func newChatOpsWrapper(invoker *chatOpsInvoker) *Wrapper {
	api := tg.NewClient(invoker)

	return &Wrapper{api: api, up: uploader.NewUploader(api), cache: NewPeerCache()}
}

// The basic-group requests take a bare chat ID, so a user's ID would name
// whichever basic group shares it. SetChatPhoto must not upload first either.
func TestGroupOps_RefuseAUserBeforeAnyRequest(t *testing.T) {
	for name, op := range groupOps(t) {
		invoker := &chatOpsInvoker{}

		err := op(newChatOpsWrapper(invoker), adminMember)
		if !errors.Is(err, ErrNotAGroup) || len(invoker.sent) != 0 {
			t.Errorf("%s: err = %v, sent %v; want ErrNotAGroup and no request", name, err, invoker.sent)
		}
	}
}

func TestGroupOps_PickTheRequestByPeerKind(t *testing.T) {
	want := map[string][2]string{
		"LeaveGroup":        {"*tg.MessagesDeleteChatUserRequest", "*tg.ChannelsLeaveChannelRequest"},
		"RenameGroup":       {"*tg.MessagesEditChatTitleRequest", "*tg.ChannelsEditTitleRequest"},
		"AddGroupMember":    {"*tg.MessagesAddChatUserRequest", "*tg.ChannelsInviteToChannelRequest"},
		"RemoveGroupMember": {"*tg.MessagesDeleteChatUserRequest", "*tg.ChannelsEditBannedRequest"},
		"SetChatPhoto":      {"*tg.MessagesEditChatPhotoRequest", "*tg.ChannelsEditPhotoRequest"},
		"DeleteChatPhoto":   {"*tg.MessagesEditChatPhotoRequest", "*tg.ChannelsEditPhotoRequest"},
	}

	for name, op := range groupOps(t) {
		for i, peer := range []InputPeer{{Type: PeerChat, ID: 7}, adminGroup} {
			invoker := &chatOpsInvoker{}

			err := op(newChatOpsWrapper(invoker), peer)
			if err != nil || len(invoker.sent) == 0 || invoker.sent[len(invoker.sent)-1] != want[name][i] {
				t.Errorf("%s on %v: err = %v, sent %v; want %s", name, peer.Type, err, invoker.sent, want[name][i])
			}
		}
	}
}

// An empty username goes out as is: that is how Telegram removes one.
func TestSetChatUsername_SendsTheChannelAndTheUsername(t *testing.T) {
	invoker := &groupInvoker{}
	wrap := newWrapperWithInvoker(invoker)

	for _, username := range []string{"newname", ""} {
		err := wrap.SetChatUsername(t.Context(), adminGroup, username)
		if err != nil {
			t.Fatalf("SetChatUsername(%q): %v", username, err)
		}
	}

	if len(invoker.usernames) != 2 {
		t.Fatalf("requests = %d, want 2", len(invoker.usernames))
	}

	for i, want := range []string{"newname", ""} {
		req := invoker.usernames[i]

		channel, ok := req.Channel.(*tg.InputChannel)
		if !ok || channel.ChannelID != adminGroup.ID || channel.AccessHash != adminGroup.AccessHash || req.Username != want {
			t.Errorf("request %d = %+v, want channel %d with username %q", i, req, adminGroup.ID, want)
		}
	}
}

func TestDeleteForumTopic_RepeatsUntilDoneAndStopsAtTheBound(t *testing.T) {
	invoker := &groupInvoker{offsets: []int{4, 2, 0}}

	err := newWrapperWithInvoker(invoker).DeleteForumTopic(t.Context(), adminGroup, 5)
	if err != nil {
		t.Fatalf("DeleteForumTopic: %v", err)
	}

	if invoker.topicDelete != 3 {
		t.Errorf("requests = %d, want 3", invoker.topicDelete)
	}

	endless := &groupInvoker{offsets: []int{1}}

	err = newWrapperWithInvoker(endless).DeleteForumTopic(t.Context(), adminGroup, 5)
	if !errors.Is(err, ErrTopicDeleteIncomplete) || endless.topicDelete != maxTopicDeleteRounds {
		t.Errorf("err = %v after %d requests, want ErrTopicDeleteIncomplete after %d",
			err, endless.topicDelete, maxTopicDeleteRounds)
	}
}

func TestGetAdminLog_MapsTheEvents(t *testing.T) {
	invoker := &groupInvoker{adminLog: &tg.ChannelsAdminLogResults{Events: []tg.ChannelAdminLogEvent{{
		ID: 9007199254740993, Date: 1700000000, UserID: 20,
		Action: &tg.ChannelAdminLogEventActionChangeTitle{PrevValue: "A", NewValue: "B"},
	}}}}

	events, err := newWrapperWithInvoker(invoker).GetAdminLog(t.Context(), adminGroup, AdminLogOpts{Limit: 10})
	if err != nil {
		t.Fatalf("GetAdminLog: %v", err)
	}

	want := AdminLogEvent{ID: "9007199254740993", Date: 1700000000, UserID: 20, Action: "change_title", Detail: "A → B"}
	if len(events) != 1 || events[0] != want {
		t.Errorf("events = %+v, want %+v", events, want)
	}
}

func migratedEnvelope(combined bool, withMigratedTo bool) tg.UpdatesClass {
	old := &tg.Chat{ID: 7, Title: "Old", Photo: &tg.ChatPhotoEmpty{}}
	if withMigratedTo {
		old.SetMigratedTo(&tg.InputChannel{ChannelID: 30, AccessHash: 3})
	}

	chats := []tg.ChatClass{
		old,
		&tg.Channel{ID: 30, AccessHash: 3, Title: "New", Megagroup: true, Photo: &tg.ChatPhotoEmpty{}},
	}

	if combined {
		return &tg.UpdatesCombined{Chats: chats}
	}

	return &tg.Updates{Chats: chats}
}

// The new supergroup is reported once, in either envelope form, and its
// access hash is cached so its numeric ID works afterwards.
func TestUpgradeToSupergroup_FindsTheChannelAndCachesIt(t *testing.T) {
	for name, envelope := range map[string]tg.UpdatesClass{
		"updates, migrated_to":         migratedEnvelope(false, true),
		"updatesCombined, migrated_to": migratedEnvelope(true, true),
		"updates, fallback":            migratedEnvelope(false, false),
	} {
		wrap := newWrapperWithInvoker(&groupInvoker{migrate: envelope})

		info, err := wrap.UpgradeToSupergroup(t.Context(), InputPeer{Type: PeerChat, ID: 7})
		if err != nil || info.Peer.ID != 30 {
			t.Errorf("%s: info = %+v, err = %v; want supergroup 30", name, info, err)

			continue
		}

		if cached, ok := wrap.cache.Lookup(PeerChannel, 30); !ok || cached.AccessHash != 3 {
			t.Errorf("%s: cache = %+v (%v), want the new supergroup's hash", name, cached, ok)
		}
	}
}

// The event ID goes out as the exact decimal string: a JSON number above 2^53
// is rounded by a client that parses numbers as float64, and the maxId copied
// from it would page from the wrong event.
func TestAdminLogEvent_IDSerializesAsTheExactDecimalString(t *testing.T) {
	invoker := &groupInvoker{adminLog: &tg.ChannelsAdminLogResults{Events: []tg.ChannelAdminLogEvent{{
		ID: 1<<53 + 1, Action: &tg.ChannelAdminLogEventActionChangeTitle{},
	}}}}

	events, err := newWrapperWithInvoker(invoker).GetAdminLog(t.Context(), adminGroup, AdminLogOpts{Limit: 10})
	if err != nil {
		t.Fatalf("GetAdminLog: %v", err)
	}

	out, err := json.Marshal(events[0])
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	if !strings.Contains(string(out), `"id":"9007199254740993"`) {
		t.Errorf("event = %s, want id as the string \"9007199254740993\"", out)
	}
}

// migrated_to names the new supergroup; when the envelope does not carry
// that channel, another channel in it must not be taken for it (or cached).
func TestUpgradeToSupergroup_MissingNamedChannelIsAnError(t *testing.T) {
	old := &tg.Chat{ID: 7, Title: "Old", Photo: &tg.ChatPhotoEmpty{}}
	old.SetMigratedTo(&tg.InputChannel{ChannelID: 30, AccessHash: 3})

	envelope := &tg.Updates{Chats: []tg.ChatClass{
		old,
		&tg.Channel{ID: 99, AccessHash: 9, Title: "Other", Megagroup: true, Photo: &tg.ChatPhotoEmpty{}},
	}}
	wrap := newWrapperWithInvoker(&groupInvoker{migrate: envelope})

	info, err := wrap.UpgradeToSupergroup(t.Context(), InputPeer{Type: PeerChat, ID: 7})
	if !errors.Is(err, ErrNoChatInReply) {
		t.Errorf("info = %+v, err = %v; want ErrNoChatInReply", info, err)
	}

	if cached, ok := wrap.cache.Lookup(PeerChannel, 99); ok {
		t.Errorf("channel 99 was cached as the new supergroup: %+v", cached)
	}
}

func TestUpgradeToSupergroup_NoChannelInTheReplyIsAnError(t *testing.T) {
	wrap := newWrapperWithInvoker(&groupInvoker{migrate: &tg.Updates{}})

	_, err := wrap.UpgradeToSupergroup(t.Context(), InputPeer{Type: PeerChat, ID: 7})
	if !errors.Is(err, ErrNoChatInReply) {
		t.Errorf("err = %v, want ErrNoChatInReply", err)
	}
}

func TestJoinByInvite_ReadsTheChatFromEitherEnvelope(t *testing.T) {
	chats := []tg.ChatClass{&tg.Channel{ID: 30, AccessHash: 3, Title: "Club", Megagroup: true, Photo: &tg.ChatPhotoEmpty{}}}

	for name, envelope := range map[string]tg.UpdatesClass{
		"updates":         &tg.Updates{Chats: chats},
		"updatesCombined": &tg.UpdatesCombined{Chats: chats},
	} {
		wrap := newWrapperWithInvoker(&groupInvoker{join: &tg.MessagesChatInviteJoinResultOk{Updates: envelope}})

		info, err := wrap.JoinByInvite(t.Context(), "+abc")
		if err != nil || info.Peer.ID != 30 {
			t.Errorf("%s: info = %+v, err = %v; want chat 30", name, info, err)
		}
	}

	empty := newWrapperWithInvoker(&groupInvoker{join: &tg.MessagesChatInviteJoinResultOk{Updates: &tg.Updates{}}})

	_, err := empty.JoinByInvite(t.Context(), "+abc")
	if !errors.Is(err, ErrNoChatInReply) {
		t.Errorf("no chat: err = %v, want ErrNoChatInReply", err)
	}
}

func TestJoinByInvite_PaidSubscriptionNeedsTheWebView(t *testing.T) {
	wrap := newWrapperWithInvoker(&groupInvoker{join: &tg.MessagesChatInviteJoinResultWebView{}})

	_, err := wrap.JoinByInvite(t.Context(), "+abc")
	if !errors.Is(err, ErrInviteNeedsWebView) {
		t.Errorf("err = %v, want ErrInviteNeedsWebView", err)
	}
}

func TestJoinGroup_SendsTheChannel(t *testing.T) {
	invoker := &groupInvoker{}

	err := newWrapperWithInvoker(invoker).JoinGroup(t.Context(), adminGroup)
	if err != nil {
		t.Fatalf("join: %v", err)
	}

	if len(invoker.joins) != 1 {
		t.Fatalf("joins = %d, want 1", len(invoker.joins))
	}

	got, ok := invoker.joins[0].Channel.(*tg.InputChannel)
	if !ok || got.ChannelID != adminGroup.ID || got.AccessHash != adminGroup.AccessHash || invoker.joins[0].ForNews {
		t.Errorf("request = %+v, want channel %d/%d without for_news", invoker.joins[0], adminGroup.ID, adminGroup.AccessHash)
	}
}

// userOps calls each wrapper method that sends a caller-named user as an
// InputUser.
func userOps(t *testing.T) map[string]func(*Wrapper, InputPeer) error {
	t.Helper()

	basic := InputPeer{Type: PeerChat, ID: 7}
	ctx := t.Context()

	return map[string]func(*Wrapper, InputPeer) error{
		"AddGroupMember, channel":  func(w *Wrapper, u InputPeer) error { return w.AddGroupMember(ctx, adminGroup, u) },
		"AddGroupMember, basic":    func(w *Wrapper, u InputPeer) error { return w.AddGroupMember(ctx, basic, u) },
		"RemoveGroupMember, basic": func(w *Wrapper, u InputPeer) error { return w.RemoveGroupMember(ctx, basic, u) },
		"SetAdmin":                 func(w *Wrapper, u InputPeer) error { return w.SetAdmin(ctx, adminGroup, u, AdminRights{}, "") },
		"AddContact":               func(w *Wrapper, u InputPeer) error { return w.AddContact(ctx, u, "A", "", "") },
		"DeleteContact":            func(w *Wrapper, u InputPeer) error { return w.DeleteContact(ctx, u) },
		"GetUser":                  func(w *Wrapper, u InputPeer) error { _, err := w.GetUser(ctx, u); return err },
		"GetUserPhotos":            func(w *Wrapper, u InputPeer) error { _, err := w.GetUserPhotos(ctx, u, 1); return err },
		"GetCommonChats":           func(w *Wrapper, u InputPeer) error { _, err := w.GetCommonChats(ctx, u); return err },
		"InlineQuery":              func(w *Wrapper, u InputPeer) error { _, err := w.InlineQuery(ctx, u, adminGroup, "q", ""); return err },
		"CreateChat": func(w *Wrapper, u InputPeer) error {
			_, _, err := w.CreateChat(ctx, "T", []InputPeer{u}, false)
			return err
		},
		"SetPrivacy, allow":    func(w *Wrapper, u InputPeer) error { return w.SetPrivacy(ctx, privacyFor(u, true)) },
		"SetPrivacy, disallow": func(w *Wrapper, u InputPeer) error { return w.SetPrivacy(ctx, privacyFor(u, false)) },
	}
}

func privacyFor(user InputPeer, allow bool) *PrivacyUpdate {
	update := &PrivacyUpdate{Key: "last_seen", Value: PrivacyEverybody}
	if allow {
		update.AllowUsers = []InputPeer{user}
	} else {
		update.DisallowUsers = []InputPeer{user}
	}

	return update
}

// A group or channel sent as an InputUser keeps its ID, which names whichever
// user shares it: the allowlist checked the group, and only Telegram's
// access-hash check stood between the request and that user.
func TestUserOps_RefuseAGroupBeforeAnyRequest(t *testing.T) {
	for name, op := range userOps(t) {
		for _, user := range []InputPeer{{Type: PeerChat, ID: 20}, {Type: PeerChannel, ID: 20, AccessHash: 200}} {
			invoker := &chatOpsInvoker{}

			err := op(newChatOpsWrapper(invoker), user)
			if !errors.Is(err, ErrNotAUser) || len(invoker.sent) != 0 {
				t.Errorf("%s with %v: err = %v, sent %v; want ErrNotAUser and no request", name, user.Type, err, invoker.sent)
			}
		}
	}
}

// A method checking the wrong one of its peers would refuse a user too.
func TestUserOps_SendAUser(t *testing.T) {
	for name, op := range userOps(t) {
		invoker := &chatOpsInvoker{}

		err := op(newChatOpsWrapper(invoker), adminMember)
		if errors.Is(err, ErrNotAUser) || len(invoker.sent) == 0 {
			t.Errorf("%s: err = %v, sent %v; want the request to go out", name, err, invoker.sent)
		}
	}
}

// A supergroup can ban a channel identity, and that request keeps the peer's
// type, so a channel stays a valid member to remove there.
func TestRemoveGroupMember_RemovesAChannelFromASupergroup(t *testing.T) {
	invoker := &chatOpsInvoker{}
	member := InputPeer{Type: PeerChannel, ID: 20, AccessHash: 200}

	err := newChatOpsWrapper(invoker).RemoveGroupMember(t.Context(), adminGroup, member)
	if err != nil || len(invoker.sent) != 1 || invoker.sent[0] != "*tg.ChannelsEditBannedRequest" {
		t.Errorf("err = %v, sent %v; want one ChannelsEditBannedRequest", err, invoker.sent)
	}
}

func TestPhotoTools_RefuseANonImageBeforeAnyRequest(t *testing.T) {
	notes := writeTempFile(t, "notes.txt", 16)

	for name, op := range map[string]func(*Wrapper) error{
		"SetProfilePhoto": func(w *Wrapper) error { return w.SetProfilePhoto(t.Context(), notes) },
		"SetChatPhoto":    func(w *Wrapper) error { return w.SetChatPhoto(t.Context(), adminGroup, notes) },
	} {
		invoker := &chatOpsInvoker{}

		err := op(newChatOpsWrapper(invoker))
		if !errors.Is(err, ErrNotAnImage) || len(invoker.sent) != 0 {
			t.Errorf("%s: err = %v, sent %v; want ErrNotAnImage and no request", name, err, invoker.sent)
		}
	}
}
