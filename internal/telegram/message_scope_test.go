package telegram

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/uploader"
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

var errReachedTelegram = errors.New("the request was sent")

// recordingInvoker answers messages.getMessages with a fixed set of messages
// and fails every other request with errReachedTelegram, recording them all.
type recordingInvoker struct {
	messages []tg.MessageClass
	readErr  error
	requests []string
}

func (inv *recordingInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	inv.requests = append(inv.requests, fmt.Sprintf("%T", input))

	if _, isRead := input.(*tg.MessagesGetMessagesRequest); isRead {
		if inv.readErr != nil {
			return inv.readErr
		}

		return encodeAndDecode(&tg.MessagesMessages{Messages: inv.messages}, output)
	}

	return errReachedTelegram
}

const getMessagesRequest = "*tg.MessagesGetMessagesRequest"

func newUploadingWrapper(invoker tg.Invoker) *Wrapper {
	wrapper := newWrapperWithInvoker(invoker)
	wrapper.up = uploader.NewUploader(wrapper.api)

	return wrapper
}

// scopedCalls is every wrapper method that names a message next to a chat
// and reads the message first, called with message msgID.
func scopedCalls(t *testing.T) map[string]func(wrapper *Wrapper, peer InputPeer, msgID int) error {
	t.Helper()

	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "file.txt")

	err := os.WriteFile(path, []byte("content"), 0o600)
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	calls := map[string]func(*Wrapper, InputPeer, int) error{
		"edit": func(w *Wrapper, peer InputPeer, msgID int) error {
			_, err := w.EditMessage(ctx, peer, msgID, "text", ParseModePlain, true)

			return err
		},
		"react": func(w *Wrapper, peer InputPeer, msgID int) error {
			return w.SendReaction(ctx, peer, msgID, ReactionOpts{Emojis: []string{"👍"}})
		},
		"remove reactions": func(w *Wrapper, peer InputPeer, msgID int) error {
			return w.SendReaction(ctx, peer, msgID, ReactionOpts{Remove: true})
		},
		"get reactions": func(w *Wrapper, peer InputPeer, msgID int) error {
			_, err := w.GetReactions(ctx, peer, msgID, 0)

			return err
		},
		"read by": func(w *Wrapper, peer InputPeer, msgID int) error {
			_, err := w.GetMessageReadBy(ctx, peer, msgID)

			return err
		},
		"pin":   func(w *Wrapper, peer InputPeer, msgID int) error { return w.PinMessage(ctx, peer, msgID, false) },
		"unpin": func(w *Wrapper, peer InputPeer, msgID int) error { return w.PinMessage(ctx, peer, msgID, true) },
		"draft a reply": func(w *Wrapper, peer InputPeer, msgID int) error {
			return w.SetDraft(ctx, peer, "text", ParseModePlain, msgID)
		},
		"rename a topic": func(w *Wrapper, peer InputPeer, msgID int) error {
			return w.EditForumTopic(ctx, peer, msgID, "title")
		},
		"delete a topic": func(w *Wrapper, peer InputPeer, msgID int) error {
			return w.DeleteForumTopic(ctx, peer, msgID)
		},
		"unpin a topic": func(w *Wrapper, peer InputPeer, msgID int) error {
			return w.UnpinAllMessages(ctx, peer, msgID)
		},
	}

	for kind, send := range map[string]func(*Wrapper, InputPeer, SendOpts) error{
		"text": func(w *Wrapper, peer InputPeer, opts SendOpts) error {
			_, err := w.SendMessage(ctx, peer, "text", opts)

			return err
		},
		"a file": func(w *Wrapper, peer InputPeer, opts SendOpts) error {
			_, err := w.SendFile(ctx, peer, path, "", opts)

			return err
		},
		"an album": func(w *Wrapper, peer InputPeer, opts SendOpts) error {
			_, err := w.SendAlbum(ctx, peer, []string{path}, "", opts)

			return err
		},
		"a voice message": func(w *Wrapper, peer InputPeer, opts SendOpts) error {
			_, err := w.SendVoice(ctx, peer, path, &VoiceOpts{Send: opts})

			return err
		},
		"a contact": func(w *Wrapper, peer InputPeer, opts SendOpts) error {
			_, err := w.SendContact(ctx, peer, Contact{Phone: "+15550100"}, opts)

			return err
		},
		"a checklist": func(w *Wrapper, peer InputPeer, opts SendOpts) error {
			_, err := w.SendChecklist(ctx, peer, &NewChecklist{Title: "title", Tasks: []string{"task"}}, opts)

			return err
		},
		"an inline result": func(w *Wrapper, peer InputPeer, opts SendOpts) error {
			_, err := w.SendInlineResult(ctx, peer, 1, "id", opts)

			return err
		},
	} {
		calls["reply with "+kind] = func(w *Wrapper, peer InputPeer, msgID int) error {
			return send(w, peer, SendOpts{ReplyTo: msgID})
		}
		calls["send "+kind+" into a topic"] = func(w *Wrapper, peer InputPeer, msgID int) error {
			return send(w, peer, SendOpts{TopicID: msgID})
		}
	}

	return calls
}

