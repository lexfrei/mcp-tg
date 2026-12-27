package telegram

import (
	"context"
	"reflect"
	"testing"

	"github.com/gotd/td/tg"
)

func userRefTo(id int64) PeerRef {
	return PeerRef{Peer: InputPeer{Type: PeerUser, ID: id}}
}

func serviceMessage(id int, action tg.MessageActionClass) *tg.MessageService {
	msg := &tg.MessageService{ID: id, Date: 100, PeerID: &tg.PeerUser{UserID: 5}, Action: action}
	msg.SetFromID(&tg.PeerUser{UserID: 7})

	return msg
}

func groupCallAction(duration int) *tg.MessageActionGroupCall {
	action := &tg.MessageActionGroupCall{Call: &tg.InputGroupCall{ID: 1}}
	if duration > 0 {
		action.SetDuration(duration)
	}

	return action
}

func missedVideoCall() *tg.MessageActionPhoneCall {
	action := &tg.MessageActionPhoneCall{Video: true}
	action.SetReason(&tg.PhoneCallDiscardReasonMissed{})

	return action
}

func finishedCall() *tg.MessageActionPhoneCall {
	action := &tg.MessageActionPhoneCall{}
	action.SetReason(&tg.PhoneCallDiscardReasonHangup{})
	action.SetDuration(35)

	return action
}

func endedCall(reason tg.PhoneCallDiscardReasonClass) *tg.MessageActionPhoneCall {
	action := &tg.MessageActionPhoneCall{}
	action.SetReason(reason)

	return action
}

func leftConference() *tg.MessageActionConferenceCall {
	action := &tg.MessageActionConferenceCall{Video: true}
	action.SetDuration(90)

	return action
}

func hiddenTopic() *tg.MessageActionTopicEdit {
	action := &tg.MessageActionTopicEdit{}
	action.SetHidden(true)

	return action
}

func automaticTimer() *tg.MessageActionSetMessagesTTL {
	action := &tg.MessageActionSetMessagesTTL{Period: 86400}
	action.SetAutoSettingFrom(8)

	return action
}

func conferenceCall() *tg.MessageActionConferenceCall {
	action := &tg.MessageActionConferenceCall{Missed: true}
	action.SetOtherParticipants([]tg.PeerClass{&tg.PeerUser{UserID: 8}})

	return action
}

func reopenedTopic() *tg.MessageActionTopicEdit {
	action := &tg.MessageActionTopicEdit{}
	action.SetTitle("News")
	action.SetClosed(false)

	return action
}

