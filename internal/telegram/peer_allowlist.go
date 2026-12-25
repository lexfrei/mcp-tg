package telegram

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tgerr"
	"golang.org/x/sync/singleflight"
)

// ErrPeerNotAllowed is returned when a peer is outside TELEGRAM_ALLOWED_PEERS.
var ErrPeerNotAllowed = errors.New("peer is not in TELEGRAM_ALLOWED_PEERS")

// ErrAllowlistEntry marks a check that failed because an entry of the list
// did not resolve: the failure is about the configuration, not the peer asked for.
var ErrAllowlistEntry = errors.New("TELEGRAM_ALLOWED_PEERS entry did not resolve")

// ErrAccountWideDisabled is returned by operations the allowlist cannot
// scope: they span every chat of the account, or reach or create a chat
// without naming a listed peer.
var ErrAccountWideDisabled = errors.New("this operation reaches chats TELEGRAM_ALLOWED_PEERS cannot check, so the allowlist disables it")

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
// resolve a username with. An entry that fails to resolve fails every check
// until a retry resolves it — a typo must not quietly shrink the list to the
// entries that happened to work — and is retried after a wait rather than
// on every check, which would send one request per tool call.
type PeerAllowlist struct {
	Client

	pager   DialogPager
	entries []string

	mut      sync.Mutex
	allowed  map[peerKey]struct{}
	resolved []bool
	failures []heldFailure
	flights  singleflight.Group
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
		allowed:  make(map[peerKey]struct{}, len(entries)),
		resolved: make([]bool, len(entries)),
		failures: make([]heldFailure, len(entries)),
	}
}

// ResolvePeer resolves identifier and refuses it unless it is on the list.
// A numeric identifier and an invite link are checked before the wrapped
// resolver. The wrapped resolver gets the original identifier: it
// canonicalizes once itself, so passing an already-canonical string would
// strip a second prefix and reach an invite or ID these checks never saw.
func (list *PeerAllowlist) ResolvePeer(ctx context.Context, identifier string) (InputPeer, error) {
	canonical := canonicalPeerIdentifier(identifier)
	if hash := extractInviteHash(canonical); hash != "" && !list.inviteListed(hash) {
		return InputPeer{}, errors.Wrapf(ErrPeerNotAllowed, "peer %q", identifier)
	}

	if numID, ok := numericID(canonical); ok {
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
		return InputPeer{}, errors.WithStack(err)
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
	err := list.resolveEntries(ctx)
	if err != nil {
		return false, err
	}

	list.mut.Lock()
	defer list.mut.Unlock()

	_, ok := list.allowed[peerKey{typ: peer.Type, id: peer.ID}]

	return ok, nil
}

// allowlistRetryFirst is how long an entry that failed to resolve waits
// before it is asked about again. Each further refusal doubles the wait; any
// other failure waits this long every time.
const allowlistRetryFirst = 5 * time.Second

// allowlistRetryMax caps the doubling, so a refused entry that becomes valid
// later, such as an invite joined from another device, is picked up within
// this long.
const allowlistRetryMax = 5 * time.Minute

// allowlistDialogsPage is how many dialogs the decorator asks the wrapped
// client for per call: the server's page size, whatever the caller's limit.
const allowlistDialogsPage = 100

// allowlistDialogsMaxPages bounds the source pages one GetDialogs reads, so
// a list whose allowed chats are all near the end, or not in the dialog list
// at all, costs a bounded scan: the walk stops after 5000 dialogs.
const allowlistDialogsMaxPages = 50

// allowlistContactsMaxPages bounds a filtered blocked-list scan to the same
// 50-source-page budget as a dialog walk.
const allowlistContactsMaxPages = 50

// dialogWalk is one GetDialogs call in progress.
type dialogWalk struct {
	limit    int
	kept     []Dialog
	seen     map[peerKey]bool
	overflow bool
	// capped continues a walk that stopped at allowlistDialogsMaxPages.
	capped *DialogOpts
}

// GetDialogs returns only the dialogs on the list, read on page after page
// until it holds opts.Limit of them, every entry of the list has turned up in
// this call, the dialog list ends, or allowlistDialogsMaxPages pages were
// read. Filtering one source page would hand the caller a short page, which
// the tools read as the end of the list.
//
// No result is remembered between calls. An entry missing from the dialog
// list therefore costs a scan to its end or to the page cap on every call;
// a cursor walk likewise cannot count entries above its cursor as passed.
func (list *PeerAllowlist) GetDialogs(ctx context.Context, opts DialogOpts) ([]Dialog, error) {
	result, err := list.GetDialogsResult(ctx, opts)
	if err != nil {
		return nil, err
	}

	return result.Dialogs, nil
}

// GetDialogsResult returns the filtered dialogs, whether more may remain, and
// the request that continues them.
func (list *PeerAllowlist) GetDialogsResult(ctx context.Context, opts DialogOpts) (DialogResult, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultLimit
	}

	walk := &dialogWalk{
		limit: limit,
		kept:  make([]Dialog, 0, min(limit, allowlistDialogsPage)),
		seen:  make(map[peerKey]bool),
	}

	more, err := list.walkDialogs(ctx, opts, walk)
	if err != nil {
		return DialogResult{}, err
	}

	result := newDialogResult(opts, walk.kept, more)
	if walk.capped != nil {
		result.Next = walk.capped
	}

	return result, nil
}

