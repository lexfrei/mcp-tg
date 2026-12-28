package telegram

import (
	"context"
	"testing"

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
