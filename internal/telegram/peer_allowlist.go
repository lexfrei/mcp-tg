package telegram

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
)

// ErrPeerNotAllowed is returned when a peer is outside TELEGRAM_ALLOWED_PEERS.
var ErrPeerNotAllowed = errors.New("peer is not in TELEGRAM_ALLOWED_PEERS")

// ErrAccountWideDisabled is returned by operations that span every chat of
// the account, which an allowlist cannot scope.
var ErrAccountWideDisabled = errors.New("this operation spans every chat and is disabled by TELEGRAM_ALLOWED_PEERS")

// PeerAllowlist is a Client that only addresses the peers it was given.
//
// Every tool, resource, prompt and subscription turns its peer argument into
// an InputPeer through ResolvePeer, so refusing there covers all of them at
// once. The listings that return peers the caller never named (dialogs,
// common chats, send-as identities, contacts, the block list) are filtered
// instead, and the operations that can only act on the whole account, or
// reach a chat without naming it as a peer (global search, every draft,
// folders, privacy rules, contact import, invite links), are refused
// outright.
//
// Entries are resolved lazily, on the first check: the server logs in on
// the first tool call, so at construction time there may be no session to
// resolve a username with. An entry that fails to resolve fails the check
// and is retried on the next one — a typo must not quietly shrink the list
// to the entries that happened to work.
type PeerAllowlist struct {
	Client

	pager   DialogPager
	entries []string
	now     func() time.Time

	mut      sync.Mutex
	allowed  map[peerKey]struct{}
	resolved []bool
	walks    map[bool]dialogWalkMemo
}

// DialogPager reads the dialog list one server page at a time and says
// where the next page starts, deciding the end of the list on the server's
// reply rather than on how many dialogs a page converted to.
type DialogPager interface {
	GetDialogsPage(ctx context.Context, opts DialogOpts) (DialogPage, error)
}

// PagedClient is a Client that can also page its dialog list, which the
// PeerAllowlist walks to fill a page of allowed dialogs. The Wrapper is one.
type PagedClient interface {
	Client
	DialogPager
}

// NewPeerAllowlist wraps client so that it only addresses the peers named
// by entries, each in any form ResolvePeer accepts.
func NewPeerAllowlist(client PagedClient, entries []string) *PeerAllowlist {
	return &PeerAllowlist{
		Client:   client,
		pager:    client,
		entries:  entries,
		now:      time.Now,
		allowed:  make(map[peerKey]struct{}, len(entries)),
		resolved: make([]bool, len(entries)),
		walks:    make(map[bool]dialogWalkMemo, 2),
	}
}

// ResolvePeer resolves identifier and refuses it unless it is on the list.
// A numeric identifier is checked before any network call.
func (list *PeerAllowlist) ResolvePeer(ctx context.Context, identifier string) (InputPeer, error) {
	numID, parseErr := strconv.ParseInt(strings.TrimSpace(identifier), 10, 64)
	if parseErr == nil {
		allowed, err := list.Allows(ctx, resolveByID(numID))
		if err != nil {
			return InputPeer{}, err
		}

		if !allowed {
			return InputPeer{}, errors.Wrapf(ErrPeerNotAllowed, "peer %q", identifier)
		}
	}

	peer, err := list.Client.ResolvePeer(ctx, identifier)
	if err != nil {
		return InputPeer{}, errors.Wrap(err, "resolving peer")
	}

	allowed, err := list.Allows(ctx, peer)
	if err != nil {
		return InputPeer{}, err
	}

	if !allowed {
		return InputPeer{}, errors.Wrapf(ErrPeerNotAllowed, "peer %q", identifier)
	}

	return peer, nil
}

// Allows reports whether peer is on the list, resolving any entries not yet
// resolved.
func (list *PeerAllowlist) Allows(ctx context.Context, peer InputPeer) (bool, error) {
	list.mut.Lock()
	defer list.mut.Unlock()

	err := list.resolveEntriesLocked(ctx)
	if err != nil {
		return false, err
	}

	_, ok := list.allowed[peerKey{typ: peer.Type, id: peer.ID}]

	return ok, nil
}

// allowlistDialogsPage is how many dialogs the decorator asks the wrapped
// client for per call: the server's page size, whatever the caller's limit.
const allowlistDialogsPage = 100

// allowlistDialogsMaxPages bounds the source pages one GetDialogs reads, so
// a list whose allowed chats are all near the end, or not in the dialog list
// at all, costs a bounded scan: the walk stops after 5000 dialogs.
const allowlistDialogsMaxPages = 50

// allowlistWalkMemory is how long a walk that read the whole dialog list is
// trusted about where the allowed chats are, the same window the wrapper's
// dialog warm is throttled by.
const allowlistWalkMemory = warmDialogsThrottle

