package telegram

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// folderLinkTimeout bounds the folder-link writes that get no request
// deadline because gotd would resend them (safeToResend). They hold folderMu,
// so one that is never answered would block the folder writes that take it.
// It is longer than the two FLOOD_WAIT sleeps the retry middleware may add.
const folderLinkTimeout = 2 * time.Minute

var (
	// ErrFolderLinkInvalid is returned for text that is not a folder link.
	ErrFolderLinkInvalid = errors.New(
		"not a folder link; pass t.me/addlist/<slug>, tg://addlist?slug=<slug> or the slug")

	// ErrFolderLinkBasicGroup is returned when a link is asked to share a
	// basic group.
	ErrFolderLinkBasicGroup = errors.New(
		"a folder link cannot share a basic group as it is: Telegram would convert it to a supergroup, " +
			"which cannot be undone; upgrade the group first if that is what you want")

	// ErrFolderLinkUser is returned when a link is asked to share a private chat.
	ErrFolderLinkUser = errors.New("a folder link shares only groups and channels, not a chat with a user or a bot")

	// ErrFolderLinkNotFound is returned for a link the folder does not have.
	ErrFolderLinkNotFound = errors.New(
		"this link is not among the folder's links: it is mistyped, belongs to another folder or is already revoked")

	// ErrFolderLinkNotRevoked is returned when Telegram answers a revoke
	// with false.
	ErrFolderLinkNotRevoked = errors.New("telegram did not confirm the revoke; list the folder's links to see whether it still works")

	// ErrFolderNotShared is returned when leaving is asked of a folder that
	// is not a shared one.
	ErrFolderNotShared = errors.New("this folder is not a shared one, so there is nothing to leave; delete it instead")

	// ErrChatNotInFolder is returned when leaving a folder names a chat it
	// does not hold.
	ErrChatNotInFolder = errors.New("the folder does not hold this chat")
)

// FolderLink is an invite link of a chat folder.
type FolderLink struct {
	Link  string
	Title string
	Peers []InputPeer
}

// FolderLinkChat is a chat a folder link shares. Accessible is false for one
// Telegram reports as closed to this account, or does not describe at all.
type FolderLinkChat struct {
	Peer       InputPeer
	Title      string
	Username   string
	Accessible bool
}

// FolderInvite is what a folder link leads to. FolderID is 0 until the
// account has joined it; then Missing holds the chats not taken yet.
type FolderInvite struct {
	FolderID int
	Title    string
	Missing  []FolderLinkChat
	Already  []FolderLinkChat
}

// folderLinkPath is what a folder link starts with, in either scheme.
const folderLinkPath = "addlist"

var folderSlugPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// folderLinkSlug returns the slug of a folder link in any spelling Telegram
// documents, or of a bare slug.
func folderLinkSlug(link string) (string, error) {
	link = strings.TrimSpace(link)
	if folderSlugPattern.MatchString(link) {
		return link, nil
	}

	raw := link
	if !strings.Contains(raw, ":") {
		raw = "https://" + raw
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return "", errors.Wrapf(ErrFolderLinkInvalid, "%q", link)
	}

	slug := ""

	switch parsed.Scheme {
	case schemeTG:
		if parsed.Host == folderLinkPath || parsed.Opaque == folderLinkPath {
			slug = parsed.Query().Get("slug")
		}
	case schemeHTTP, schemeHTTPS:
		if slices.Contains([]string{"t.me", "telegram.me", "telegram.dog"}, strings.ToLower(parsed.Host)) {
			after, _ := strings.CutPrefix(parsed.Path, "/"+folderLinkPath+"/")
			slug = strings.TrimSuffix(after, "/")
		}
	}

	if !folderSlugPattern.MatchString(slug) {
		return "", errors.Wrapf(ErrFolderLinkInvalid, "%q", link)
	}

	return slug, nil
}

// shareablePeers converts the chats a link is to share, refusing the kinds it
// cannot hold.
func shareablePeers(peers []InputPeer) ([]tg.InputPeerClass, error) {
	for _, peer := range peers {
		switch peer.Type {
		case PeerChat:
			return nil, errors.Wrapf(ErrFolderLinkBasicGroup, "chat %d", botAPIID(peer))
		case PeerUser:
			return nil, errors.Wrapf(ErrFolderLinkUser, "chat %d", botAPIID(peer))
		case PeerChannel:
		}
	}

	return inputPeersToTG(peers), nil
}

// botAPIID returns the numeric ID a peer argument takes.
func botAPIID(peer InputPeer) int64 {
	switch peer.Type {
	case PeerChat:
		return -peer.ID
	case PeerChannel:
		return -ChannelIDOffset - peer.ID
	case PeerUser:
	}

	return peer.ID
}

func inputPeersToTG(peers []InputPeer) []tg.InputPeerClass {
	converted := make([]tg.InputPeerClass, len(peers))
	for idx, peer := range peers {
		converted[idx] = InputPeerToTG(peer)
	}

	return converted
}

