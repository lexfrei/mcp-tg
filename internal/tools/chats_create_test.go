package tools

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

func TestChatsCreate_RefusesUsersForAChannelBeforeAnyRequest(t *testing.T) {
	t.Parallel()

	mock := &mockClient{err: errors.New("no request expected")}
	isChannel := true

	_, _, err := NewChatsCreateHandler(mock)(context.Background(), nil,
		ChatsCreateParams{Title: "T", IsChannel: &isChannel, UserPeers: []string{"@a"}})
	if !errors.Is(err, ErrChannelWithUsers) || !errors.Is(err, ErrValidation) {
		t.Errorf("err = %v, want a validation ErrChannelWithUsers", err)
	}
}

func TestChatsCreate_NamesTheMissingInvitees(t *testing.T) {
	t.Parallel()

	mock := &mockClient{
		peer:            telegram.InputPeer{Type: telegram.PeerUser, ID: 20},
		info:            &telegram.PeerInfo{Title: "T"},
		missingInvitees: []int64{20},
	}

	_, result, err := NewChatsCreateHandler(mock)(context.Background(), nil,
		ChatsCreateParams{Title: "T", UserPeers: []string{"@a"}})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}

	if !slices.Equal(result.MissingInvitees, []string{"@a"}) {
		t.Errorf("missingInvitees = %v, want [@a]", result.MissingInvitees)
	}

	if !strings.Contains(result.Output, "0 invited user(s)") || !strings.Contains(result.Output, "@a") {
		t.Errorf("output = %q", result.Output)
	}
}

func TestChatsCreate_CountsAUserNamedTwiceOnce(t *testing.T) {
	t.Parallel()

	mock := &mockClient{
		peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 20},
		info: &telegram.PeerInfo{Title: "T"},
	}

	for missing, want := range map[int]string{0: "1 invited user(s)", 1: "0 invited user(s)"} {
		mock.missingInvitees = []int64{20}[:missing]

		_, result, err := NewChatsCreateHandler(mock)(context.Background(), nil,
			ChatsCreateParams{Title: "T", UserPeers: []string{"@a", "20"}})
		if err != nil || !strings.Contains(result.Output, want) {
			t.Errorf("output = %q, err = %v, want %q", result.Output, err, want)
		}
	}
}
