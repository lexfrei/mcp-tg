package telegram

import (
	"context"
	"iter"
	"strconv"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
)

// ErrMentionUnresolved is returned for a mention of a user whose access hash is
// not known, without which Telegram cannot tell who is meant.
var ErrMentionUnresolved = errors.New(
	"no user with this ID is in the peer cache or the account's contacts or dialogs, so the mention cannot be sent: " +
		"list the members of a chat the user is in and try again, or write the @username as text",
)

// formatText is ParseText with the access hashes its mentions need.
func (w *Wrapper) formatText(ctx context.Context, text, mode string) (string, []tg.MessageEntityClass, error) {
	plain, entities, err := ParseText(text, mode)
	if err != nil {
		return "", nil, err
	}

	for userID, mention := range mentionsByID(entities) {
		peer, err := w.ResolvePeer(ctx, strconv.FormatInt(userID, 10))
		if err != nil {
			return "", nil, err
		}

		if peer.AccessHash == 0 {
			return "", nil, errors.Wrapf(ErrMentionUnresolved, "tg://user?id=%d", userID)
		}

		mention.AccessHash = peer.AccessHash
	}

	return plain, entities, nil
}

// mentionsByID yields the users a text to send mentions by ID.
func mentionsByID(entities []tg.MessageEntityClass) iter.Seq2[int64, *tg.InputUser] {
	return func(yield func(int64, *tg.InputUser) bool) {
		for _, entity := range entities {
			mention, ok := entity.(*tg.InputMessageEntityMentionName)
			if !ok {
				continue
			}

			if user, ok := mention.UserID.(*tg.InputUser); ok && !yield(user.UserID, user) {
				return
			}
		}
	}
}