func folderLink(invite *tg.ExportedChatlistInvite) FolderLink {
	link := FolderLink{Link: invite.URL, Title: invite.Title}
	for _, peer := range invite.Peers {
		link.Peers = append(link.Peers, extractPeerID(peer))
	}

	return link
}

// CreateFolderLink creates an invite link that shares peers of a folder.
// Telegram turns the folder into a shared one.
func (w *Wrapper) CreateFolderLink(ctx context.Context, folderID int, title string, peers []InputPeer) (*FolderLink, error) {
	shared, err := shareablePeers(peers)
	if err != nil {
		return nil, err
	}

	// An edit under way would write the folder back as it was before.
	w.folderMu.Lock()
	defer w.folderMu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, folderLinkTimeout)
	defer cancel()

	result, err := w.api.ChatlistsExportChatlistInvite(ctx, &tg.ChatlistsExportChatlistInviteRequest{
		Chatlist: tg.InputChatlistDialogFilter{FilterID: folderID},
		Title:    title,
		Peers:    shared,
	})
	if err != nil {
		return nil, errors.Wrap(err, "creating folder link")
	}

	link := folderLink(&result.Invite)

	return &link, nil
}

// ListFolderLinks returns the invite links this account made for a folder,
// none for one that is not shared.
func (w *Wrapper) ListFolderLinks(ctx context.Context, folderID int) ([]FolderLink, error) {
	result, err := w.api.ChatlistsGetExportedInvites(ctx, tg.InputChatlistDialogFilter{FilterID: folderID})
	if tgerr.Is(err, "FILTER_ID_INVALID") {
		// Telegram answers this for a folder that is not shared; its
		// description, an invalid ID, fits a missing folder as well.
		folder, folderErr := w.rawFolder(ctx, folderID)
		if folderErr != nil {
			return nil, folderErr
		}

		if _, shared := folder.(*tg.DialogFilterChatlist); !shared {
			return nil, nil
		}
	}

	if err != nil {
		return nil, errors.Wrap(err, "listing folder links")
	}

	w.cachePeersOf(result.Chats, result.Users)

	links := make([]FolderLink, len(result.Invites))
	for idx := range result.Invites {
		links[idx] = folderLink(&result.Invites[idx])
	}

	return links, nil
}

// EditFolderLink changes a link's name, its chats, or both. A nil title or
// nil peers leaves that part alone; peers replace the whole list.
func (w *Wrapper) EditFolderLink(
	ctx context.Context, folderID int, link string, title *string, peers []InputPeer,
) (*FolderLink, error) {
	slug, err := folderLinkSlug(link)
	if err != nil {
		return nil, err
	}

	shared, err := shareablePeers(peers)
	if err != nil {
		return nil, err
	}

	req := &tg.ChatlistsEditExportedInviteRequest{
		Chatlist: tg.InputChatlistDialogFilter{FilterID: folderID},
		Slug:     slug,
	}

	if title != nil {
		req.SetTitle(*title)
	}

	if peers != nil {
		req.SetPeers(shared)
	}

	result, err := w.api.ChatlistsEditExportedInvite(ctx, req)
	if err != nil {
		return nil, errors.Wrap(err, "editing folder link")
	}

	edited := folderLink(result)

	return &edited, nil
}

// RevokeFolderLink deletes a link. The folder's links are read first:
// INVITE_SLUG_EXPIRED alone does not say whether the link was revoked or
// mistyped, and only a link that was just there can be called revoked.
func (w *Wrapper) RevokeFolderLink(ctx context.Context, folderID int, link string) error {
	slug, err := folderLinkSlug(link)
	if err != nil {
		return err
	}

	links, err := w.ListFolderLinks(ctx, folderID)
	if err != nil {
		return err
	}

	known := slices.ContainsFunc(links, func(candidate FolderLink) bool {
		candidateSlug, slugErr := folderLinkSlug(candidate.Link)

		return slugErr == nil && candidateSlug == slug
	})
	if !known {
		return errors.Wrapf(ErrFolderLinkNotFound, "folder %d", folderID)
	}

	revoked, err := w.api.ChatlistsDeleteExportedInvite(ctx, &tg.ChatlistsDeleteExportedInviteRequest{
		Chatlist: tg.InputChatlistDialogFilter{FilterID: folderID},
		Slug:     slug,
	})
	if err != nil {
		return errors.Wrap(err, "revoking folder link")
	}

	if !revoked {
		return ErrFolderLinkNotRevoked
	}

	return nil
}