// Naming one chat with the ID of a message in another refuses the call after
// the one read that found out, with nothing uploaded or sent.
func TestScopedCalls_RefuseAMessageOfAnotherChat(t *testing.T) {
	for name, call := range scopedCalls(t) {
		t.Run(name, func(t *testing.T) {
			invoker := &recordingInvoker{messages: []tg.MessageClass{scopeForeign}}

			err := call(newUploadingWrapper(invoker), scopePeer, 11)
			if !errors.Is(err, ErrMessageNotInChat) {
				t.Errorf("err = %v, want ErrMessageNotInChat", err)
			}

			if !slices.Equal(invoker.requests, []string{getMessagesRequest}) {
				t.Errorf("requests = %v, want only the read", invoker.requests)
			}
		})
	}
}

// A read that failed says nothing about whose message it is, so the call
// fails with it instead of going ahead unchecked.
func TestScopedCalls_AFailedReadStopsTheCall(t *testing.T) {
	errRead := errors.New("server unavailable")

	for name, call := range scopedCalls(t) {
		t.Run(name, func(t *testing.T) {
			invoker := &recordingInvoker{readErr: errRead}

			err := call(newUploadingWrapper(invoker), scopePeer, 10)
			if !errors.Is(err, errRead) {
				t.Errorf("err = %v, want the read's error", err)
			}

			if !slices.Equal(invoker.requests, []string{getMessagesRequest}) {
				t.Errorf("requests = %v, want only the read", invoker.requests)
			}
		})
	}
}

// A message of the chat, and an ID that names no message, go on to Telegram
// after a single read.
func TestScopedCalls_PassOnEverythingElse(t *testing.T) {
	for state, msg := range map[string]tg.MessageClass{"own": scopeOwn, "no such message": &tg.MessageEmpty{ID: 10}} {
		for name, call := range scopedCalls(t) {
			t.Run(name+"/"+state, func(t *testing.T) {
				invoker := &recordingInvoker{messages: []tg.MessageClass{msg}}

				err := call(newUploadingWrapper(invoker), scopePeer, 10)
				if !errors.Is(err, errReachedTelegram) {
					t.Errorf("err = %v, want the request sent", err)
				}

				if len(invoker.requests) < 2 || invoker.requests[0] != getMessagesRequest ||
					slices.Contains(invoker.requests[1:], getMessagesRequest) {
					t.Errorf("requests = %v, want one read and then the call", invoker.requests)
				}
			})
		}
	}
}

// A channel numbers its own messages, so nothing is read first there.
func TestScopedCalls_AChannelIsNotReadFirst(t *testing.T) {
	channel := InputPeer{Type: PeerChannel, ID: 9, AccessHash: 90}

	for name, call := range scopedCalls(t) {
		t.Run(name, func(t *testing.T) {
			invoker := &recordingInvoker{messages: []tg.MessageClass{scopeForeign}}

			err := call(newUploadingWrapper(invoker), channel, 11)
			if !errors.Is(err, errReachedTelegram) || slices.Contains(invoker.requests, getMessagesRequest) {
				t.Errorf("err = %v after %v, want the call sent with no read", err, invoker.requests)
			}
		})
	}
}

// A send that names no message costs no extra request.
func TestSendMessage_WithoutAReplyIsNotReadFirst(t *testing.T) {
	invoker := &recordingInvoker{}

	_, err := newWrapperWithInvoker(invoker).SendMessage(t.Context(), scopePeer, "text", SendOpts{})
	if !errors.Is(err, errReachedTelegram) || len(invoker.requests) != 1 {
		t.Errorf("err = %v after %v, want only the send", err, invoker.requests)
	}
}

