package telegram

import (
	"context"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

const minSenderID = int64(7002)

// minUserInvoker serves pages of one message whose sender is a min user, and
// answers the request for that user with answer or err.
type minUserInvoker struct {
	page   *tg.MessagesMessages
	answer *tg.User
	err    error
	asked  []*tg.InputUserFromMessage
}

func (m *minUserInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	switch req := input.(type) {
	case *tg.MessagesGetHistoryRequest, *tg.MessagesSearchGlobalRequest, *tg.MessagesGetScheduledHistoryRequest:
		return encodeAndDecode(m.page, output)
	case *tg.UsersGetUsersRequest:
		from, ok := req.ID[0].(*tg.InputUserFromMessage)
		if !ok {
			return errUnexpectedRequest
		}

		m.asked = append(m.asked, from)

		if m.err != nil {
			return m.err
		}

		return encodeAndDecode(&tg.UserClassVector{Elems: []tg.UserClass{m.answer}}, output)
	default:
		return errUnexpectedRequest
	}
}

func minSender() *tg.User {
	user := userWithHash(minSenderID, minOnlyHash)
	user.SetMin(true)

	return user
}

func pageWith(msg *tg.Message) *tg.MessagesMessages {
	return &tg.MessagesMessages{Messages: []tg.MessageClass{msg}, Users: []tg.UserClass{minSender()}}
}

func sentTo(chat InputPeer, msgID int) *tg.Message {
	msg := &tg.Message{ID: msgID, PeerID: &tg.PeerChannel{ChannelID: chat.ID}}
	msg.SetFromID(&tg.PeerUser{UserID: minSenderID})

	return msg
}

func forwardedTo(chat InputPeer, msgID int) *tg.Message {
	var header tg.MessageFwdHeader

	header.SetFromID(&tg.PeerUser{UserID: minSenderID})

	msg := &tg.Message{ID: msgID, PeerID: &tg.PeerChannel{ChannelID: chat.ID}}
	msg.SetFwdFrom(header)

	return msg
}

// Telegram takes a user it described only in part together with the message
// they were seen in.
func TestResolvePeer_MinUserIsAskedForByTheirMessage(t *testing.T) {
	chat := InputPeer{Type: PeerChannel, ID: 1, AccessHash: 5}

	for name, msg := range map[string]*tg.Message{"sender": sentTo(chat, 33), "forward origin": forwardedTo(chat, 33)} {
		invoker := &minUserInvoker{page: pageWith(msg), answer: userWithHash(minSenderID, fullHash)}
		wrap := newWrapperWithInvoker(invoker)

		_, _, _, err := wrap.GetHistory(t.Context(), chat, HistoryOpts{Limit: 10})
		if err != nil {
			t.Fatalf("%s: GetHistory: %v", name, err)
		}

		for range 2 {
			peer, resolveErr := wrap.ResolvePeer(t.Context(), int64ToString(minSenderID))
			if resolveErr != nil || peer.AccessHash != fullHash {
				t.Errorf("%s: %+v, %v; want the full hash", name, peer, resolveErr)
			}
		}

		want := &tg.InputUserFromMessage{Peer: InputPeerToTG(chat), MsgID: 33, UserID: minSenderID}
		if len(invoker.asked) != 1 || invoker.asked[0].String() != want.String() {
			t.Errorf("%s: asked %v, want one request for %v", name, invoker.asked, want)
		}
	}
}

// A refusal or an answer that is still partial will not change for this
// message, so it is not asked for again until the chat is read again. After a
// rate limit or a failure of Telegram's own it is.
func TestResolvePeer_MinUserAnswersThatDoNotHelp(t *testing.T) {
	chat := InputPeer{Type: PeerChannel, ID: 1, AccessHash: 5}

	for name, tc := range map[string]struct {
		err   error
		asked int
	}{
		"refused": {tgerr.New(400, "MSG_ID_INVALID"), 1},
		"partial": {nil, 1},
		"flood":   {tgerr.New(420, "FLOOD_WAIT_30"), 2},
		"failed":  {tgerr.New(500, "INTERDC_2_CALL_ERROR"), 2},
	} {
		invoker := &minUserInvoker{page: pageWith(sentTo(chat, 33)), answer: minSender(), err: tc.err}
		wrap := newWrapperWithInvoker(invoker)

		_, _, _, err := wrap.GetHistory(t.Context(), chat, HistoryOpts{Limit: 10})
		if err != nil {
			t.Fatalf("%s: GetHistory: %v", name, err)
		}

		for range 2 {
			peer, resolveErr := wrap.ResolvePeer(t.Context(), int64ToString(minSenderID))
			if _, flood := tgerr.AsFloodWait(resolveErr); peer.AccessHash != 0 || flood != (name == "flood") {
				t.Errorf("%s: %+v, %v", name, peer, resolveErr)
			}
		}

		if len(invoker.asked) != tc.asked {
			t.Errorf("%s: %d requests, want %d", name, len(invoker.asked), tc.asked)
		}
	}
}

// The message is named together with its chat, so it must be one of the chat
// that was read. A scheduled message has an ID of another numbering, and a
// global search reads chats nobody named.
func TestResolvePeer_MinUserSeenElsewhereIsNotAskedFor(t *testing.T) {
	chat := InputPeer{Type: PeerChannel, ID: 1, AccessHash: 5}
	other := InputPeer{Type: PeerChannel, ID: 2, AccessHash: 6}

	for name, tc := range map[string]struct {
		msg  *tg.Message
		read func(*Wrapper) error
	}{
		"a message of another chat": {sentTo(other, 33), func(w *Wrapper) error {
			_, _, _, err := w.GetHistory(t.Context(), chat, HistoryOpts{Limit: 10})

			return err
		}},
		"scheduled": {sentTo(chat, 33), func(w *Wrapper) error {
			_, err := w.GetScheduledMessages(t.Context(), chat)

			return err
		}},
		"global search": {sentTo(chat, 33), func(w *Wrapper) error {
			_, err := w.SearchGlobal(t.Context(), "x", &SearchGlobalOpts{})

			return err
		}},
	} {
		invoker := &minUserInvoker{page: pageWith(tc.msg), answer: userWithHash(minSenderID, fullHash)}
		wrap := newWrapperWithInvoker(invoker)

		err := tc.read(wrap)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		_, err = wrap.ResolvePeer(t.Context(), int64ToString(minSenderID))
		if err != nil || len(invoker.asked) != 0 {
			t.Errorf("%s: err = %v, asked %v; want no request", name, err, invoker.asked)
		}
	}
}

func TestMinUsers_StayBounded(t *testing.T) {
	var users minUsers

	for batch := range int64(maxMinUsers/100 + 2) {
		seen := make(map[int64]seenIn, 100)
		for idx := range int64(100) {
			seen[batch*100+idx] = seenIn{msgID: 1}
		}

		users.add(seen)

		if _, kept := users.get(batch * 100); !kept {
			t.Fatalf("batch %d is not kept", batch)
		}
	}

	if len(users.seen) > maxMinUsers {
		t.Errorf("%d users are kept, want at most %d", len(users.seen), maxMinUsers)
	}
}
