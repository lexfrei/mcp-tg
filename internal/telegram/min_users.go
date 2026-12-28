package telegram

import (
	"context"
	"maps"
	"strconv"
	"sync"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
)

// maxMinUsers bounds minUsers.
const maxMinUsers = 10000

// minUsers remembers a message for each user Telegram described only in part,
// without an access hash to address them by. It takes such a user as
// inputUserFromMessage, by the message they were seen in.
type minUsers struct {
	mut  sync.Mutex
	seen map[int64]seenIn
}

type seenIn struct {
	chat  InputPeer
	msgID int
}

// add keeps users. When they do not fit, the ones from before are dropped.
func (users *minUsers) add(batch map[int64]seenIn) {
	users.mut.Lock()
	defer users.mut.Unlock()

	if users.seen == nil || len(users.seen)+len(batch) > maxMinUsers {
		users.seen = make(map[int64]seenIn, len(batch))
	}

	maps.Copy(users.seen, batch)
}

func (users *minUsers) get(userID int64) (seenIn, bool) {
	users.mut.Lock()
	defer users.mut.Unlock()

	place, found := users.seen[userID]

	return place, found
}

func (users *minUsers) drop(userID int64) {
	users.mut.Lock()
	defer users.mut.Unlock()

	delete(users.seen, userID)
}

// cacheChatReply is cacheReply for messages of a chat the caller named, whose
// message IDs are the chat's own. It remembers the min users among them too.
func (w *Wrapper) cacheChatReply(chat InputPeer, result tg.MessagesMessagesClass) {
	w.cacheReply(result)

	reply, ok := result.AsModified()
	if !ok {
		return
	}

	partial := minUserIDs(reply.GetUsers())
	places := make(map[int64]seenIn, len(partial))

	for _, entry := range reply.GetMessages() {
		msg, notEmpty := entry.AsNotEmpty()
		if !notEmpty || !isPeer(extractPeerID(msg.GetPeerID()), chat) {
			continue
		}

		for _, userID := range usersNamedBy(msg) {
			if partial[userID] {
				places[userID] = seenIn{chat: chat, msgID: msg.GetID()}
			}
		}
	}

	w.minUsers.add(places)
}

func minUserIDs(users []tg.UserClass) map[int64]bool {
	ids := make(map[int64]bool)

	for _, entry := range users {
		if user, ok := entry.(*tg.User); ok && user.Min {
			ids[user.ID] = true
		}
	}

	return ids
}

// usersNamedBy returns the sender of msg and the author it was forwarded from,
// as far as they are users.
func usersNamedBy(msg tg.NotEmptyMessage) []int64 {
	var ids []int64

	if from, ok := msg.GetFromID(); ok {
		if user, isUser := from.(*tg.PeerUser); isUser {
			ids = append(ids, user.UserID)
		}
	}

	plain, ok := msg.(*tg.Message)
	if !ok {
		return ids
	}

	header, _ := plain.GetFwdFrom()
	if from, hasFrom := header.GetFromID(); hasFrom {
		if user, isUser := from.(*tg.PeerUser); isUser {
			ids = append(ids, user.UserID)
		}
	}

	return ids
}

// fetchMinUser asks for a remembered min user by their message and caches the
// access hash if a full user comes back. A refusal or a partial user will not
// change for the same message, so it is not asked about again until the chat is
// read again. After any other failure the next lookup asks.
func (w *Wrapper) fetchMinUser(ctx context.Context, userID int64) error {
	if _, remembered := w.minUsers.get(userID); !remembered {
		return nil
	}

	return w.shared(ctx, "user:"+strconv.FormatInt(userID, 10), func(ctx context.Context) error {
		place, remembered := w.minUsers.get(userID)
		if !remembered {
			return nil
		}

		countRequest(ctx)

		users, err := w.api.UsersGetUsers(ctx, []tg.InputUserClass{&tg.InputUserFromMessage{
			Peer: InputPeerToTG(place.chat), MsgID: place.msgID, UserID: userID,
		}})
		if err != nil && !entryRefused(err) {
			return errors.Wrap(err, "asking for a user by their message")
		}

		w.cacheFound(users)
		w.minUsers.drop(userID)

		return nil
	})
}
