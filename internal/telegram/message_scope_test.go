package telegram

import (
	"context"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

// scopeInvoker answers messages.getMessages with a fixed set of messages,
// whatever IDs were asked for, the way the server answers for IDs that
// belong to other chats, and records every delete it receives.
type scopeInvoker struct {
	messages []tg.MessageClass
	readErr  error
	deletes  []*tg.MessagesDeleteMessagesRequest
	forwards []*tg.MessagesForwardMessagesRequest
}

func (inv *scopeInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	switch req := input.(type) {
	case *tg.MessagesGetMessagesRequest:
		if inv.readErr != nil {
			return inv.readErr
		}

		return encodeAndDecode(&tg.MessagesMessages{Messages: inv.messages}, output)
	case *tg.MessagesDeleteMessagesRequest:
		inv.deletes = append(inv.deletes, req)

		return encodeAndDecode(&tg.MessagesAffectedMessages{Pts: 1, PtsCount: len(req.ID)}, output)
	case *tg.MessagesForwardMessagesRequest:
		inv.forwards = append(inv.forwards, req)

		return encodeAndDecode(&tg.Updates{}, output)
	default:
		return errors.Wrapf(errUnexpectedRequest, "%T", input)
	}
}

var (
	scopePeer    = InputPeer{Type: PeerUser, ID: 5, AccessHash: 50}
	scopeOwn     = &tg.Message{ID: 10, PeerID: &tg.PeerUser{UserID: 5}, Message: "ours"}
	scopeForeign = &tg.Message{ID: 11, PeerID: &tg.PeerUser{UserID: 6}, Message: "theirs"}
)

// messages.getMessages takes no peer, and the IDs of private chats and
// basic groups come from one account-wide sequence: an ID asked for in one
// chat can name a message of another, which must not come back.
func TestGetMessages_DropsMessagesOfAnotherChat(t *testing.T) {
	wrapper := newWrapperWithInvoker(&scopeInvoker{messages: []tg.MessageClass{scopeOwn, scopeForeign}})

	msgs, err := wrapper.GetMessages(context.Background(), scopePeer, []int{10, 11})
	if err != nil {
		t.Fatalf("GetMessages: %v", err)
	}

	if len(msgs) != 1 || msgs[0].ID != 10 {
		t.Errorf("messages = %+v, want only message 10 of user 5", msgs)
	}
}

// The single-message read behind media, polls, buttons and transcription
// must not hand over another chat's message either.
func TestGetMediaInfo_RefusesAMessageOfAnotherChat(t *testing.T) {
	for _, tc := range []struct {
		name    string
		owner   int64
		wantErr bool
	}{
		{name: "own chat", owner: 5},
		{name: "another chat", owner: 6, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := &tg.Message{ID: 11, PeerID: &tg.PeerUser{UserID: tc.owner}}
			msg.SetMedia(documentMedia("application/pdf"))
			wrapper := newWrapperWithInvoker(&scopeInvoker{messages: []tg.MessageClass{msg}})

			_, err := wrapper.GetMediaInfo(context.Background(), scopePeer, 11)
			if (err != nil) != tc.wantErr {
				t.Errorf("GetMediaInfo through user 5 of a message of user %d: err = %v, want error %v",
					tc.owner, err, tc.wantErr)
			}
		})
	}
}

// A message that names no chat is not taken as the requested chat's.
func TestIsPeer_TrustsNoZero(t *testing.T) {
	if isPeer(InputPeer{}, scopePeer) {
		t.Error("isPeer took a message with no peer as user 5's")
	}
}

// messages.deleteMessages takes no peer either: one ID of another chat
// refuses the whole call before anything is deleted.
func TestDeleteMessages_RefusesAMessageOfAnotherChat(t *testing.T) {
	invoker := &scopeInvoker{messages: []tg.MessageClass{scopeOwn, scopeForeign}}
	wrapper := newWrapperWithInvoker(invoker)

	err := wrapper.DeleteMessages(context.Background(), scopePeer, []int{10, 11}, true)
	if !errors.Is(err, ErrMessageNotInChat) {
		t.Errorf("err = %v, want ErrMessageNotInChat", err)
	}

	if len(invoker.deletes) != 0 {
		t.Errorf("deleted %v, want nothing deleted", invoker.deletes[0].ID)
	}
}

// A repeated delete (a resend, a caller's retry) finds only empty slots,
// which name no chat: it succeeds without a request, as the first did.
func TestDeleteMessages_AlreadyDeletedIsNotARefusal(t *testing.T) {
	invoker := &scopeInvoker{messages: []tg.MessageClass{&tg.MessageEmpty{ID: 10}, &tg.MessageEmpty{ID: 11}}}
	wrapper := newWrapperWithInvoker(invoker)

	err := wrapper.DeleteMessages(context.Background(), scopePeer, []int{10, 11}, true)
	if err != nil || len(invoker.deletes) != 0 {
		t.Errorf("err = %v after %d delete(s), want success with none", err, len(invoker.deletes))
	}
}

