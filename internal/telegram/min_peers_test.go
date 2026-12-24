package telegram

import (
	"context"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

const (
	minPeerID   = int64(4242)
	fullHash    = int64(0x5151ABCD)
	minOnlyHash = int64(0x0BAD)
)

func minUser() *tg.User {
	usr := userWithHash(minPeerID, minOnlyHash)
	usr.SetMin(true)

	return usr
}

func minChannel() *tg.Channel {
	channel := channelWithHash(minPeerID, minOnlyHash, "Min")
	channel.SetMin(true)

	return channel
}

// replyInvoker answers every request with one canned reply.
type replyInvoker struct{ reply bin.Encoder }

func (r replyInvoker) Invoke(_ context.Context, _ bin.Encoder, output bin.Decoder) error {
	return encodeAndDecode(r.reply, output)
}

// A min hash works for downloading a profile photo and nothing else, so no
// reply may put one in the cache or replace a full hash with it.
func TestPeerCache_KeepsMinHashesOut(t *testing.T) {
	chats, users := []tg.ChatClass{minChannel()}, []tg.UserClass{minUser()}
	dialogs := &tg.MessagesDialogs{
		Dialogs: []tg.DialogClass{
			&tg.Dialog{Peer: &tg.PeerUser{UserID: minPeerID}, TopMessage: 1},
			&tg.Dialog{Peer: &tg.PeerChannel{ChannelID: minPeerID}, TopMessage: 1},
		},
		Chats: chats,
		Users: users,
	}

	for name, seed := range map[string]func(*testing.T, *Wrapper){
		"reply peers": func(_ *testing.T, w *Wrapper) { w.cachePeersOf(chats, users) },
		"dialogs":     func(_ *testing.T, w *Wrapper) { w.cacheDialogPeers(extractDialogs(dialogs)) },
		"search": func(t *testing.T, w *Wrapper) {
			t.Helper()

			w.api = tg.NewClient(replyInvoker{&tg.ContactsFound{Chats: chats, Users: users}})

			_, err := w.SearchDialogs(t.Context(), "min")
			if err != nil {
				t.Fatalf("SearchDialogs: %v", err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, typ := range []PeerType{PeerUser, PeerChannel} {
				wrap := newWrapperWithInvoker(nil)
				seed(t, wrap)

				if cached, hit := wrap.cache.Lookup(typ, minPeerID); hit {
					t.Errorf("type %v: cached %+v from a min object", typ, cached)
				}

				wrap.cache.Store(InputPeer{Type: typ, ID: minPeerID, AccessHash: fullHash})
				seed(t, wrap)

				if cached, _ := wrap.cache.Lookup(typ, minPeerID); cached.AccessHash != fullHash {
					t.Errorf("type %v: a min object replaced the full hash with %x", typ, cached.AccessHash)
				}
			}
		})
	}
}

func TestResolvePeer_MinReplyUsesTheCachedFullHash(t *testing.T) {
	for name, tc := range map[string]struct {
		identifier string
		typ        PeerType
		reply      bin.Encoder
	}{
		"username of a user": {"@min", PeerUser, &tg.ContactsResolvedPeer{
			Peer: &tg.PeerUser{UserID: minPeerID}, Users: []tg.UserClass{minUser()},
		}},
		"username of a channel": {"@min", PeerChannel, &tg.ContactsResolvedPeer{
			Peer: &tg.PeerChannel{ChannelID: minPeerID}, Chats: []tg.ChatClass{minChannel()},
		}},
		"invite": {"t.me/+hash", PeerChannel, &tg.ChatInviteBox{ChatInvite: &tg.ChatInviteAlready{Chat: minChannel()}}},
	} {
		t.Run(name, func(t *testing.T) {
			wrap := newWrapperWithInvoker(replyInvoker{tc.reply})
			wrap.cache.Store(InputPeer{Type: tc.typ, ID: minPeerID, AccessHash: fullHash})

			peer, err := wrap.ResolvePeer(t.Context(), tc.identifier)
			if err != nil || peer.AccessHash != fullHash {
				t.Errorf("ResolvePeer = %+v, %v; want the full hash %x", peer, err, fullHash)
			}
		})
	}
}

// Telegram's rule for the user constructor: a min user whose phone field is
// present and empty carries a hash that is not a min one.
func TestPeerOfUser_MinWithAnEmptyPhoneKeepsItsHash(t *testing.T) {
	usr := minUser()
	usr.SetPhone("")

	if got := peerOfUser(usr).AccessHash; got != minOnlyHash {
		t.Errorf("AccessHash = %x, want %x", got, minOnlyHash)
	}

	usr.SetPhone("15550100")

	if got := peerOfUser(usr).AccessHash; got != 0 {
		t.Errorf("AccessHash = %x with a phone set, want none", got)
	}
}
