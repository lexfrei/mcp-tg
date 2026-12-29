package main

import (
	"testing"

	"github.com/gotd/td/tg"

	tgclient "github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

// The cache learns from an update no handler takes, and does not stand in the
// way of the handlers.
func TestNewUpdateDispatcher_FeedsThePeerCache(t *testing.T) {
	const userID, hash = int64(7001), int64(77)

	peers, subscriptions := tgclient.NewPeerCache(), tgclient.NewSubscriptionBroker()
	listener := subscriptions.Listen(tgclient.InputPeer{Type: tgclient.PeerUser, ID: userID})

	defer listener.Stop()

	user := &tg.User{ID: userID}
	user.SetAccessHash(hash)

	dispatcher := newUpdateDispatcher(tgclient.NewTranscriptionBroker(), subscriptions, peers)

	err := dispatcher.Handle(t.Context(), &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateUserName{UserID: userID}},
		Users:   []tg.UserClass{user},
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}

	if cached, _ := peers.Lookup(tgclient.PeerUser, userID); cached.AccessHash != hash {
		t.Errorf("cached = %+v, want hash %d", cached, hash)
	}

	message := &tg.Message{ID: 1, PeerID: &tg.PeerUser{UserID: userID}}

	err = dispatcher.Handle(t.Context(), &tg.Updates{Updates: []tg.UpdateClass{&tg.UpdateNewMessage{Message: message}}})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}

	select {
	case <-listener.Signal:
	default:
		t.Error("the new message did not reach the subscription broker")
	}
}