// Pressing a reply-keyboard button in a basic group replies to the message
// that carries the keyboard, which the press has already read.
func TestPressButton_ReadsTheMessageOnce(t *testing.T) {
	msg := &tg.Message{ID: 10, PeerID: &tg.PeerChat{ChatID: 5}, Message: "ours"}
	msg.SetReplyMarkup(&tg.ReplyKeyboardMarkup{
		Rows: []tg.KeyboardButtonRow{{Buttons: []tg.KeyboardButton{{Text: "Yes", Type: &tg.ButtonTypeDefault{}}}}},
	})

	invoker := &recordingInvoker{messages: []tg.MessageClass{msg}}

	_, err := newWrapperWithInvoker(invoker).PressButton(t.Context(), InputPeer{Type: PeerChat, ID: 5}, 10, 0, 0)
	if !errors.Is(err, errReachedTelegram) {
		t.Fatalf("PressButton: %v, want the press sent", err)
	}

	if !slices.Equal(invoker.requests, []string{getMessagesRequest, "*tg.MessagesSendMessageRequest"}) {
		t.Errorf("requests = %v, want one read and the send", invoker.requests)
	}
}

// pageInvoker answers a thread read or a search with a fixed page.
type pageInvoker struct {
	messages []tg.MessageClass
	requests int
}

func (inv *pageInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	inv.requests++

	switch input.(type) {
	case *tg.MessagesGetRepliesRequest, *tg.MessagesSearchRequest:
		return encodeAndDecode(&tg.MessagesMessages{Messages: inv.messages}, output)
	default:
		return errors.Wrapf(errUnexpectedRequest, "%T", input)
	}
}

func threadReads(ctx context.Context) map[string]func(*Wrapper, InputPeer) (int, error) {
	return map[string]func(*Wrapper, InputPeer) (int, error){
		"topic messages": func(w *Wrapper, peer InputPeer) (int, error) {
			msgs, _, _, err := w.GetTopicMessages(ctx, peer, 11, HistoryOpts{Limit: 10})

			return len(msgs), err
		},
		"newest page": func(w *Wrapper, peer InputPeer) (int, error) {
			page, err := w.GetNewestPage(ctx, peer, 11)

			return len(page.Messages), err
		},
		"page after a position": func(w *Wrapper, peer InputPeer) (int, error) {
			page, err := w.GetPageAfter(ctx, peer, 11, scopeOwn.ID)

			return len(page.Messages), err
		},
		"search": func(w *Wrapper, peer InputPeer) (int, error) {
			msgs, _, err := w.SearchMessages(ctx, peer, "text", SearchOpts{TopicID: 11})

			return len(msgs), err
		},
	}
}

// A thread page is judged by what came back: one message of another chat
// refuses the whole page, the chat's own messages on it included.
func TestThreadReads_RefuseAPageWithAMessageOfAnotherChat(t *testing.T) {
	for name, read := range threadReads(t.Context()) {
		t.Run(name, func(t *testing.T) {
			invoker := &pageInvoker{messages: []tg.MessageClass{scopeOwn, scopeForeign}}

			count, err := read(newWrapperWithInvoker(invoker), scopePeer)
			if !errors.Is(err, ErrMessageNotInChat) || count != 0 {
				t.Errorf("%d message(s), err = %v; want none and ErrMessageNotInChat", count, err)
			}
		})
	}
}

func TestThreadReads_ReturnTheChatsOwnPageInOneRequest(t *testing.T) {
	for name, read := range threadReads(t.Context()) {
		t.Run(name, func(t *testing.T) {
			invoker := &pageInvoker{messages: []tg.MessageClass{scopeOwn}}

			count, err := read(newWrapperWithInvoker(invoker), scopePeer)
			if err != nil || count != 1 || invoker.requests != 1 {
				t.Errorf("%d message(s) in %d request(s), err = %v; want one in one", count, invoker.requests, err)
			}
		})
	}
}

// The comments under a channel post live in the linked discussion group, so
// a channel's thread legitimately answers with another peer's messages.
func TestThreadReads_AChannelPostReturnsTheDiscussionGroupsMessages(t *testing.T) {
	channel := InputPeer{Type: PeerChannel, ID: 9, AccessHash: 90}
	comment := &tg.Message{ID: 11, PeerID: &tg.PeerChannel{ChannelID: 8}, Message: "comment"}

	for name, read := range threadReads(t.Context()) {
		t.Run(name, func(t *testing.T) {
			count, err := read(newWrapperWithInvoker(&pageInvoker{messages: []tg.MessageClass{comment}}), channel)
			if err != nil || count != 1 {
				t.Errorf("%d message(s), err = %v; want the comment", count, err)
			}
		})
	}
}
