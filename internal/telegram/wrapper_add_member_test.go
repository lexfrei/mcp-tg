package telegram

import (
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

func TestAddGroupMember_ADroppedInviteeIsNotAnAdd(t *testing.T) {
	basic := InputPeer{Type: PeerChat, ID: 30}

	for name, group := range map[string]InputPeer{"channel": adminGroup, "basic group": basic} {
		for _, dropped := range []bool{false, true} {
			invoker := &scriptedInvoker{reply: func(int, bin.Encoder) (bin.Encoder, error) {
				reply := &tg.MessagesInvitedUsers{Updates: &tg.Updates{}}
				if dropped {
					reply.MissingInvitees = []tg.MissingInvitee{{UserID: adminMember.ID}}
				}

				return reply, nil
			}}

			err := newWrapperWithInvoker(invoker).AddGroupMember(t.Context(), group, adminMember)
			if errors.Is(err, ErrNotInvited) != dropped || (!dropped && err != nil) {
				t.Errorf("%s, dropped %v: err = %v", name, dropped, err)
			}
		}
	}
}