// SearchContacts returns only the matching contacts on the list, preserving
// whether the unfiltered source page may have more matches.
func (list *PeerAllowlist) SearchContacts(ctx context.Context, query string, limit int) (ContactPage, error) {
	page, err := list.Client.SearchContacts(ctx, query, limit)
	if err != nil {
		return ContactPage{}, errors.Wrap(err, "searching contacts")
	}

	users, err := filterAllowed(ctx, list, page.Users, userPeer)
	if err != nil {
		return ContactPage{}, err
	}

	page.Users = users

	return page, nil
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

// GetBlockedContacts returns only blocked users on the list, reading past
// filtered pages until the requested page fills or the source runs out.
func (list *PeerAllowlist) GetBlockedContacts(ctx context.Context, offset, limit int) (ContactPage, error) {
	if limit <= 0 {
		limit = defaultLimit
	}

	var kept []User

	next := offset

	for range allowlistContactsMaxPages {
		want := min(defaultLimit, limit-len(kept))

		page, err := list.Client.GetBlockedContacts(ctx, next, want)
		if err != nil {
			return ContactPage{}, errors.Wrap(err, "listing blocked users")
		}

		allowed, err := filterAllowed(ctx, list, page.Users, userPeer)
		if err != nil {
			return ContactPage{}, err
		}

		kept = append(kept, allowed...)

		if len(kept) == limit || !page.HasMore || page.NextOffset <= next {
			return ContactPage{Users: kept, HasMore: page.HasMore, NextOffset: page.NextOffset}, nil
		}

		next = page.NextOffset
	}

	return ContactPage{Users: kept, HasMore: true, NextOffset: next}, nil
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

// SetDefaultSendAs refuses a reset to the account itself (a nil sendAs)
// unless the account's own ID is on the list, the rule GetSendAs applies to
// that identity. A non-nil sendAs already came through ResolvePeer.
func (list *PeerAllowlist) SetDefaultSendAs(ctx context.Context, peer InputPeer, sendAs *InputPeer) error {
	if sendAs == nil {
		self, err := list.GetSelf(ctx)
		if err != nil {
			return errors.Wrap(err, "getting the account's own ID")
		}

		allowed, err := list.Allows(ctx, InputPeer{Type: PeerUser, ID: self.ID})
		if err != nil {
			return err
		}

		if !allowed {
			return errors.Wrap(ErrPeerNotAllowed, "send-as reset to the account itself")
		}
	}

	return errors.Wrap(list.Client.SetDefaultSendAs(ctx, peer, sendAs), "setting the default send-as identity")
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

// GetGroupInfo hides the chat's default send-as identity unless it is on
// the list, for the reason GetSendAs filters.
func (list *PeerAllowlist) GetGroupInfo(ctx context.Context, peer InputPeer) (*GroupInfo, error) {
	info, err := list.Client.GetGroupInfo(ctx, peer)
	if err != nil {
		return nil, errors.Wrap(err, "getting group info")
	}

	if info.DefaultSendAs == nil {
		return info, nil
	}

	allowed, err := list.Allows(ctx, info.DefaultSendAs.Peer)
	if err != nil {
		return nil, err
	}

	if !allowed {
		info.DefaultSendAs = nil
	}

	return info, nil
}

// CreateChat is refused: the new chat is not on the allowlist, and a channel
// can be created without naming any member to check.
func (*PeerAllowlist) CreateChat(context.Context, string, []InputPeer, bool) (*PeerInfo, []int64, error) {
	return nil, nil, ErrAccountWideDisabled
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

// CreateFolderLink is refused along with the rest of the folder surface.
func (*PeerAllowlist) CreateFolderLink(context.Context, int, string, []InputPeer) (*FolderLink, error) {
	return nil, ErrAccountWideDisabled
}

// ListFolderLinks is refused: a link lists chats the caller never named.
func (*PeerAllowlist) ListFolderLinks(context.Context, int) ([]FolderLink, error) {
	return nil, ErrAccountWideDisabled
}

// EditFolderLink is refused: it answers with every chat the link shares.
func (*PeerAllowlist) EditFolderLink(context.Context, int, string, *string, []InputPeer) (*FolderLink, error) {
	return nil, ErrAccountWideDisabled
}

// RevokeFolderLink is refused along with the rest of the folder surface.
func (*PeerAllowlist) RevokeFolderLink(context.Context, int, string) error {
	return ErrAccountWideDisabled
}

// CheckFolderLink is refused: like CheckInvite, it previews chats outside the
// list.
func (*PeerAllowlist) CheckFolderLink(context.Context, string) (*FolderInvite, error) {
	return nil, ErrAccountWideDisabled
}

// JoinFolderLink is refused: like JoinByInvite, it joins chats through a link.
func (*PeerAllowlist) JoinFolderLink(context.Context, string, []InputPeer) (int, error) {
	return 0, ErrAccountWideDisabled
}

// LeaveFolder is refused along with the rest of the folder surface.
func (*PeerAllowlist) LeaveFolder(context.Context, int, []InputPeer) error {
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

// inviteListed compares invite hashes without a network call. An unlisted
// invite is rejected before the wrapped resolver can reveal its validity or
// whether the account already joined the chat.
func (list *PeerAllowlist) inviteListed(hash string) bool {
	for _, entry := range list.entries {
		if extractInviteHash(canonicalPeerIdentifier(entry)) == hash {
			return true
		}
	}

	return false
}

// walkDialogs reads source pages into walk until the requested page fills,
// every allowed entry has turned up in this call, or the source ends. The
// result reports whether more allowed dialogs may remain, including at the
// page cap and after a source page whose cursor stalled.
func (list *PeerAllowlist) walkDialogs(ctx context.Context, opts DialogOpts, walk *dialogWalk) (bool, error) {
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

		if walk.overflow {
			return true, nil
		}

		if list.allSeen(walk) {
			return false, nil
		}

		if len(walk.kept) >= walk.limit {
			return result.Next != nil || result.Incomplete, nil
		}

		if result.Next == nil {
			return result.Incomplete, nil
		}

		page = *result.Next
	}

	// The place reached is marked by a chat that may be off the list, which
	// the caller must not learn of and could not pass back.
	walk.capped = continueFromDate(opts, page.OffsetDate)

	return true, nil
}

// allSeen reports whether every entry of the list has turned up in this
// call. It is only meaningful once the entries are resolved, which filtering
// a non-empty page does first.
func (list *PeerAllowlist) allSeen(walk *dialogWalk) bool {
	list.mut.Lock()
	defer list.mut.Unlock()

	for _, resolved := range list.resolved {
		if !resolved {
			return false
		}
	}

	for key := range list.allowed {
		if !walk.seen[key] {
			return false
		}
	}

	return true
}

// appendAllowedDialogs appends the allowed dialogs of a source page not seen
// on an earlier one (a page after one that ended on undated dialogs repeats
// them, and a server that treats the cursor as inclusive would repeat the
// boundary dialog), up to the walk's limit. Every allowed dialog is marked
// seen, kept or not, so the walk knows when the whole list has turned up.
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

		if len(walk.kept) < walk.limit {
			walk.kept = append(walk.kept, dialog)
		} else {
			walk.overflow = true
		}
	}

	return nil
}

// resolveEntries resolves every entry not resolved yet, stopping at the
// first that fails: the list is only checked whole.
func (list *PeerAllowlist) resolveEntries(ctx context.Context) error {
	for idx, entry := range list.entries {
		err := list.settleEntry(ctx, idx, entry)
		if err != nil {
			//nolint:wrapcheck // Mark adds the sentinel category; Wrapf supplies the context.
			return errors.Mark(errors.Wrapf(err, "resolving TELEGRAM_ALLOWED_PEERS entry %q", entry), ErrAllowlistEntry)
		}
	}

	return nil
}

// heldFailure is a failed lookup that is answered from memory until retryAt
// instead of being sent again.
type heldFailure struct {
	err     error
	wait    time.Duration
	retryAt time.Time
}

// settleEntry resolves entry idx unless it is resolved already or its last
// failure is not due for a retry yet. Racing checks share one resolution
// (see sharedCall), so a burst of calls right after login sends one request
// per entry. The lock is not held across the network call, so one slow or
// failing username does not queue checks that no longer need it.
func (list *PeerAllowlist) settleEntry(ctx context.Context, idx int, entry string) error {
	if settled, err := list.entrySettled(idx); settled {
		return err
	}

	return sharedCall(ctx, &list.flights, strconv.Itoa(idx), func(ctx context.Context) error {
		// A resolution that a racing check just finished makes ours redundant.
		if settled, err := list.entrySettled(idx); settled {
			return err
		}

		peer, err := list.resolveEntry(ctx, entry)
		if err != nil {
			list.recordFailure(ctx, idx, err)

			return err
		}

		list.mut.Lock()
		defer list.mut.Unlock()

		list.allowed[peerKey{typ: peer.Type, id: peer.ID}] = struct{}{}
		list.resolved[idx] = true

		return nil
	})
}

// entrySettled reports whether entry idx needs no request now: it is
// resolved, or its last failure is held, in which case the error is that
// failure.
func (list *PeerAllowlist) entrySettled(idx int) (bool, error) {
	list.mut.Lock()
	defer list.mut.Unlock()

	now, failure := time.Now(), list.failures[idx]

	switch {
	case list.resolved[idx]:
		return true, nil
	case now.Before(failure.retryAt):
		return true, failure.answer(now)
	default:
		return false, nil
	}
}

// recordFailure schedules the entry's next attempt: a refusal doubles the
// wait of the failure before it, anything else waits allowlistRetryFirst, and
// a FLOOD_WAIT no less than its delay. Doubling only a refusal keeps a
// recovered connection from waiting out a backoff that a passing outage built
// up. A cancellation schedules nothing: the caller's own says nothing about
// the entry and would fail the next caller, and one under a live context is a
// connection that closed under the request (LostInFlight), which says nothing
// about the entry either.
func (list *PeerAllowlist) recordFailure(ctx context.Context, idx int, err error) {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return
	}

	list.mut.Lock()
	defer list.mut.Unlock()

	wait := allowlistRetryFirst
	if entryRefused(err) {
		wait = min(max(2*list.failures[idx].wait, allowlistRetryFirst), allowlistRetryMax)
	}

	list.failures[idx] = holdFailure(err, wait)
}

// holdFailure holds err for wait, or for the delay a FLOOD_WAIT names when
// that is longer.
func holdFailure(err error, wait time.Duration) heldFailure {
	flood, _ := tgerr.AsFloodWait(err)

	return heldFailure{err: err, wait: wait, retryAt: time.Now().Add(max(wait, flood))}
}

// MTProto's classes for a query that is wrong as sent: BAD_REQUEST, and
// NOT_ACCEPTABLE, which checkChatInvite answers for an expired invite or a
// private channel.
const (
	badRequestCode    = 400
	notAcceptableCode = 406
)

// entryRefused reports whether a resolution failure is an answer about the
// entry itself, which asking again soon will not change: an RPC error of a
// wrong-query class (USERNAME_NOT_OCCUPIED, INVITE_HASH_EXPIRED), an invite
// the account has not joined, or a reply that names no peer. gotd's
// asConfigError reads the same two classes as permanent, "the same request
// with the same parameters fails again", less the two connection-setup codes
// a client answers by sending initConnection again; so does this.
func entryRefused(err error) bool {
	if errors.Is(err, ErrInviteNotJoined) || errors.Is(err, ErrPeerNotFound) {
		return true
	}

	rpcErr, ok := tgerr.As(err)

	return ok && rpcErr.IsCodeOneOf(badRequestCode, notAcceptableCode) &&
		!rpcErr.IsOneOf("CONNECTION_NOT_INITED", "CONNECTION_LAYER_INVALID")
}

// answer is the error a caller gets while the failure is held. A FLOOD_WAIT
// is restated with the time left, so its "retry after" names when the lookup
// is sent again rather than the delay Telegram named at the time.
func (failure heldFailure) answer(now time.Time) error {
	rpcErr, ok := tgerr.As(failure.err)
	if !ok || !rpcErr.IsOneOf(tgerr.FloodWaitErrors...) {
		return failure.err
	}

	left := (failure.retryAt.Sub(now) + time.Second - 1) / time.Second

	return tgerr.New(rpcErr.Code, rpcErr.Type+"_"+strconv.FormatInt(int64(left), 10))
}

// resolveEntry builds a numeric entry locally — its type and ID are all the
// list compares — and asks the wrapped client for anything else. The entry is
// classified the way Resolve classifies an argument, so a prefixed ID stays
// local and a "+" entry stays an invite.
func (list *PeerAllowlist) resolveEntry(ctx context.Context, entry string) (InputPeer, error) {
	if numID, ok := numericID(canonicalPeerIdentifier(entry)); ok {
		return resolveByID(numID), nil
	}

	peer, err := list.Client.ResolvePeer(ctx, entry)
	if err != nil {
		return InputPeer{}, errors.WithStack(err)
	}

	return peer, nil
}

// numericID reads a canonical identifier as a numeric peer ID, in Resolve's
// order: an invite link is never an ID, though strconv accepts "+123".
func numericID(canonical string) (int64, bool) {
	if extractInviteHash(canonical) != "" {
		return 0, false
	}

	id, err := strconv.ParseInt(canonical, 10, 64)

	return id, err == nil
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
