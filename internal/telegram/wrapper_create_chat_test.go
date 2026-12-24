package telegram

import (
	"context"
	"slices"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

// scriptedInvoker answers every request through reply.
type scriptedInvoker struct {
	calls int
	reply func(call int, input bin.Encoder) (bin.Encoder, error)
}

func (s *scriptedInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	s.calls++

	resp, err := s.reply(s.calls, input)
	if err != nil {
		return err
	}

	return encodeAndDecode(resp, output)
}

func TestCreateChat_ReportsTheMissingInvitees(t *testing.T) {
	invoker := &scriptedInvoker{reply: func(int, bin.Encoder) (bin.Encoder, error) {
		return &tg.MessagesInvitedUsers{
			Updates:         &tg.Updates{Chats: []tg.ChatClass{&tg.Chat{ID: 7, Title: "T", Photo: &tg.ChatPhotoEmpty{}}}},
			MissingInvitees: []tg.MissingInvitee{{UserID: 20}},
		}, nil
	}}

	info, missing, err := newWrapperWithInvoker(invoker).CreateChat(t.Context(), "T", []InputPeer{adminMember}, false)
	if err != nil || info == nil {
		t.Fatalf("CreateChat = %v, %v", info, err)
	}

	if !slices.Equal(missing, []int64{20}) {
		t.Errorf("missing = %v, want [20]", missing)
	}
}
