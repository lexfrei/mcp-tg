package telegram

import (
	"context"

	"github.com/cockroachdb/errors"
)

// checkMentions refuses a text that mentions a user by ID who is not on the
// list: the wrapped client resolves that ID itself, not through ResolvePeer. A
// text that does not parse passes, for that client to refuse.
func (list *PeerAllowlist) checkMentions(ctx context.Context, text, mode string) error {
	_, entities, err := ParseText(text, mode)
	if err != nil {
		return nil
	}

	for userID := range mentionsByID(entities) {
		allowed, err := list.Allows(ctx, InputPeer{Type: PeerUser, ID: userID})
		if err != nil {
			return err
		}

		if !allowed {
			return errors.Wrapf(ErrPeerNotAllowed, "mention of user %d", userID)
		}
	}

	return nil
}

// SendMessage refuses a mention of a user who is not on the list.
func (list *PeerAllowlist) SendMessage(ctx context.Context, peer InputPeer, text string, opts SendOpts) (*Message, error) {
	err := list.checkMentions(ctx, text, opts.ParseMode)
	if err != nil {
		return nil, err
	}

	//nolint:wrapcheck // The answer is the wrapped client's own.
	return list.Client.SendMessage(ctx, peer, text, opts)
}

// EditMessage refuses a mention of a user who is not on the list.
func (list *PeerAllowlist) EditMessage(
	ctx context.Context, peer InputPeer, msgID int, text string, parseMode string, noWebpage bool,
) (*Message, error) {
	err := list.checkMentions(ctx, text, parseMode)
	if err != nil {
		return nil, err
	}

	//nolint:wrapcheck // The answer is the wrapped client's own.
	return list.Client.EditMessage(ctx, peer, msgID, text, parseMode, noWebpage)
}

// SendFile refuses a mention of a user who is not on the list.
func (list *PeerAllowlist) SendFile(ctx context.Context, peer InputPeer, path, caption string, opts SendOpts) (*Message, error) {
	err := list.checkMentions(ctx, caption, opts.ParseMode)
	if err != nil {
		return nil, err
	}

	//nolint:wrapcheck // The answer is the wrapped client's own.
	return list.Client.SendFile(ctx, peer, path, caption, opts)
}

// SendAlbum refuses a mention of a user who is not on the list.
func (list *PeerAllowlist) SendAlbum(
	ctx context.Context, peer InputPeer, paths []string, caption string, opts SendOpts,
) ([]Message, error) {
	err := list.checkMentions(ctx, caption, opts.ParseMode)
	if err != nil {
		return nil, err
	}

	//nolint:wrapcheck // The answer is the wrapped client's own.
	return list.Client.SendAlbum(ctx, peer, paths, caption, opts)
}

// SetDraft refuses a mention of a user who is not on the list.
func (list *PeerAllowlist) SetDraft(ctx context.Context, peer InputPeer, text, parseMode string, replyTo int) error {
	err := list.checkMentions(ctx, text, parseMode)
	if err != nil {
		return err
	}

	//nolint:wrapcheck // The answer is the wrapped client's own.
	return list.Client.SetDraft(ctx, peer, text, parseMode, replyTo)
}
