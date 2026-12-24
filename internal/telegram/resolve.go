package telegram

import (
	"context"
	"strconv"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
)

const (
	// ChannelIDOffset is the offset used to convert channel IDs from bot-API style negative IDs.
	ChannelIDOffset int64 = 1000000000000
)

// ErrPeerNotFound is returned when peer resolution succeeded at the
// transport level but the response did not contain a peer record
// matching the requested type. Reached only from peerFromChat (unknown
// chat class) and peerFromResolved (no User/Channel record matches the
// resolved peer ID). NOT reached on the numeric-ID code path — that
// path returns a peer with AccessHash=0 and the failure surfaces later
// as MTProto PEER_ID_INVALID, which carries the @username hint via
// explainMTProtoCode in the tools layer.
var ErrPeerNotFound = errors.New("peer not found")

// ErrDialogScanLimit marks a dialog warm that hit its page cap
// (warmDialogsMaxPages per folder) before exhausting the folder. It never
// reaches a caller — a partial warm is treated as a cache miss like any
// other — but it keeps the completion stamp unlatched, and recordWarm holds
// the next scan for the throttle window.
var ErrDialogScanLimit = errors.New("dialog list is larger than the numeric-ID resolver scans")

// ErrDialogScanStalled marks a dialog warm that met a full page with no dialog
// to page from. Like ErrDialogScanLimit it never reaches a caller.
var ErrDialogScanStalled = errors.New("a full page of the dialog list has no dated dialog to continue from")

// ErrDialogCursorLost is returned for a dialog-list cursor of a peer
// alone whose chat is not pinned any more.
var ErrDialogCursorLost = errors.New(
	"offsetPeer alone continues after a pinned chat, and this chat is not pinned; " +
		"copy every cursor field of the previous page, or list again without a cursor",
)

// ErrInviteNotJoined is Resolve's answer for an invite to a chat the
// account has not joined: the link checks out, yet names no peer.
var ErrInviteNotJoined = errors.New("invite link: you must join this chat first")

// ErrEmptyPeer is Resolve's answer for an identifier with nothing left once
// its prefix and spaces are gone.
var ErrEmptyPeer = errors.New("empty peer identifier")

// Resolve resolves a string identifier to an InputPeer.
// Accepts: numeric ID, @username, bare username, t.me/username URL.
func Resolve(ctx context.Context, api *tg.Client, identifier string) (InputPeer, error) {
	identifier = canonicalPeerIdentifier(identifier)
	if identifier == "" {
		return InputPeer{}, ErrEmptyPeer
	}

	if hash := extractInviteHash(identifier); hash != "" {
		return resolveByInvite(ctx, api, hash)
	}

	numID, err := strconv.ParseInt(identifier, 10, 64)
	if err == nil {
		return resolveByID(numID), nil
	}

	return resolveByUsername(ctx, api, identifier)
}

func canonicalPeerIdentifier(identifier string) string {
	return strings.TrimSpace(normalizePeerIdentifier(strings.TrimSpace(identifier)))
}

func normalizePeerIdentifier(ident string) string {
	for _, prefix := range []string{
		"https://t.me/",
		"http://t.me/",
		"t.me/",
	} {
		if after, found := strings.CutPrefix(ident, prefix); found {
			return after
		}
	}

	return strings.TrimPrefix(ident, "@")
}

// resolveByID builds an InputPeer from a numeric (bot-API style) ID.
//
// WARNING: The returned peer has AccessHash=0. This works for basic chat
// operations (PeerChat) but may fail for users and channels that require
// a valid access hash (e.g. getting full info, sending messages to users
// not in your contacts). Prefer @username resolution when possible.
func resolveByID(numID int64) InputPeer {
	switch {
	case numID > 0:
		return InputPeer{Type: PeerUser, ID: numID}
	case numID > -ChannelIDOffset:
		return InputPeer{Type: PeerChat, ID: -numID}
	default:
		return InputPeer{Type: PeerChannel, ID: -numID - ChannelIDOffset}
	}
}

func resolveByUsername(ctx context.Context, api *tg.Client, username string) (InputPeer, error) {
	resolved, err := api.ContactsResolveUsername(ctx, &tg.ContactsResolveUsernameRequest{
		Username: username,
	})
	if err != nil {
		return InputPeer{}, errors.Wrap(err, "resolving username")
	}

	return peerFromResolved(resolved)
}

// extractInviteHash returns the invite hash from a normalized identifier,
// or empty string if it's not an invite link. Recognizes:
//   - "+hash" (from t.me/+hash)
//   - "joinchat/hash" (from t.me/joinchat/hash)
func extractInviteHash(identifier string) string {
	if after, found := strings.CutPrefix(identifier, "+"); found && after != "" {
		return after
	}

	if after, found := strings.CutPrefix(identifier, "joinchat/"); found && after != "" {
		return after
	}

	return ""
}

func resolveByInvite(ctx context.Context, api *tg.Client, hash string) (InputPeer, error) {
	result, err := api.MessagesCheckChatInvite(ctx, hash)
	if err != nil {
		return InputPeer{}, errors.Wrap(err, "checking invite link")
	}

	return peerFromInvite(result)
}

func peerFromInvite(invite tg.ChatInviteClass) (InputPeer, error) {
	already, ok := invite.(*tg.ChatInviteAlready)
	if !ok {
		return InputPeer{}, ErrInviteNotJoined
	}

	return peerFromChat(already.Chat)
}

func peerFromChat(chat tg.ChatClass) (InputPeer, error) {
	switch typed := chat.(type) {
	case *tg.Chat:
		return InputPeer{Type: PeerChat, ID: typed.ID}, nil
	case *tg.Channel:
		return peerOfChannel(typed), nil
	default:
		return InputPeer{}, ErrPeerNotFound
	}
}

func peerFromResolved(resolved *tg.ContactsResolvedPeer) (InputPeer, error) {
	switch peer := resolved.Peer.(type) {
	case *tg.PeerUser:
		for _, usr := range resolved.Users {
			if u, ok := usr.(*tg.User); ok && u.ID == peer.UserID {
				return peerOfUser(u), nil
			}
		}
	case *tg.PeerChat:
		return InputPeer{Type: PeerChat, ID: peer.ChatID}, nil
	case *tg.PeerChannel:
		for _, ch := range resolved.Chats {
			if c, ok := ch.(*tg.Channel); ok && c.ID == peer.ChannelID {
				return peerOfChannel(c), nil
			}
		}
	}

	return InputPeer{}, ErrPeerNotFound
}