// CheckFolderLink reads what a folder link shares without joining anything.
func (w *Wrapper) CheckFolderLink(ctx context.Context, link string) (*FolderInvite, error) {
	slug, err := folderLinkSlug(link)
	if err != nil {
		return nil, err
	}

	result, err := w.api.ChatlistsCheckChatlistInvite(ctx, slug)
	if err != nil {
		return nil, errors.Wrap(err, "checking folder link")
	}

	switch invite := result.(type) {
	case *tg.ChatlistsChatlistInvite:
		w.cachePeersOf(invite.Chats, invite.Users)

		return &FolderInvite{Title: invite.Title.Text, Missing: folderLinkChats(invite.Peers, invite.Chats)}, nil
	case *tg.ChatlistsChatlistInviteAlready:
		w.cachePeersOf(invite.Chats, invite.Users)

		return &FolderInvite{
			FolderID: invite.FilterID,
			Missing:  folderLinkChats(invite.MissingPeers, invite.Chats),
			Already:  folderLinkChats(invite.AlreadyPeers, invite.Chats),
		}, nil
	default:
		return nil, errors.Wrapf(ErrFolderLinkInvalid, "unexpected reply %T", result)
	}
}

func folderLinkChats(peers []tg.PeerClass, chats []tg.ChatClass) []FolderLinkChat {
	described := make(map[InputPeer]FolderLinkChat, len(chats))

	for _, raw := range chats {
		var chat FolderLinkChat

		switch typed := raw.(type) {
		case *tg.Channel:
			chat = FolderLinkChat{Peer: peerOfChannel(typed), Title: typed.Title, Username: typed.Username, Accessible: true}
		case *tg.Chat:
			chat = FolderLinkChat{
				Peer: InputPeer{Type: PeerChat, ID: typed.ID}, Title: typed.Title, Accessible: !typed.Deactivated,
			}
		case *tg.ChannelForbidden:
			chat = FolderLinkChat{Peer: InputPeer{Type: PeerChannel, ID: typed.ID}, Title: typed.Title}
		case *tg.ChatForbidden:
			chat = FolderLinkChat{Peer: InputPeer{Type: PeerChat, ID: typed.ID}, Title: typed.Title}
		default:
			continue
		}

		described[InputPeer{Type: chat.Peer.Type, ID: chat.Peer.ID}] = chat
	}

	result := make([]FolderLinkChat, 0, len(peers))

	for _, raw := range peers {
		peer := extractPeerID(raw)

		chat, ok := described[peer]
		if !ok {
			chat = FolderLinkChat{Peer: peer}
		}

		result = append(result, chat)
	}

	return result
}

// JoinFolderLink joins peers of the folder behind a link and adds the folder
// to the account, or adds the chats to it when it is already there. It
// returns the folder's ID, or 0 when the reply does not name it.
func (w *Wrapper) JoinFolderLink(ctx context.Context, link string, peers []InputPeer) (int, error) {
	slug, err := folderLinkSlug(link)
	if err != nil {
		return 0, err
	}

	// The server picks the new folder's ID, so a create picking a free one
	// at the same time could take it too.
	w.folderMu.Lock()
	defer w.folderMu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, folderLinkTimeout)
	defer cancel()

	result, err := w.api.ChatlistsJoinChatlistInvite(ctx, &tg.ChatlistsJoinChatlistInviteRequest{
		Slug:  slug,
		Peers: inputPeersToTG(peers),
	})
	if err != nil {
		return 0, errors.Wrap(err, "joining folder link")
	}

	return sharedFolderID(result), nil
}

func sharedFolderID(result tg.UpdatesClass) int {
	updates, _, _, ok := unwrapUpdates(result)
	if !ok {
		return 0
	}

	for _, raw := range updates {
		update, isFolder := raw.(*tg.UpdateDialogFilter)
		if !isFolder {
			continue
		}

		if filter, isShared := update.Filter.(*tg.DialogFilterChatlist); isShared {
			return filter.ID
		}
	}

	return 0
}

// LeaveFolder deletes a shared folder and leaves those of its chats that
// leave names; the others stay in the account. The folder is read first, so
// FILTER_ID_INVALID after that means it is gone, not that it never existed.
func (w *Wrapper) LeaveFolder(ctx context.Context, folderID int, leave []InputPeer) error {
	w.folderMu.Lock()
	defer w.folderMu.Unlock()

	raw, err := w.rawFolder(ctx, folderID)
	if err != nil {
		return err
	}

	folder, ok := raw.(*tg.DialogFilterChatlist)
	if !ok {
		return errors.Wrapf(ErrFolderNotShared, "folder %d", folderID)
	}

	held := slices.Concat(folder.PinnedPeers, folder.IncludePeers)
	peers := make([]tg.InputPeerClass, 0, len(leave))

	for _, peer := range leave {
		wanted := InputPeer{Type: peer.Type, ID: peer.ID}

		idx := slices.IndexFunc(held, func(candidate tg.InputPeerClass) bool {
			key, self := folderPeerKey(candidate)

			return !self && key == wanted
		})
		if idx < 0 {
			return errors.Wrapf(ErrChatNotInFolder, "folder %d, chat %d", folderID, botAPIID(peer))
		}

		peers = append(peers, held[idx])
	}

	_, err = w.api.ChatlistsLeaveChatlist(ctx, &tg.ChatlistsLeaveChatlistRequest{
		Chatlist: tg.InputChatlistDialogFilter{FilterID: folderID},
		Peers:    peers,
	})

	return errors.Wrap(err, "leaving folder")
}