func TestConvertServiceMessage_MapsActions(t *testing.T) {
	reopened, hidden := false, true

	for name, tc := range map[string]struct {
		action tg.MessageActionClass
		want   ServiceAction
	}{
		"chat created": {
			action: &tg.MessageActionChatCreate{Title: "Team", Users: []int64{7, 8}},
			want:   ServiceAction{Action: ServiceChatCreated, Title: "Team", Users: []PeerRef{userRefTo(7), userRefTo(8)}},
		},
		"channel created": {
			action: &tg.MessageActionChannelCreate{Title: "Team"},
			want:   ServiceAction{Action: ServiceChannelCreated, Title: "Team"},
		},
		"joined": {
			action: &tg.MessageActionChatAddUser{Users: []int64{7}},
			want:   ServiceAction{Action: ServiceMemberJoined},
		},
		"joined by link": {
			action: &tg.MessageActionChatJoinedByLink{InviterID: 8},
			want:   ServiceAction{Action: ServiceMemberJoinedByLink, Inviter: new(userRefTo(8))},
		},
		"joined by request": {
			action: &tg.MessageActionChatJoinedByRequest{},
			want:   ServiceAction{Action: ServiceMemberJoinedByRequest},
		},
		"added": {
			action: &tg.MessageActionChatAddUser{Users: []int64{8}},
			want:   ServiceAction{Action: ServiceMembersAdded, Users: []PeerRef{userRefTo(8)}},
		},
		"left": {
			action: &tg.MessageActionChatDeleteUser{UserID: 7},
			want:   ServiceAction{Action: ServiceMemberLeft},
		},
		"removed": {
			action: &tg.MessageActionChatDeleteUser{UserID: 8},
			want:   ServiceAction{Action: ServiceMemberRemoved, Users: []PeerRef{userRefTo(8)}},
		},
		"title": {
			action: &tg.MessageActionChatEditTitle{Title: "New"},
			want:   ServiceAction{Action: ServiceTitleChanged, Title: "New"},
		},
		"photo":         {action: &tg.MessageActionChatEditPhoto{}, want: ServiceAction{Action: ServicePhotoChanged}},
		"photo removed": {action: &tg.MessageActionChatDeletePhoto{}, want: ServiceAction{Action: ServicePhotoRemoved}},
		"pin":           {action: &tg.MessageActionPinMessage{}, want: ServiceAction{Action: ServiceMessagePinned}},
		"history cleared": {
			action: &tg.MessageActionHistoryClear{}, want: ServiceAction{Action: ServiceHistoryCleared},
		},
		"migrated to": {
			action: &tg.MessageActionChatMigrateTo{ChannelID: 9},
			want:   ServiceAction{Action: ServiceMigratedTo, Chat: &PeerRef{Peer: InputPeer{Type: PeerChannel, ID: 9}}},
		},
		"migrated from": {
			action: &tg.MessageActionChannelMigrateFrom{Title: "Old", ChatID: 9},
			want: ServiceAction{
				Action: ServiceMigratedFrom, Chat: &PeerRef{Peer: InputPeer{Type: PeerChat, ID: 9}, Name: "Old"},
			},
		},
		"topic created": {
			action: &tg.MessageActionTopicCreate{Title: "News"},
			want:   ServiceAction{Action: ServiceTopicCreated, Title: "News"},
		},
		"topic reopened and renamed": {
			action: reopenedTopic(),
			want:   ServiceAction{Action: ServiceTopicEdited, Title: "News", Closed: &reopened},
		},
		"topic hidden": {action: hiddenTopic(), want: ServiceAction{Action: ServiceTopicEdited, Hidden: &hidden}},
		"busy call": {
			action: endedCall(&tg.PhoneCallDiscardReasonBusy{}),
			want:   ServiceAction{Action: ServicePhoneCall, Reason: "busy"},
		},
		"dropped call": {
			action: endedCall(&tg.PhoneCallDiscardReasonDisconnect{}),
			want:   ServiceAction{Action: ServicePhoneCall, Reason: "disconnect"},
		},
		"call moved to a conference": {
			action: endedCall(&tg.PhoneCallDiscardReasonMigrateConferenceCall{}),
			want:   ServiceAction{Action: ServicePhoneCall, Reason: "moved_to_conference"},
		},
		"video conference left": {
			action: leftConference(),
			want:   ServiceAction{Action: ServiceConferenceCall, Video: true, Duration: 90},
		},
		"automatic auto-delete": {
			action: automaticTimer(),
			want:   ServiceAction{Action: ServiceAutoDeleteChanged, Period: 86400, AutoSettingFrom: new(userRefTo(8))},
		},
		"missed video call": {
			action: missedVideoCall(),
			want:   ServiceAction{Action: ServicePhoneCall, Video: true, Reason: "missed"},
		},
		"finished call": {
			action: finishedCall(),
			want:   ServiceAction{Action: ServicePhoneCall, Reason: "hangup", Duration: 35},
		},
		"conference call": {
			action: conferenceCall(),
			want:   ServiceAction{Action: ServiceConferenceCall, Reason: "missed", Users: []PeerRef{userRefTo(8)}},
		},
		"conference call this account is in": {
			action: &tg.MessageActionConferenceCall{Active: true},
			want:   ServiceAction{Action: ServiceConferenceCall, Active: true},
		},
		"group call started": {action: groupCallAction(0), want: ServiceAction{Action: ServiceGroupCallStarted}},
		"group call ended": {
			action: groupCallAction(60), want: ServiceAction{Action: ServiceGroupCallEnded, Duration: 60},
		},
		"auto-delete": {
			action: &tg.MessageActionSetMessagesTTL{Period: 86400},
			want:   ServiceAction{Action: ServiceAutoDeleteChanged, Period: 86400},
		},
		"unmapped": {
			action: &tg.MessageActionScreenshotTaken{},
			want:   ServiceAction{Action: ServiceOther, RawType: "messageActionScreenshotTaken"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := convertServiceMessage(serviceMessage(3, tc.action))

			if got.Type != MessageTypeService || got.Text != "" || got.ID != 3 || got.Date != 100 || got.FromID != 7 {
				t.Errorf("message = %+v, want service message 3 of user 7 with no text", got)
			}

			if got.Service == nil || !reflect.DeepEqual(*got.Service, tc.want) {
				t.Errorf("service = %+v, want %+v", got.Service, tc.want)
			}
		})
	}
}