// The chat's own messages are deleted, service ones included; an ID that
// names no message is left out of the request.
func TestDeleteMessages_DeletesTheChatsOwnMessages(t *testing.T) {
	invoker := &scopeInvoker{messages: []tg.MessageClass{
		scopeOwn,
		&tg.MessageService{ID: 12, PeerID: &tg.PeerUser{UserID: 5}, Action: &tg.MessageActionHistoryClear{}},
		&tg.MessageEmpty{ID: 13},
	}}
	wrapper := newWrapperWithInvoker(invoker)

	err := wrapper.DeleteMessages(context.Background(), scopePeer, []int{10, 12, 13}, true)
	if err != nil {
		t.Fatalf("DeleteMessages: %v", err)
	}

	if len(invoker.deletes) != 1 || len(invoker.deletes[0].ID) != 2 ||
		invoker.deletes[0].ID[0] != 10 || invoker.deletes[0].ID[1] != 12 || !invoker.deletes[0].Revoke {
		t.Errorf("deletes = %+v, want one revoking delete of 10 and 12", invoker.deletes)
	}
}

var scopeDest = InputPeer{Type: PeerUser, ID: 7, AccessHash: 70}

// messages.forwardMessages names from_peer, but whether the server binds the
// IDs to it in a private chat or basic group is unverified, so the IDs are
// checked first: one ID of another chat refuses the whole forward.
func TestForwardMessages_RefusesAMessageOfAnotherChat(t *testing.T) {
	invoker := &scopeInvoker{messages: []tg.MessageClass{scopeOwn, scopeForeign}}

	_, err := newWrapperWithInvoker(invoker).ForwardMessages(context.Background(), scopePeer, scopeDest, []int{10, 11}, nil)
	if !errors.Is(err, ErrMessageNotInChat) {
		t.Errorf("err = %v, want ErrMessageNotInChat", err)
	}

	if len(invoker.forwards) != 0 {
		t.Errorf("forwarded %v, want no forward request", invoker.forwards[0].ID)
	}
}

// The chat's own messages are forwarded in the order asked for; an ID that
// names no message is left out, with a random ID per forwarded message.
func TestForwardMessages_ForwardsTheChatsOwnMessagesInOrder(t *testing.T) {
	invoker := &scopeInvoker{messages: []tg.MessageClass{
		scopeOwn,
		&tg.MessageService{ID: 12, PeerID: &tg.PeerUser{UserID: 5}, Action: &tg.MessageActionHistoryClear{}},
		&tg.MessageEmpty{ID: 13},
	}}

	_, err := newWrapperWithInvoker(invoker).ForwardMessages(context.Background(), scopePeer, scopeDest, []int{12, 13, 10}, nil)
	if err != nil {
		t.Fatalf("ForwardMessages: %v", err)
	}

	if len(invoker.forwards) != 1 {
		t.Fatalf("forwards = %d, want one", len(invoker.forwards))
	}

	req := invoker.forwards[0]
	if len(req.ID) != 2 || req.ID[0] != 12 || req.ID[1] != 10 || len(req.RandomID) != 2 {
		t.Errorf("forward ID = %v with %d random ID(s), want [12 10] with 2", req.ID, len(req.RandomID))
	}
}

// IDs that all name no message leave nothing to forward: no request goes out.
func TestForwardMessages_NothingLeftSendsNoRequest(t *testing.T) {
	invoker := &scopeInvoker{messages: []tg.MessageClass{&tg.MessageEmpty{ID: 10}}}

	msgs, err := newWrapperWithInvoker(invoker).ForwardMessages(context.Background(), scopePeer, scopeDest, []int{10}, nil)
	if err != nil || len(msgs) != 0 || len(invoker.forwards) != 0 {
		t.Errorf("msgs = %v, err = %v after %d forward(s), want nothing and no request", msgs, err, len(invoker.forwards))
	}
}

// A channel numbers its own messages, so its forward is not read first.
func TestForwardMessages_FromAChannelIsNotReadFirst(t *testing.T) {
	invoker := &scopeInvoker{}
	channel := InputPeer{Type: PeerChannel, ID: 9, AccessHash: 90}

	_, err := newWrapperWithInvoker(invoker).ForwardMessages(context.Background(), channel, scopeDest, []int{10, 11}, nil)
	if err != nil || len(invoker.forwards) != 1 || len(invoker.forwards[0].ID) != 2 {
		t.Errorf("err = %v, forwards = %d; want one forward of both IDs", err, len(invoker.forwards))
	}
}

// A failed pre-read sends neither the delete nor the forward, and its error
// names what was being read, not an operation the call never attempted.
func TestScopedCalls_FailedPreReadSendsNothing(t *testing.T) {
	ctx := context.Background()

	for name, call := range map[string]func(*Wrapper) error{
		"delete": func(w *Wrapper) error { return w.DeleteMessages(ctx, scopePeer, []int{10}, true) },
		"forward": func(w *Wrapper) error {
			_, err := w.ForwardMessages(ctx, scopePeer, scopeDest, []int{10}, nil)

			return err
		},
	} {
		invoker := &scopeInvoker{readErr: errors.New("server unavailable")}

		err := call(newWrapperWithInvoker(invoker))
		if err == nil || len(invoker.deletes) != 0 || len(invoker.forwards) != 0 {
			t.Errorf("%s: err = %v after %d delete(s), %d forward(s); want an error and no request",
				name, err, len(invoker.deletes), len(invoker.forwards))
		}

		if name == "forward" && err != nil && strings.Contains(err.Error(), "delete") {
			t.Errorf("forward error %q speaks of deleting", err)
		}
	}
}
