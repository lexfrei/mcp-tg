package telegram

import (
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

func TestJoinGroup_AWebViewReplyIsNotAJoin(t *testing.T) {
	invoker := &scriptedInvoker{reply: func(int, bin.Encoder) (bin.Encoder, error) {
		return &tg.MessagesChatInviteJoinResultWebView{}, nil
	}}

	err := newWrapperWithInvoker(invoker).JoinGroup(t.Context(), adminGroup)
	if !errors.Is(err, ErrJoinNeedsWebView) {
		t.Errorf("err = %v, want ErrJoinNeedsWebView", err)
	}
}