// A channel and a user can share a numeric ID, and an anonymous sender has none.
func TestConvertServiceMessage_OnlyAUserSenderJoinsOrLeaves(t *testing.T) {
	for name, sender := range map[string]tg.PeerClass{
		"channel with the member's ID": &tg.PeerChannel{ChannelID: 7},
		"no sender":                    nil,
	} {
		for want, action := range map[string]tg.MessageActionClass{
			ServiceMembersAdded:  &tg.MessageActionChatAddUser{Users: []int64{7}},
			ServiceMemberRemoved: &tg.MessageActionChatDeleteUser{UserID: 7},
		} {
			raw := serviceMessage(3, action)
			raw.FromID = sender

			if got := convertServiceMessage(raw).Service; got.Action != want || len(got.Users) != 1 {
				t.Errorf("%s: service = %+v, want %s with one user", name, got, want)
			}
		}
	}
}

func TestConvertServiceMessage_WithoutAnActionIsOther(t *testing.T) {
	got := convertServiceMessage(&tg.MessageService{ID: 3})
	if got.Service == nil || got.Service.Action != ServiceOther || got.Service.RawType != "" {
		t.Errorf("service = %+v, want other with no raw type", got.Service)
	}
}

func TestConvertServiceMessage_KeepsTheReplyHeader(t *testing.T) {
	header := &tg.MessageReplyHeader{}
	header.SetReplyToMsgID(42)
	header.SetReplyToTopID(40)

	raw := serviceMessage(3, &tg.MessageActionPinMessage{})
	raw.Out = true
	raw.SetReplyTo(header)

	got := convertServiceMessage(raw)
	if got.ReplyTo == nil || got.ReplyTo.MessageID != 42 || got.TopicID != 40 || !got.Out {
		t.Errorf("message = %+v, want an outgoing one replying to 42 in topic 40", got)
	}

	bare := convertServiceMessage(serviceMessage(3, &tg.MessageActionPinMessage{}))
	if bare.ReplyTo != nil || bare.TopicID != 0 || bare.Out {
		t.Errorf("message = %+v, want no reply, no topic, not outgoing", bare)
	}
}

func TestConvertServiceMessage_MarksTheAccountsOwnCall(t *testing.T) {
	for _, action := range []tg.MessageActionClass{finishedCall(), conferenceCall()} {
		raw := serviceMessage(3, action)
		raw.Out = true

		if got := convertServiceMessage(raw); !got.Service.Outgoing {
			t.Errorf("%s: outgoing = false for a call the account made", action.TypeName())
		}
	}
}

func TestExtractMessages_NamesTheServiceActionsPeers(t *testing.T) {
	added := serviceMessage(1, &tg.MessageActionChatAddUser{Users: []int64{8}})
	link := serviceMessage(2, &tg.MessageActionChatJoinedByLink{InviterID: 8})
	moved := serviceMessage(3, &tg.MessageActionChatMigrateTo{ChannelID: 9})
	timer := serviceMessage(4, automaticTimer())

	msgs, _ := extractMessages(&tg.MessagesMessages{
		Messages: []tg.MessageClass{added, link, moved, timer},
		Users: []tg.UserClass{
			&tg.User{ID: 7, FirstName: "Alice"}, &tg.User{ID: 8, FirstName: "Bob", Username: "bob"},
		},
		Chats: []tg.ChatClass{&tg.Channel{ID: 9, Title: "Team"}},
	}, InputPeer{Type: PeerUser, ID: 5})

	if len(msgs) != 4 {
		t.Fatalf("messages = %+v, want four", msgs)
	}

	if msgs[0].FromName != "Alice" {
		t.Errorf("sender = %q, want Alice", msgs[0].FromName)
	}

	if bob := msgs[0].Service.Users[0]; bob.Name != "Bob" || bob.Username != "bob" {
		t.Errorf("added user = %+v, want Bob @bob", bob)
	}

	if inviter := msgs[1].Service.Inviter; inviter.Name != "Bob" {
		t.Errorf("inviter = %+v, want Bob", inviter)
	}

	if chat := msgs[2].Service.Chat; chat.Name != "Team" {
		t.Errorf("chat = %+v, want Team", chat)
	}

	if owner := msgs[3].Service.AutoSettingFrom; owner.Name != "Bob" {
		t.Errorf("owner of the default timer = %+v, want Bob", owner)
	}
}