// dialogWalkMemo is what the last walk over a whole folder (the main list or
// the archive) learnt: whether any entry was in it, and the date of the
// oldest one, below which the list holds no allowed chat. An entry missing
// from the list (an archived chat in the main list, a user the account has
// no dialog with, a channel it has not joined) would otherwise send every
// listing to the end of the list.
type dialogWalkMemo struct {
	at    time.Time
	found bool
	// floor is 0 when some entry found has no date, which gives no bound.
	floor int
}

// dialogWalk is one GetDialogs call in progress.
type dialogWalk struct {
	limit int
	kept  []Dialog
	seen  map[peerKey]bool
	// floor is the oldest LastMessageDate among the allowed dialogs seen,
	// and undated whether one of them had none.
	floor   int
	undated bool
}

// GetDialogs returns only the dialogs on the list, read on page after page
// until it holds opts.Limit of them, every entry of the list has turned up,
// the dialog list ends, or allowlistDialogsMaxPages pages were read.
// Filtering one source page would hand the caller a short page: the tools
// read that as the end of the list, and an allowed chat past the first page
// would look absent. Stopping once every entry has turned up keeps a short
// list from scanning the whole account on every call.
//
// An entry that is not in the list at all never turns up, so a walk from
// the top of the list that read all of it is remembered for
// allowlistWalkMemory: within that window a walk stops once it is past the
// oldest allowed chat the full walk found, and when it found none, the
// list is answered without a request. A chat that joins the list inside
// the window shows up only after it.
func (list *PeerAllowlist) GetDialogs(ctx context.Context, opts DialogOpts) ([]Dialog, error) {
	memo, known := list.recentWalk(opts.Archived)
	if known && !memo.found {
		return []Dialog{}, nil
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = defaultLimit
	}

	walk := &dialogWalk{
		limit: limit,
		kept:  make([]Dialog, 0, min(limit, allowlistDialogsPage)),
		seen:  make(map[peerKey]bool),
	}

	whole, err := list.walkDialogs(ctx, opts, walk, memo.floor)
	if err != nil {
		return nil, err
	}

	fromTop := opts.OffsetDate == 0 && opts.OffsetID == 0 && opts.OffsetPeer == nil
	if whole && fromTop {
		list.rememberWalk(opts.Archived, walk)
	}

	return walk.kept, nil
}

// SearchContacts returns only the matching contacts on the list.
func (list *PeerAllowlist) SearchContacts(ctx context.Context, query string, limit int) ([]User, error) {
	users, err := list.Client.SearchContacts(ctx, query, limit)
	if err != nil {
		return nil, errors.Wrap(err, "searching contacts")
	}

	return filterAllowed(ctx, list, users, userPeer)
}

// ListContacts returns only the contacts on the list.
func (list *PeerAllowlist) ListContacts(ctx context.Context) ([]User, error) {
	users, err := list.Client.ListContacts(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "listing contacts")
	}

	return filterAllowed(ctx, list, users, userPeer)
}

// SearchPublic returns only the public chats and users on the list.
func (list *PeerAllowlist) SearchPublic(ctx context.Context, query string, limit int) ([]PeerInfo, error) {
	chats, err := list.Client.SearchPublic(ctx, query, limit)
	if err != nil {
		return nil, errors.Wrap(err, "searching public chats")
	}

	return filterAllowed(ctx, list, chats, func(info *PeerInfo) InputPeer { return info.Peer })
}

// GetBlockedContacts returns only the blocked users on the list.
func (list *PeerAllowlist) GetBlockedContacts(ctx context.Context, limit int) ([]User, error) {
	users, err := list.Client.GetBlockedContacts(ctx, limit)
	if err != nil {
		return nil, errors.Wrap(err, "listing blocked users")
	}

	return filterAllowed(ctx, list, users, userPeer)
}

// GetContactStatuses returns only the statuses of contacts on the list.
func (list *PeerAllowlist) GetContactStatuses(ctx context.Context) ([]ContactStatus, error) {
	statuses, err := list.Client.GetContactStatuses(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "getting contact statuses")
	}

	return filterAllowed(ctx, list, statuses, func(status *ContactStatus) InputPeer {
		return InputPeer{Type: PeerUser, ID: status.UserID}
	})
}

func userPeer(user *User) InputPeer {
	return InputPeer{Type: PeerUser, ID: user.ID}
}

// SearchDialogs returns only the matching dialogs on the list.
func (list *PeerAllowlist) SearchDialogs(ctx context.Context, query string) ([]Dialog, error) {
	dialogs, err := list.Client.SearchDialogs(ctx, query)
	if err != nil {
		return nil, errors.Wrap(err, "searching dialogs")
	}

	return filterAllowed(ctx, list, dialogs, func(dialog *Dialog) InputPeer { return dialog.Peer })
}

