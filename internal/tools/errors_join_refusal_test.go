package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

func TestGroupsJoin_WebViewReplyIsATelegramError(t *testing.T) {
	t.Parallel()

	mock := &mockClient{err: telegram.ErrJoinNeedsWebView}
	mock.resolvePeerFn = func(string) (telegram.InputPeer, error) { return channelPeerFor(1), nil }

	_, _, err := NewGroupsJoinHandler(mock)(context.Background(), nil, GroupsJoinParams{Peer: "@grp"})
	if !errors.Is(err, ErrTelegram) || errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "not joined") {
		t.Errorf("err = %v", err)
	}
}
