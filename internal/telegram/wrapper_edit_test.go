package telegram

import (
	"context"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// refusingInvoker answers every query with one RPC error, except the read an
// edit makes first, which finds no message of another chat.
type refusingInvoker struct {
	err error
}

func (r refusingInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	if _, isRead := input.(*tg.MessagesGetMessagesRequest); isRead {
		return encodeAndDecode(&tg.MessagesMessages{}, output)
	}

	return r.err
}

// MESSAGE_NOT_MODIFIED says the stored message already equals what was
// submitted, entities included, so the submitted set is what it carries. Custom
// emoji are left out: Telegram drops one it will not apply without an error, and
// this answer does not say whether it did.
func TestEditMessage_NotModifiedReportsTheSubmittedEntities(t *testing.T) {
	t.Parallel()

	wrap := NewWrapper(tg.NewClient(refusingInvoker{err: tgerr.New(400, "MESSAGE_NOT_MODIFIED")}))
	peer := InputPeer{Type: PeerUser, ID: 1, AccessHash: 2}

	msg, err := wrap.EditMessage(context.Background(), peer, 42, "**bold** ![\U0001F916](tg://emoji?id=5)", ParseModeCommonMark, true)
	if err != nil {
		t.Fatalf("EditMessage: %v, want success", err)
	}

	if msg == nil || msg.ID != 42 {
		t.Fatalf("msg = %+v, want ID 42", msg)
	}

	if len(msg.Entities) != 1 || msg.Entities[0].Type != EntityTypeBold {
		t.Errorf("entities = %+v, want the submitted bold span alone", msg.Entities)
	}
}

func TestEditMessage_OtherRefusalStillFails(t *testing.T) {
	t.Parallel()

	wrap := NewWrapper(tg.NewClient(refusingInvoker{err: tgerr.New(400, "MESSAGE_ID_INVALID")}))
	peer := InputPeer{Type: PeerUser, ID: 1, AccessHash: 2}

	_, err := wrap.EditMessage(context.Background(), peer, 42, "text", ParseModePlain, true)
	if !tgerr.Is(err, "MESSAGE_ID_INVALID") {
		t.Fatalf("err = %v, want MESSAGE_ID_INVALID", err)
	}
}

type editCaptureInvoker struct {
	req *tg.MessagesEditMessageRequest
}

func (e *editCaptureInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	if _, isRead := input.(*tg.MessagesGetMessagesRequest); isRead {
		return encodeAndDecode(&tg.MessagesMessages{}, output)
	}

	req, ok := input.(*tg.MessagesEditMessageRequest)
	if !ok {
		return errUnexpectedRequest
	}

	e.req = req

	return encodeResp(&tg.Updates{}, output)
}

func TestEditMessage_SendsNoWebpage(t *testing.T) {
	t.Parallel()

	for _, want := range []bool{true, false} {
		inv := &editCaptureInvoker{}
		wrap := NewWrapper(tg.NewClient(inv))
		peer := InputPeer{Type: PeerUser, ID: 1, AccessHash: 2}

		_, err := wrap.EditMessage(context.Background(), peer, 42, "see https://example.com", ParseModePlain, want)
		if err != nil {
			t.Fatalf("EditMessage: %v", err)
		}

		if inv.req == nil {
			t.Fatal("messages.editMessage was never invoked")
		}

		if inv.req.NoWebpage != want {
			t.Errorf("no_webpage = %v, want %v", inv.req.NoWebpage, want)
		}
	}
}