// GetCommonChats returns only the common chats on the list.
func (list *PeerAllowlist) GetCommonChats(ctx context.Context, peer InputPeer) ([]PeerInfo, error) {
	chats, err := list.Client.GetCommonChats(ctx, peer)
	if err != nil {
		return nil, errors.Wrap(err, "listing common chats")
	}

	return filterAllowed(ctx, list, chats, func(info *PeerInfo) InputPeer { return info.Peer })
}

// GetSendAs returns only the send-as identities on the list: the account
// may post as channels the caller never named, and their names, IDs and
// usernames would leak through the listing.
func (list *PeerAllowlist) GetSendAs(ctx context.Context, peer InputPeer) ([]SendAsOption, error) {
	options, err := list.Client.GetSendAs(ctx, peer)
	if err != nil {
		return nil, errors.Wrap(err, "listing send-as identities")
	}

	return filterAllowed(ctx, list, options, func(option *SendAsOption) InputPeer { return option.Peer })
}

// SearchGlobal is refused: its results and cursor span every chat.
func (*PeerAllowlist) SearchGlobal(context.Context, string, *SearchGlobalOpts) (SearchGlobalPage, error) {
	return SearchGlobalPage{}, ErrAccountWideDisabled
}

// ClearAllDrafts is refused: it touches every chat.
func (*PeerAllowlist) ClearAllDrafts(context.Context) error {
	return ErrAccountWideDisabled
}

// GetFolders is refused: folders list chats the caller never named.
func (*PeerAllowlist) GetFolders(context.Context) ([]Folder, error) {
	return nil, ErrAccountWideDisabled
}

// CreateFolder is refused along with the rest of the folder surface.
func (*PeerAllowlist) CreateFolder(context.Context, string, []InputPeer) (*Folder, error) {
	return nil, ErrAccountWideDisabled
}

// EditFolder is refused: it replaces a folder's whole peer list, including
// chats the caller cannot see.
func (*PeerAllowlist) EditFolder(context.Context, int, string, []InputPeer) error {
	return ErrAccountWideDisabled
}

// DeleteFolder is refused along with the rest of the folder surface.
func (*PeerAllowlist) DeleteFolder(context.Context, int) error {
	return ErrAccountWideDisabled
}

// ReorderFolders is refused along with the rest of the folder surface.
func (*PeerAllowlist) ReorderFolders(context.Context, []int) error {
	return ErrAccountWideDisabled
}

// GetAllDrafts is refused: it lists the drafts of every chat.
func (*PeerAllowlist) GetAllDrafts(context.Context) ([]Draft, error) {
	return nil, ErrAccountWideDisabled
}

// CheckInvite is refused: an invite link names a chat without going
// through ResolvePeer, so it would preview chats outside the list.
func (*PeerAllowlist) CheckInvite(context.Context, string) (*InviteInfo, error) {
	return nil, ErrAccountWideDisabled
}

// JoinByInvite is refused: like CheckInvite, it reaches a chat the list
// cannot check, and joins it.
func (*PeerAllowlist) JoinByInvite(context.Context, string) (*PeerInfo, error) {
	return nil, ErrAccountWideDisabled
}

// ImportContacts is refused: it adds users by phone number, never naming
// them as peers, and reports which accounts the numbers belong to.
func (*PeerAllowlist) ImportContacts(context.Context, []PhoneContact) (*ImportResult, error) {
	return nil, ErrAccountWideDisabled
}

// GetPrivacy is refused: a rule's exceptions name users outside the list.
func (*PeerAllowlist) GetPrivacy(context.Context, string) (*PrivacySetting, error) {
	return nil, ErrAccountWideDisabled
}

// SetPrivacy is refused: it replaces a rule's whole exception list,
// including users the caller cannot see, the way EditFolder replaces a
// folder's chats.
func (*PeerAllowlist) SetPrivacy(context.Context, *PrivacyUpdate) error {
	return ErrAccountWideDisabled
}

// walkDialogs reads source pages into walk and reports whether it read the
// whole list: to its end, or to the page cap. A walk that stops early, on
// the limit, on every entry seen, or past floor (the remembered date below
// which no allowed chat sits; 0 for none), did not.
func (list *PeerAllowlist) walkDialogs(ctx context.Context, opts DialogOpts, walk *dialogWalk, floor int) (bool, error) {
	page := opts
	page.Limit = allowlistDialogsPage

	for range allowlistDialogsMaxPages {
		result, err := list.pager.GetDialogsPage(ctx, page)
		if err != nil {
			return false, errors.Wrap(err, "listing dialogs")
		}

		err = list.appendAllowedDialogs(ctx, walk, result.Dialogs)
		if err != nil {
			return false, err
		}

		if len(walk.kept) >= walk.limit || list.allSeen(walk.seen) {
			return false, nil
		}

		if result.Next == nil {
			return true, nil
		}

		if floor > 0 && result.Next.OffsetDate < floor {
			return false, nil
		}

		page = *result.Next
	}

	return true, nil
}

