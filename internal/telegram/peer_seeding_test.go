package telegram

import (
	"context"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

// Every read whose reply names users or chats leaves them addressable by ID.
func TestReads_CacheThePeersOfTheirReply(t *testing.T) {
	const fullID, bareID = int64(7001), int64(7002)

	full := userWithHash(fullID, fullHash)
	bare := userWithHash(bareID, minOnlyHash)
	bare.SetMin(true)

	users := []tg.UserClass{full, bare}
	chats := []tg.ChatClass{channelWithHash(fullID, fullHash, "Full")}
	chat := InputPeer{Type: PeerChannel, ID: 1, AccessHash: 1}
	history := &tg.MessagesMessages{Users: users, Chats: chats}

	for name, tc := range map[string]struct {
		reply bin.Encoder
		read  func(context.Context, *Wrapper) error
		typ   PeerType
	}{
		"history": {history, func(ctx context.Context, w *Wrapper) error {
			_, _, _, err := w.GetHistory(ctx, chat, HistoryOpts{Limit: 10})

			return err
		}, PeerUser},
		"thread": {history, func(ctx context.Context, w *Wrapper) error {
			_, _, _, err := w.GetTopicMessages(ctx, chat, 5, HistoryOpts{Limit: 10})

			return err
		}, PeerUser},
		"newest page": {history, func(ctx context.Context, w *Wrapper) error {
			_, err := w.GetNewestPage(ctx, chat, 0)

			return err
		}, PeerUser},
		"forward page": {history, func(ctx context.Context, w *Wrapper) error {
			_, err := w.GetPageAfter(ctx, chat, 0, 10)

			return err
		}, PeerUser},
		"by ID": {history, func(ctx context.Context, w *Wrapper) error {
			_, err := w.GetMessages(ctx, chat, []int{1})

			return err
		}, PeerUser},
		"one raw message": {history, func(ctx context.Context, w *Wrapper) error {
			// The reply holds no message, which is what this read reports.
			_, _ = w.getAnyMessage(ctx, chat, 1)

			return nil
		}, PeerUser},
		"search": {history, func(ctx context.Context, w *Wrapper) error {
			_, _, err := w.SearchMessages(ctx, chat, "x", SearchOpts{})

			return err
		}, PeerUser},
		"scheduled": {history, func(ctx context.Context, w *Wrapper) error {
			_, err := w.GetScheduledMessages(ctx, chat)

			return err
		}, PeerUser},
		"reactions": {&tg.MessagesMessageReactionsList{Users: users, Chats: chats}, func(ctx context.Context, w *Wrapper) error {
			_, err := w.GetReactions(ctx, chat, 1, 10)

			return err
		}, PeerUser},
		"admin log": {&tg.ChannelsAdminLogResults{Users: users, Chats: chats}, func(ctx context.Context, w *Wrapper) error {
			_, err := w.GetAdminLog(ctx, chat, AdminLogOpts{})

			return err
		}, PeerUser},
		"blocked": {&tg.ContactsBlocked{Users: users, Chats: chats}, func(ctx context.Context, w *Wrapper) error {
			_, err := w.GetBlockedContacts(ctx, 0, 10)

			return err
		}, PeerUser},
		"topics": {&tg.MessagesForumTopics{Users: users, Chats: chats}, func(ctx context.Context, w *Wrapper) error {
			_, err := w.GetForumTopics(ctx, chat, TopicOpts{})

			return err
		}, PeerUser},
		"drafts": {&tg.Updates{Users: users, Chats: chats}, func(ctx context.Context, w *Wrapper) error {
			_, err := w.GetAllDrafts(ctx)

			return err
		}, PeerUser},
		"common chats": {&tg.MessagesChats{Chats: chats}, func(ctx context.Context, w *Wrapper) error {
			_, err := w.GetCommonChats(ctx, InputPeer{Type: PeerUser, ID: 1, AccessHash: 1})

			return err
		}, PeerChannel},
	} {
		t.Run(name, func(t *testing.T) {
			wrap := newWrapperWithInvoker(replyInvoker{tc.reply})

			err := tc.read(t.Context(), wrap)
			if err != nil {
				t.Fatalf("read: %v", err)
			}

			if cached, _ := wrap.cache.Lookup(tc.typ, fullID); cached.AccessHash != fullHash {
				t.Errorf("full peer: cached %+v, want hash %x", cached, fullHash)
			}

			if cached, hit := wrap.cache.Lookup(PeerUser, bareID); hit {
				t.Errorf("min user cached as %+v", cached)
			}
		})
	}
}

// updatePeers dispatches one update the way gotd hands it over.
func updatePeers(t *testing.T, cache *PeerCache, updates tg.UpdatesClass) {
	t.Helper()

	dispatcher := tg.NewUpdateDispatcher()
	dispatcher.OnBefore(cache.HandleUpdate)

	err := dispatcher.Handle(t.Context(), updates)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
}

func messageFrom(users ...tg.UserClass) *tg.Updates {
	return &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdateNewMessage{Message: &tg.Message{ID: 1, PeerID: &tg.PeerUser{UserID: 7001}}}},
		Users:   users,
		Chats:   []tg.ChatClass{channelWithHash(7003, fullHash, "Full")},
	}
}

// Somebody who has just written is addressable by ID without any request.
func TestPeerCache_LearnsFromUpdates(t *testing.T) {
	wrap := newWrapperWithInvoker(refusingInvoker{err: errUnexpectedRequest})
	updatePeers(t, wrap.cache, messageFrom(userWithHash(7001, fullHash)))

	for identifier, typ := range map[string]PeerType{"7001": PeerUser, "-1000000007003": PeerChannel} {
		peer, err := wrap.ResolvePeer(t.Context(), identifier)
		if err != nil || peer.Type != typ || peer.AccessHash != fullHash {
			t.Errorf("ResolvePeer(%s) = %+v, %v; want hash %x", identifier, peer, err, fullHash)
		}
	}
}

func TestPeerCache_UpdatesKeepMinHashesOut(t *testing.T) {
	cache := NewPeerCache()
	updatePeers(t, cache, messageFrom(minUser()))

	if cached, hit := cache.Lookup(PeerUser, minPeerID); hit {
		t.Errorf("cached %+v from a min user", cached)
	}

	updatePeers(t, cache, messageFrom(userWithHash(minPeerID, fullHash)))
	updatePeers(t, cache, messageFrom(minUser()))
	updatePeers(t, cache, &tg.UpdateShort{Update: &tg.UpdateNewMessage{Message: &tg.Message{ID: 1}}})

	if cached, _ := cache.Lookup(PeerUser, minPeerID); cached.AccessHash != fullHash {
		t.Errorf("AccessHash = %x, want the full one kept", cached.AccessHash)
	}
}

// What the update stream teaches the cache widens nothing for an allowlist.
func TestPeerAllowlist_RefusesAUserSeenInAnUpdate(t *testing.T) {
	wrap := newWrapperWithInvoker(refusingInvoker{err: errUnexpectedRequest})
	updatePeers(t, wrap.cache, messageFrom(userWithHash(7001, fullHash), userWithHash(7002, fullHash)))

	list := NewPeerAllowlist(wrap, []string{"7002"})

	_, err := list.ResolvePeer(t.Context(), "7001")
	if !errors.Is(err, ErrPeerNotAllowed) {
		t.Errorf("unlisted user: err = %v, want ErrPeerNotAllowed", err)
	}

	peer, err := list.ResolvePeer(t.Context(), "7002")
	if err != nil || peer.AccessHash != fullHash {
		t.Errorf("listed user = %+v, %v; want hash %x", peer, err, fullHash)
	}
}