func TestGetMessages_ReturnsServiceMessagesOfTheChatOnly(t *testing.T) {
	foreign := serviceMessage(13, &tg.MessageActionPinMessage{})
	foreign.PeerID = &tg.PeerUser{UserID: 6}

	wrapper := newWrapperWithInvoker(&scopeInvoker{messages: []tg.MessageClass{
		serviceMessage(12, &tg.MessageActionPinMessage{}), foreign, &tg.MessageEmpty{ID: 14},
	}})

	msgs, err := wrapper.GetMessages(context.Background(), scopePeer, []int{12, 13, 14})
	if err != nil {
		t.Fatalf("GetMessages: %v", err)
	}

	if len(msgs) != 1 || msgs[0].ID != 12 || msgs[0].Service == nil {
		t.Errorf("messages = %+v, want only service message 12", msgs)
	}
}

func TestGetHistory_ServiceMessagesAreOptIn(t *testing.T) {
	mixed := tgHistoryPage(999, 300, 40)
	mixed.Messages = append(servicePage(302, 2).Messages, mixed.Messages...)

	for name, tc := range map[string]struct {
		include bool
		want    int
	}{
		"left out by default": {want: 40},
		"included":            {include: true, want: 42},
	} {
		t.Run(name, func(t *testing.T) {
			inv := &historyInvoker{byOffset: map[int]*tg.MessagesMessagesSlice{0: mixed}}
			wrapper := &Wrapper{api: tg.NewClient(inv), cache: NewPeerCache()}

			msgs, _, _, err := wrapper.GetHistory(context.Background(),
				InputPeer{Type: PeerUser, ID: 1, AccessHash: 2}, HistoryOpts{IncludeService: tc.include})
			if err != nil {
				t.Fatalf("GetHistory: %v", err)
			}

			if len(msgs) != tc.want {
				t.Errorf("messages = %d, want %d", len(msgs), tc.want)
			}
		})
	}
}

// A page of nothing but service messages is not the end of the history, and
// it takes none of the limit when they were not asked for.
func TestGetHistory_WalksPastAServicePage(t *testing.T) {
	inv := &historyInvoker{byOffset: map[int]*tg.MessagesMessagesSlice{
		0:   servicePage(300, 100),
		201: tgHistoryPage(999, 200, 40),
	}}
	wrapper := &Wrapper{api: tg.NewClient(inv), cache: NewPeerCache()}

	msgs, _, _, err := wrapper.GetHistory(context.Background(),
		InputPeer{Type: PeerUser, ID: 1, AccessHash: 2}, HistoryOpts{Limit: 100})
	if err != nil {
		t.Fatalf("GetHistory: %v", err)
	}

	if len(msgs) != 40 || msgs[0].ID != 200 {
		t.Errorf("messages = %d, want the 40 behind the service page", len(msgs))
	}
}

func TestSearch_ReturnsServiceMessages(t *testing.T) {
	resp := &tg.MessagesMessagesSlice{Count: 9, Messages: []tg.MessageClass{
		&tg.Message{ID: 11, Date: 2000, Message: "newer", PeerID: &tg.PeerUser{UserID: 1}},
		serviceMessage(10, &tg.MessageActionChatEditPhoto{Photo: &tg.PhotoEmpty{}}),
	}}
	wrapper := newSearchWrapper(&searchInvoker{resp: resp})

	msgs, total, err := wrapper.SearchMessages(context.Background(), searchChatPeer(), "", SearchOpts{})
	if err != nil || len(msgs) != 2 || total != 9 {
		t.Errorf("SearchMessages = %d of %d, err %v, want 2 of 9", len(msgs), total, err)
	}

	page, err := wrapper.SearchGlobal(context.Background(), "", &SearchGlobalOpts{})
	if err != nil {
		t.Fatalf("SearchGlobal: %v", err)
	}

	if len(page.Messages) != 2 || page.NextRate != 100 {
		t.Errorf("page = %d messages, next rate %d, want 2 and the service message's date 100",
			len(page.Messages), page.NextRate)
	}
}

// A send can post a service message next to the sent one, and the echo must
// report the sent one.
func TestFirstMessageFromUpdates_SkipsServiceMessages(t *testing.T) {
	got := firstMessageFromUpdates([]tg.UpdateClass{
		&tg.UpdateNewMessage{Message: serviceMessage(3, &tg.MessageActionPinMessage{})},
		&tg.UpdateNewMessage{Message: &tg.Message{ID: 4, PeerID: &tg.PeerUser{UserID: 5}}},
	}, nil, nil)

	if got == nil || got.ID != 4 {
		t.Errorf("echo = %+v, want message 4", got)
	}
}