// recentWalk returns the memo of the last whole walk over the folder, and
// whether it is recent enough to trust.
func (list *PeerAllowlist) recentWalk(archived bool) (dialogWalkMemo, bool) {
	list.mut.Lock()
	defer list.mut.Unlock()

	memo, ok := list.walks[archived]
	if !ok || list.now().Sub(memo.at) >= allowlistWalkMemory {
		return dialogWalkMemo{}, false
	}

	return memo, true
}

// rememberWalk records what a whole walk over the folder found. Only a walk
// with every entry resolved knows which entries are missing, so one that
// read an empty list, and resolved nothing, is not recorded.
func (list *PeerAllowlist) rememberWalk(archived bool, walk *dialogWalk) {
	list.mut.Lock()
	defer list.mut.Unlock()

	for _, resolved := range list.resolved {
		if !resolved {
			return
		}
	}

	memo := dialogWalkMemo{at: list.now(), found: len(walk.seen) > 0}
	if !walk.undated {
		memo.floor = walk.floor
	}

	list.walks[archived] = memo
}

// allSeen reports whether every entry of the list has turned up in the walk.
// It is only meaningful once the entries are resolved, which the filtering of
// a non-empty page does first.
func (list *PeerAllowlist) allSeen(seen map[peerKey]bool) bool {
	list.mut.Lock()
	defer list.mut.Unlock()

	for _, resolved := range list.resolved {
		if !resolved {
			return false
		}
	}

	for key := range list.allowed {
		if !seen[key] {
			return false
		}
	}

	return true
}

// appendAllowedDialogs appends the allowed dialogs of a source page not seen
// on an earlier one (a server that treats the cursor as inclusive would
// repeat the boundary dialog), up to the walk's limit. Every allowed dialog
// is marked seen, kept or not, so the walk knows when the whole list has
// turned up, and lowers the walk's floor.
func (list *PeerAllowlist) appendAllowedDialogs(ctx context.Context, walk *dialogWalk, dialogs []Dialog) error {
	allowed, err := filterAllowed(ctx, list, dialogs, func(dialog *Dialog) InputPeer { return dialog.Peer })
	if err != nil {
		return err
	}

	for _, dialog := range allowed {
		key := peerKey{typ: dialog.Peer.Type, id: dialog.Peer.ID}
		if walk.seen[key] {
			continue
		}

		walk.seen[key] = true

		switch {
		case dialog.LastMessageDate == 0:
			walk.undated = true
		case walk.floor == 0 || dialog.LastMessageDate < walk.floor:
			walk.floor = dialog.LastMessageDate
		}

		if len(walk.kept) < walk.limit {
			walk.kept = append(walk.kept, dialog)
		}
	}

	return nil
}

func (list *PeerAllowlist) resolveEntriesLocked(ctx context.Context) error {
	for idx, entry := range list.entries {
		if list.resolved[idx] {
			continue
		}

		peer, err := list.resolveEntry(ctx, entry)
		if err != nil {
			return errors.Wrapf(err, "resolving TELEGRAM_ALLOWED_PEERS entry %q", entry)
		}

		list.allowed[peerKey{typ: peer.Type, id: peer.ID}] = struct{}{}
		list.resolved[idx] = true
	}

	return nil
}

// resolveEntry builds a numeric entry locally — its type and ID are all the
// list compares — and asks the wrapped client for anything else.
func (list *PeerAllowlist) resolveEntry(ctx context.Context, entry string) (InputPeer, error) {
	numID, parseErr := strconv.ParseInt(entry, 10, 64)
	if parseErr == nil {
		return resolveByID(numID), nil
	}

	peer, err := list.Client.ResolvePeer(ctx, entry)
	if err != nil {
		return InputPeer{}, errors.Wrap(err, "resolving peer")
	}

	return peer, nil
}

func filterAllowed[T any](ctx context.Context, list *PeerAllowlist, items []T, peerOf func(*T) InputPeer) ([]T, error) {
	kept := items[:0:0]

	for idx := range items {
		allowed, err := list.Allows(ctx, peerOf(&items[idx]))
		if err != nil {
			return nil, err
		}

		if allowed {
			kept = append(kept, items[idx])
		}
	}

	return kept, nil
}
