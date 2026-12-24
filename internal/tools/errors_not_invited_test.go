package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

func TestGroupsMembersAdd_LeftOutUserIsATelegramError(t *testing.T) {
	t.Parallel()

	mock := &mockClient{err: errors.Wrap(telegram.ErrNotInvited, "adding channel member")}
	mock.resolvePeerFn = func(string) (telegram.InputPeer, error) { return channelPeerFor(1), nil }

	_, _, err := NewGroupsMembersAddHandler(mock)(context.Background(), nil,
		GroupsMembersAddParams{Group: "@grp", User: "@usr"})
	if !errors.Is(err, ErrTelegram) || errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "not added") {
		t.Errorf("err = %v", err)
	}
}
