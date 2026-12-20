package telegram

import (
	"context"
	"fmt"
	"strconv"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

// participantsInvoker answers channels.getParticipants and refuses every
// other request, so a later lookup that misses the cache cannot be answered.
type participantsInvoker struct {
	reply *tg.ChannelsChannelParticipants
	other []string
}

func (p *participantsInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	if _, ok := input.(*tg.ChannelsGetParticipantsRequest); ok {
		return encodeAndDecode(p.reply, output)
	}

	p.other = append(p.other, fmt.Sprintf("%T", input))

	return errors.Wrapf(errUnexpectedRequest, "%T", input)
}

// A member without a username can be addressed only by numeric ID. The
// listing carries its access hash; dropping it sent the lookup to the dialog
// warm, which never finds a user the account has no dialog with.
func TestMemberListings_CacheTheAccessHashesTheyCarry(t *testing.T) {
	const (
		strangerID   = 280424054
		strangerHash = 777
		channelID    = 5005
		channelHash  = 55
	)

	listings := map[string]func(*Wrapper) error{
		"GetGroupMembers": func(w *Wrapper) error {
			_, err := w.GetGroupMembers(t.Context(), adminGroup, "", 10)

			return err
		},
		"GetChatAdmins": func(w *Wrapper) error {
			_, err := w.GetChatAdmins(t.Context(), adminGroup)

			return err
		},
	}

	for name, list := range listings {
		invoker := &participantsInvoker{reply: &tg.ChannelsChannelParticipants{
			Users: []tg.UserClass{&tg.User{ID: strangerID, AccessHash: strangerHash, FirstName: "No Username"}},
			Chats: []tg.ChatClass{&tg.Channel{ID: channelID, AccessHash: channelHash, Photo: &tg.ChatPhotoEmpty{}}},
		}}
		wrap := newWrapperWithInvoker(invoker)

		err := list(wrap)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		user, err := wrap.ResolvePeer(t.Context(), strconv.Itoa(strangerID))
		if err != nil || user.AccessHash != strangerHash {
			t.Errorf("%s: user resolved to %+v (err %v), want access hash %d from the listing",
				name, user, err, strangerHash)
		}

		if cached, ok := wrap.cache.Lookup(PeerChannel, channelID); !ok || cached.AccessHash != channelHash {
			t.Errorf("%s: channel in the listing cached as %+v (%v), want access hash %d", name, cached, ok, channelHash)
		}

		if len(invoker.other) != 0 {
			t.Errorf("%s: the lookup sent %v, want it answered from the cache", name, invoker.other)
		}
	}
}
