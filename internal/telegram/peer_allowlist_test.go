package telegram

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// allowlistFake is the Client a PeerAllowlist wraps. Only the methods the
// allowlist forwards are implemented; anything else panics on the nil
// embedded interface, which is the point — the test would notice a method
// the allowlist was not expected to reach.
type allowlistFake struct {
	Client

	usernames      map[string]InputPeer
	resolved       []string
	dialogs        []Dialog
	failOnce       map[string]bool
	sendAs         []SendAsOption
	contactUsers   []User
	contactHasMore bool
	blockedPages   []ContactPage
	blockedOffsets []int
	statuses       []ContactStatus
	publicChats    []PeerInfo
	group          GroupInfo
	onResolve      func()
	selfID         int64
	setSendAsCalls int
}

var errFakeUnknownUsername = tgerr.New(400, "USERNAME_NOT_OCCUPIED")

func (fake *allowlistFake) ResolvePeer(_ context.Context, identifier string) (InputPeer, error) {
	fake.resolved = append(fake.resolved, identifier)

	if fake.onResolve != nil {
		fake.onResolve()
	}

	if fake.failOnce[identifier] {
		delete(fake.failOnce, identifier)

		return InputPeer{}, errFakeUnknownUsername
	}

	normalized := canonicalPeerIdentifier(identifier)
	for _, key := range []string{identifier, normalized, "@" + normalized, "https://t.me/" + normalized, "t.me/" + normalized} {
		if peer, ok := fake.usernames[key]; ok {
			return peer, nil
		}
	}

	// Resolve's order: an invite link is never read as an ID.
	if extractInviteHash(normalized) != "" {
		return InputPeer{}, errFakeUnknownUsername
	}

	numID, err := strconv.ParseInt(normalized, 10, 64)
	if err != nil {
		return InputPeer{}, errFakeUnknownUsername
	}

	return resolveByID(numID), nil
}

func (fake *allowlistFake) GetDialogsPage(context.Context, DialogOpts) (DialogPage, error) {
	return DialogPage{Dialogs: fake.dialogs}, nil
}

func (fake *allowlistFake) ListContacts(context.Context) ([]User, error) {
	return fake.contactUsers, nil
}

func (fake *allowlistFake) SearchPublic(context.Context, string, int) ([]PeerInfo, error) {
	return fake.publicChats, nil
}

func (fake *allowlistFake) GetSendAs(context.Context, InputPeer) ([]SendAsOption, error) {
	return fake.sendAs, nil
}

func (fake *allowlistFake) GetSelf(context.Context) (*User, error) {
	return &User{ID: fake.selfID}, nil
}

func (fake *allowlistFake) SetDefaultSendAs(context.Context, InputPeer, *InputPeer) error {
	fake.setSendAsCalls++

	return nil
}

func (fake *allowlistFake) CreateChat(context.Context, string, []InputPeer, bool) (*PeerInfo, []int64, error) {
	return &PeerInfo{}, nil, nil
}

func (fake *allowlistFake) SearchContacts(context.Context, string, int) (ContactPage, error) {
	return ContactPage{Users: fake.contactUsers, HasMore: fake.contactHasMore}, nil
}

func (fake *allowlistFake) GetBlockedContacts(_ context.Context, offset, _ int) (ContactPage, error) {
	fake.blockedOffsets = append(fake.blockedOffsets, offset)
	if len(fake.blockedPages) > 0 {
		page := fake.blockedPages[0]
		fake.blockedPages = fake.blockedPages[1:]

		return page, nil
	}

	return ContactPage{Users: fake.contactUsers, HasMore: fake.contactHasMore}, nil
}

func (fake *allowlistFake) GetContactStatuses(context.Context) ([]ContactStatus, error) {
	return fake.statuses, nil
}

func (fake *allowlistFake) GetCommonChats(context.Context, InputPeer) ([]PeerInfo, error) {
	return []PeerInfo{
		{Peer: InputPeer{Type: PeerChannel, ID: 42}},
		{Peer: InputPeer{Type: PeerChat, ID: 7}},
	}, nil
}

func (fake *allowlistFake) SearchDialogs(context.Context, string) ([]Dialog, error) {
	return fake.dialogs, nil
}

func (fake *allowlistFake) GetGroupInfo(context.Context, InputPeer) (*GroupInfo, error) {
	info := fake.group

	return &info, nil
}

func newAllowlistFake() *allowlistFake {
	return &allowlistFake{
		usernames: map[string]InputPeer{
			"@friend": {Type: PeerUser, ID: 100, AccessHash: 1},
			"@team":   {Type: PeerChannel, ID: 42, AccessHash: 2},
			"@other":  {Type: PeerUser, ID: 999, AccessHash: 3},
		},
		failOnce: map[string]bool{},
	}
}

func TestPeerAllowlist_AdmitsListedPeers(t *testing.T) {
	list := NewPeerAllowlist(newAllowlistFake(), []string{"@friend", "-1000000000042"})

	for _, identifier := range []string{"@friend", "@team", "100", "-1000000000042"} {
		peer, err := list.ResolvePeer(context.Background(), identifier)
		if err != nil {
			t.Errorf("ResolvePeer(%q) = %v, want admitted", identifier, err)

			continue
		}

		if peer.ID == 0 {
			t.Errorf("ResolvePeer(%q) returned an empty peer", identifier)
		}
	}
}

func TestPeerAllowlist_RefusesOtherPeers(t *testing.T) {
	list := NewPeerAllowlist(newAllowlistFake(), []string{"@friend"})

	for _, identifier := range []string{"@other", "999", "-1000000000042", "-7"} {
		_, err := list.ResolvePeer(context.Background(), identifier)
		if !errors.Is(err, ErrPeerNotAllowed) {
			t.Errorf("ResolvePeer(%q) = %v, want ErrPeerNotAllowed", identifier, err)
		}
	}
}

// A refused numeric ID must not reach the wrapped client: resolving a user
// ID there can cost a full dialog scan, which a refusal has no use for.
func TestPeerAllowlist_RefusesNumericIDWithoutResolving(t *testing.T) {
	for _, identifier := range []string{"999", "@999", "t.me/999"} {
		fake := newAllowlistFake()
		list := NewPeerAllowlist(fake, []string{"100"})

		_, err := list.ResolvePeer(context.Background(), identifier)
		if !errors.Is(err, ErrPeerNotAllowed) {
			t.Errorf("ResolvePeer(%q) error = %v, want ErrPeerNotAllowed", identifier, err)
			continue
		}

		if len(fake.resolved) != 0 {
			t.Errorf("ResolvePeer(%q) called the wrapped resolver %v, want no calls", identifier, fake.resolved)
		}
	}
}

// An entry is classified the way Resolve classifies an argument: invite
// first, then a numeric ID, then a username. strconv accepts a leading "+",
// so "+15550100" (an invite form, or a phone number typed by mistake) must
// not become user 15550100 and admit a stranger.
func TestPeerAllowlist_PlusEntryIsAnInviteNotAUserID(t *testing.T) {
	fake := newAllowlistFake()
	list := NewPeerAllowlist(fake, []string{"+15550100"})

	allowed, err := list.Allows(context.Background(), InputPeer{Type: PeerUser, ID: 15550100})
	if err == nil && allowed {
		t.Error("entry +15550100 admitted user 15550100")
	}

	if len(fake.resolved) != 1 || fake.resolved[0] != "+15550100" {
		t.Errorf("wrapped resolver saw %v, want the invite entry resolved there", fake.resolved)
	}
}

// A numeric ID written with a prefix is still an ID: checked locally, with
// no request to the wrapped resolver.
func TestPeerAllowlist_PrefixedNumericEntryResolvesLocally(t *testing.T) {
	for _, entry := range []string{"@100", "t.me/100"} {
		fake := newAllowlistFake()
		list := NewPeerAllowlist(fake, []string{entry})

		allowed, err := list.Allows(context.Background(), InputPeer{Type: PeerUser, ID: 100})
		if err != nil || !allowed || len(fake.resolved) != 0 {
			t.Errorf("entry %q: allowed = %v, err = %v, resolved %v; want user 100 with no request",
				entry, allowed, err, fake.resolved)
		}
	}
}

// A listed invite whose hash is all digits is an invite, not user ID 123.
func TestPeerAllowlist_ListedDigitInviteIsNotCheckedAsAUserID(t *testing.T) {
	fake := newAllowlistFake()
	fake.usernames["t.me/+123"] = InputPeer{Type: PeerChannel, ID: 42, AccessHash: 2}
	list := NewPeerAllowlist(fake, []string{"t.me/+123"})

	peer, err := list.ResolvePeer(context.Background(), "https://t.me/+123")
	if err != nil || peer.ID != 42 {
		t.Errorf("peer = %+v, err = %v; want the invite's channel 42", peer, err)
	}
}

// A failed entry fails every check with the same error until its retry is
// due, without asking Telegram again; the retry that resolves it admits the
// peer for good.
func TestPeerAllowlist_UnresolvableEntryFailsClosedThenRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := newAllowlistFake()
		fake.failOnce["@friend"] = true
		list := NewPeerAllowlist(fake, []string{"@friend"})

		_, first := list.ResolvePeer(t.Context(), "100")
		if first == nil || errors.Is(first, ErrPeerNotAllowed) {
			t.Fatalf("first call err = %v, want the entry's resolution error", first)
		}

		time.Sleep(allowlistRetryFirst - time.Second)

		for range 3 {
			_, err := list.ResolvePeer(t.Context(), "100")
			if err == nil || err.Error() != first.Error() || entryLookups(fake) != 1 {
				t.Fatalf("check before the retry: err = %v, resolutions %v; want %q with no new request", err, fake.resolved, first)
			}
		}

		time.Sleep(time.Second)

		for range 2 {
			_, err := list.ResolvePeer(t.Context(), "100")
			if err != nil || entryLookups(fake) != 2 {
				t.Fatalf("after the retry: err = %v, resolutions %v; want admitted after one retry", err, fake.resolved)
			}
		}
	})
}

// entryLookups counts the wrapped resolutions of the @friend entry, leaving
// out the peer argument the allowlist hands on once it is admitted.
func entryLookups(fake *allowlistFake) int {
	count := 0

	for _, identifier := range fake.resolved {
		if identifier == "@friend" {
			count++
		}
	}

	return count
}

// Resolving an entry is a network call. Holding the list's lock over it
// would queue every check on a shared daemon behind one slow or failing
// username.
func TestPeerAllowlist_ResolvesEntriesWithoutTheLock(t *testing.T) {
	fake := newAllowlistFake()
	list := NewPeerAllowlist(fake, []string{"@friend", "@team"})

	fake.onResolve = func() {
		if !list.mut.TryLock() {
			t.Error("the wrapped ResolvePeer ran with the list locked")

			return
		}

		list.mut.Unlock()
	}

	allowed, err := list.Allows(context.Background(), InputPeer{Type: PeerChannel, ID: 42})
	if err != nil || !allowed {
		t.Fatalf("Allows = %v, %v; want the listed channel admitted", allowed, err)
	}
}

// Checks racing on unresolved entries all see the complete list.
func TestPeerAllowlist_ConcurrentChecksResolveTheList(t *testing.T) {
	list := NewPeerAllowlist(lengthResolver{}, []string{"@a", "@bb", "@ccc"})

	var group sync.WaitGroup

	for range 8 {
		group.Go(func() {
			allowed, err := list.Allows(context.Background(), InputPeer{Type: PeerUser, ID: int64(len("@ccc"))})
			if err != nil || !allowed {
				t.Errorf("Allows = %v, %v; want @ccc admitted", allowed, err)
			}
		})
	}

	group.Wait()
}

// lengthResolver resolves an identifier to the user whose ID is its length,
// with no state to race on.
type lengthResolver struct {
	Client
}

func (lengthResolver) ResolvePeer(_ context.Context, identifier string) (InputPeer, error) {
	return InputPeer{Type: PeerUser, ID: int64(len(identifier))}, nil
}

func (lengthResolver) GetDialogsPage(context.Context, DialogOpts) (DialogPage, error) {
	return DialogPage{}, nil
}

func TestPeerAllowlist_FiltersListings(t *testing.T) {
	fake := newAllowlistFake()
	fake.dialogs = []Dialog{
		{Peer: InputPeer{Type: PeerUser, ID: 100}, Title: "friend"},
		{Peer: InputPeer{Type: PeerUser, ID: 999}, Title: "other"},
		{Peer: InputPeer{Type: PeerChannel, ID: 42}, Title: "team"},
	}
	list := NewPeerAllowlist(fake, []string{"@friend", "@team"})

	dialogs, err := list.GetDialogs(context.Background(), DialogOpts{})
	if err != nil {
		t.Fatalf("GetDialogs: %v", err)
	}

	if len(dialogs) != 2 || dialogs[0].Title != "friend" || dialogs[1].Title != "team" {
		t.Errorf("GetDialogs = %+v, want friend and team", dialogs)
	}

	chats, err := list.GetCommonChats(context.Background(), InputPeer{Type: PeerUser, ID: 100})
	if err != nil {
		t.Fatalf("GetCommonChats: %v", err)
	}

	if len(chats) != 1 || chats[0].Peer.ID != 42 {
		t.Errorf("GetCommonChats = %+v, want only the team channel", chats)
	}

	fake.sendAs = []SendAsOption{
		{Peer: InputPeer{Type: PeerUser, ID: 555}, Name: "me"},
		{Peer: InputPeer{Type: PeerChannel, ID: 42}, Name: "team"},
		{Peer: InputPeer{Type: PeerChannel, ID: 77}, Name: "hidden"},
	}

	options, err := list.GetSendAs(context.Background(), InputPeer{Type: PeerChannel, ID: 42})
	if err != nil {
		t.Fatalf("GetSendAs: %v", err)
	}

	if len(options) != 1 || options[0].Peer.ID != 42 {
		t.Errorf("GetSendAs = %+v, want only the team channel", options)
	}
}

func TestPeerAllowlist_FiltersDialogSearch(t *testing.T) {
	fake := newAllowlistFake()
	fake.dialogs = []Dialog{
		{Peer: InputPeer{Type: PeerUser, ID: 999}, Title: "other"},
		{Peer: InputPeer{Type: PeerChannel, ID: 42}, Title: "team"},
	}
	list := NewPeerAllowlist(fake, []string{"@team"})

	dialogs, err := list.SearchDialogs(context.Background(), "t")
	if err != nil || len(dialogs) != 1 || dialogs[0].Title != "team" {
		t.Errorf("SearchDialogs = %+v, %v; want only the team channel", dialogs, err)
	}
}

// A group's default send-as identity names a channel the caller may never
// have listed, the way GetSendAs does.
func TestPeerAllowlist_HidesAnUnlistedDefaultSendAs(t *testing.T) {
	for _, tc := range []struct {
		name     string
		identity InputPeer
		want     bool
	}{
		{name: "listed", identity: InputPeer{Type: PeerChannel, ID: 42}, want: true},
		{name: "unlisted", identity: InputPeer{Type: PeerChannel, ID: 77}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newAllowlistFake()
			fake.group = GroupInfo{Title: "group", DefaultSendAs: &SendAsOption{Peer: tc.identity, Name: "identity"}}
			list := NewPeerAllowlist(fake, []string{"@team"})

			info, err := list.GetGroupInfo(context.Background(), InputPeer{Type: PeerChannel, ID: 42})
			if err != nil {
				t.Fatalf("GetGroupInfo: %v", err)
			}

			if (info.DefaultSendAs != nil) != tc.want || info.Title != "group" {
				t.Errorf("GetGroupInfo = %+v, want the default send-as shown: %v", info, tc.want)
			}
		})
	}
}

func TestPeerAllowlist_ResolvePeerRejectsAnUnlistedInviteBeforeResolving(t *testing.T) {
	for _, identifier := range []string{"https://t.me/+secret", "https://t.me/joinchat/secret", "https://t.me/ +secret"} {
		fake := newAllowlistFake()
		fake.usernames[identifier] = InputPeer{Type: PeerUser, ID: 999, AccessHash: 3}
		list := NewPeerAllowlist(fake, []string{"@friend"})

		_, err := list.ResolvePeer(context.Background(), identifier)
		if !errors.Is(err, ErrPeerNotAllowed) {
			t.Errorf("ResolvePeer(%q) error = %v, want ErrPeerNotAllowed", identifier, err)
		}
		if len(fake.resolved) != 0 {
			t.Errorf("ResolvePeer(%q) called the wrapped resolver %v, want no invite check", identifier, fake.resolved)
		}
	}
}

// The prechecks and the wrapped resolver must judge the same string: a
// second canonicalization downstream would strip a prefix the prechecks
// left in place and turn it into an unchecked invite or numeric ID.
func TestPeerAllowlist_WrappedResolverSeesOnlyCheckedIdentifiers(t *testing.T) {
	for _, identifier := range []string{
		"@t.me/ +secret", "t.me/@ +secret", "@t.me/ joinchat/secret", "t.me/t.me/999", "@@999",
	} {
		fake := newAllowlistFake()
		list := NewPeerAllowlist(fake, []string{"100"})

		_, _ = list.ResolvePeer(context.Background(), identifier)

		for _, seen := range fake.resolved {
			canonical := canonicalPeerIdentifier(seen)
			if extractInviteHash(canonical) != "" {
				t.Errorf("ResolvePeer(%q) handed the wrapped resolver %q, an unchecked invite", identifier, seen)
			}

			_, parseErr := strconv.ParseInt(canonical, 10, 64)
			if parseErr == nil {
				t.Errorf("ResolvePeer(%q) handed the wrapped resolver %q, an unchecked numeric ID", identifier, seen)
			}
		}
	}
}

func TestPeerAllowlist_ResolvePeerAllowsTheListedInviteHash(t *testing.T) {
	fake := newAllowlistFake()
	fake.usernames["https://t.me/+friend"] = InputPeer{Type: PeerUser, ID: 100, AccessHash: 1}
	fake.usernames["t.me/+friend"] = InputPeer{Type: PeerUser, ID: 100, AccessHash: 1}
	list := NewPeerAllowlist(fake, []string{"t.me/+friend"})

	peer, err := list.ResolvePeer(context.Background(), "https://t.me/+friend")
	if err != nil || peer.ID != 100 {
		t.Errorf("peer = %+v, err = %v; want the listed user 100", peer, err)
	}
}

// Resetting a chat's default send-as identity (a nil sendAs) makes the
// account itself the identity, which GetSendAs hides unless the account's
// own ID is listed; the reset must follow the same rule.
func TestPeerAllowlist_SendAsResetToSelfNeedsTheSelfIDListed(t *testing.T) {
	channel := InputPeer{Type: PeerChannel, ID: 42}

	for name, tc := range map[string]struct {
		entries []string
		allowed bool
	}{
		"self unlisted": {entries: []string{"@team"}},
		"self listed":   {entries: []string{"@team", "555"}, allowed: true},
	} {
		fake := newAllowlistFake()
		fake.selfID = 555
		list := NewPeerAllowlist(fake, tc.entries)

		err := list.SetDefaultSendAs(context.Background(), channel, nil)
		if tc.allowed && (err != nil || fake.setSendAsCalls != 1) {
			t.Errorf("%s: err = %v after %d call(s), want the reset to reach the client", name, err, fake.setSendAsCalls)
		}

		if !tc.allowed && (!errors.Is(err, ErrPeerNotAllowed) || fake.setSendAsCalls != 0) {
			t.Errorf("%s: err = %v after %d call(s), want ErrPeerNotAllowed and no call", name, err, fake.setSendAsCalls)
		}
	}
}

func TestPeerAllowlist_RefusesAccountWideOperations(t *testing.T) {
	list := NewPeerAllowlist(newAllowlistFake(), []string{"@friend"})
	ctx := context.Background()

	_, searchErr := list.SearchGlobal(ctx, "x", &SearchGlobalOpts{})
	_, foldersErr := list.GetFolders(ctx)
	_, createErr := list.CreateFolder(ctx, "x", nil)
	_, createLinkErr := list.CreateFolderLink(ctx, 1, "", nil)
	_, listLinksErr := list.ListFolderLinks(ctx, 1)
	_, editLinkErr := list.EditFolderLink(ctx, 1, "abc", nil, nil)
	_, checkLinkErr := list.CheckFolderLink(ctx, "abc")
	_, joinLinkErr := list.JoinFolderLink(ctx, "abc", nil)
	_, draftsErr := list.GetAllDrafts(ctx)
	_, checkErr := list.CheckInvite(ctx, "https://t.me/+abc")
	_, joinErr := list.JoinByInvite(ctx, "https://t.me/+abc")
	_, _, createChatErr := list.CreateChat(ctx, "x", nil, false)
	_, _, createChannelErr := list.CreateChat(ctx, "x", nil, true)
	_, importErr := list.ImportContacts(ctx, []PhoneContact{{Phone: "+10000000000"}})
	_, privacyErr := list.GetPrivacy(ctx, "phone")

	for name, err := range map[string]error{
		"SearchGlobal":     searchErr,
		"ClearAllDrafts":   list.ClearAllDrafts(ctx),
		"GetAllDrafts":     draftsErr,
		"GetFolders":       foldersErr,
		"CreateFolder":     createErr,
		"EditFolder":       list.EditFolder(ctx, 1, "x", nil),
		"DeleteFolder":     list.DeleteFolder(ctx, 1),
		"ReorderFolders":   list.ReorderFolders(ctx, []int{1, 2}),
		"CreateFolderLink": createLinkErr,
		"ListFolderLinks":  listLinksErr,
		"EditFolderLink":   editLinkErr,
		"RevokeFolderLink": list.RevokeFolderLink(ctx, 1, "abc"),
		"CheckFolderLink":  checkLinkErr,
		"JoinFolderLink":   joinLinkErr,
		"LeaveFolder":      list.LeaveFolder(ctx, 1, nil),
		"CheckInvite":      checkErr,
		"JoinByInvite":     joinErr,
		"CreateChat":       createChatErr,
		"CreateChannel":    createChannelErr,
		"ImportContacts":   importErr,
		"GetPrivacy":       privacyErr,
		"SetPrivacy":       list.SetPrivacy(ctx, &PrivacyUpdate{Key: "phone", Value: "nobody"}),
	} {
		if !errors.Is(err, ErrAccountWideDisabled) {
			t.Errorf("%s = %v, want ErrAccountWideDisabled", name, err)
		}
	}
}

// The contact tools return users the caller never named, so they are
// filtered like the dialog listings.
func TestPeerAllowlist_FiltersContactListings(t *testing.T) {
	fake := newAllowlistFake()
	fake.contactUsers = []User{{ID: 100, FirstName: "friend"}, {ID: 999, FirstName: "other"}}
	fake.statuses = []ContactStatus{{UserID: 100}, {UserID: 999}}
	list := NewPeerAllowlist(fake, []string{"@friend"})

	for name, call := range map[string]func() ([]User, error){
		"SearchContacts": func() ([]User, error) {
			page, err := list.SearchContacts(context.Background(), "x", 10)

			return page.Users, err
		},
		"ListContacts": func() ([]User, error) { return list.ListContacts(context.Background()) },
		"GetBlockedContacts": func() ([]User, error) {
			page, err := list.GetBlockedContacts(context.Background(), 0, 10)

			return page.Users, err
		},
	} {
		users, err := call()
		if err != nil || len(users) != 1 || users[0].ID != 100 {
			t.Errorf("%s = %+v, %v; want only user 100", name, users, err)
		}
	}

	statuses, err := list.GetContactStatuses(context.Background())
	if err != nil || len(statuses) != 1 || statuses[0].UserID != 100 {
		t.Errorf("GetContactStatuses = %+v, %v; want only user 100", statuses, err)
	}
}

func TestPeerAllowlist_SearchContactsPreservesSourceHasMore(t *testing.T) {
	fake := newAllowlistFake()
	fake.contactUsers = []User{{ID: 100}}
	fake.contactHasMore = true
	list := NewPeerAllowlist(fake, []string{"@friend"})

	page, err := list.SearchContacts(context.Background(), "friend", 2)
	if err != nil || len(page.Users) != 1 || !page.HasMore {
		t.Errorf("page = %+v, err = %v; want one allowed user with more source matches", page, err)
	}
}

func TestPeerAllowlist_BlockedContactsReadsPastFilteredPages(t *testing.T) {
	fake := newAllowlistFake()
	fake.blockedPages = []ContactPage{
		{Users: []User{{ID: 999}, {ID: 999}}, HasMore: true, NextOffset: 2},
		{Users: []User{{ID: 100}}, NextOffset: 3},
	}
	list := NewPeerAllowlist(fake, []string{"@friend"})

	page, err := list.GetBlockedContacts(context.Background(), 0, 2)
	if err != nil || len(page.Users) != 1 || page.Users[0].ID != 100 || page.HasMore {
		t.Errorf("page = %+v, err = %v; want user 100 from the second page and no more", page, err)
	}
	if len(fake.blockedOffsets) != 2 || fake.blockedOffsets[0] != 0 || fake.blockedOffsets[1] != 2 {
		t.Errorf("offsets = %v, want [0 2]", fake.blockedOffsets)
	}
}

func TestPeerAllowlist_BlockedContactsStopsAtLimitWithSourceRemaining(t *testing.T) {
	fake := newAllowlistFake()
	fake.blockedPages = []ContactPage{{Users: []User{{ID: 100}}, HasMore: true, NextOffset: 2}}
	list := NewPeerAllowlist(fake, []string{"@friend"})

	page, err := list.GetBlockedContacts(context.Background(), 0, 1)
	if err != nil || len(page.Users) != 1 || !page.HasMore || page.NextOffset != 2 {
		t.Errorf("page = %+v, err = %v; want the filled page with source remaining", page, err)
	}
	if len(fake.blockedOffsets) != 1 {
		t.Errorf("offsets = %v, want only the first source page", fake.blockedOffsets)
	}
}

func TestPeerAllowlist_BlockedContactsStopsOnAStuckCursor(t *testing.T) {
	fake := newAllowlistFake()
	fake.blockedPages = []ContactPage{{Users: []User{{ID: 999}}, HasMore: true, NextOffset: 0}}
	list := NewPeerAllowlist(fake, []string{"@friend"})

	page, err := list.GetBlockedContacts(context.Background(), 0, 1)
	if err != nil || len(page.Users) != 0 || !page.HasMore {
		t.Errorf("page = %+v, err = %v; want no allowed users with more source rows", page, err)
	}
	if len(fake.blockedOffsets) != 1 {
		t.Errorf("offsets = %v, want a stop after one stationary cursor", fake.blockedOffsets)
	}
}

func TestPeerAllowlist_BlockedContactsStopsAtThePageCap(t *testing.T) {
	fake := newAllowlistFake()
	fake.blockedPages = make([]ContactPage, allowlistContactsMaxPages)
	for idx := range fake.blockedPages {
		fake.blockedPages[idx] = ContactPage{Users: []User{{ID: 999}}, HasMore: true, NextOffset: idx + 1}
	}
	list := NewPeerAllowlist(fake, []string{"@friend"})

	page, err := list.GetBlockedContacts(context.Background(), 0, 1)
	if err != nil || len(page.Users) != 0 || !page.HasMore || page.NextOffset != allowlistContactsMaxPages {
		t.Errorf("page = %+v, err = %v; want an empty page with more after the cap", page, err)
	}
	if len(fake.blockedOffsets) != allowlistContactsMaxPages {
		t.Errorf("requests = %d, want %d", len(fake.blockedOffsets), allowlistContactsMaxPages)
	}
}

// A public search returns chats and users the caller never named.
func TestPeerAllowlist_FiltersPublicSearch(t *testing.T) {
	fake := newAllowlistFake()
	fake.publicChats = []PeerInfo{
		{Peer: InputPeer{Type: PeerChannel, ID: 42}},
		{Peer: InputPeer{Type: PeerChannel, ID: 77}},
		{Peer: InputPeer{Type: PeerUser, ID: 999}},
	}
	list := NewPeerAllowlist(fake, []string{"@team"})

	chats, err := list.SearchPublic(context.Background(), "x", 10)
	if err != nil || len(chats) != 1 || chats[0].Peer.ID != 42 {
		t.Errorf("SearchPublic = %+v, %v; want only the team channel", chats, err)
	}
}

type brokenResolver struct{ lengthResolver }

func (brokenResolver) ResolvePeer(context.Context, string) (InputPeer, error) {
	return InputPeer{}, errors.New("boom")
}

// The tools put their own "failed to resolve peer" on top, so the allowlist
// adding one says it twice.
func TestPeerAllowlist_DoesNotRestateTheResolveStep(t *testing.T) {
	list := NewPeerAllowlist(brokenResolver{}, []string{"@friend"})

	// A name fails in the caller's own lookup, a number in the entry's.
	for _, identifier := range []string{"@other", "5"} {
		_, err := list.ResolvePeer(t.Context(), identifier)
		if err == nil || strings.Contains(err.Error(), "resolving peer") {
			t.Errorf("%s: err = %v, want the failure without a restated step", identifier, err)
		}
	}
}

// A listed chat must not serve as the way to a message of an unlisted one:
// message IDs outside channels are account-wide, and Telegram accepts the
// listed chat's name next to the other chat's message ID.
func TestPeerAllowlist_AListedChatDoesNotReachAnotherChatsMessage(t *testing.T) {
	ctx := t.Context()

	for name, call := range map[string]func(Client, InputPeer) error{
		"edit": func(client Client, peer InputPeer) error {
			_, err := client.EditMessage(ctx, peer, 11, "text", ParseModePlain, true)

			return errors.Wrap(err, "editing")
		},
		"react": func(client Client, peer InputPeer) error {
			return client.SendReaction(ctx, peer, 11, ReactionOpts{Emojis: []string{"👍"}})
		},
		"get reactions": func(client Client, peer InputPeer) error {
			_, err := client.GetReactions(ctx, peer, 11, 0)

			return errors.Wrap(err, "getting reactions")
		},
	} {
		t.Run(name, func(t *testing.T) {
			invoker := &recordingInvoker{messages: []tg.MessageClass{
				&tg.Message{ID: 11, PeerID: &tg.PeerUser{UserID: 999}, Message: "unlisted"},
			}}
			wrapper := newWrapperWithInvoker(invoker)
			wrapper.cache.Store(InputPeer{Type: PeerUser, ID: 100, AccessHash: 1})

			list := NewPeerAllowlist(wrapper, []string{"100"})

			_, err := list.ResolvePeer(ctx, "999")
			if !errors.Is(err, ErrPeerNotAllowed) {
				t.Fatalf("ResolvePeer(999) = %v, want ErrPeerNotAllowed", err)
			}

			peer, err := list.ResolvePeer(ctx, "100")
			if err != nil {
				t.Fatalf("ResolvePeer(100): %v", err)
			}

			err = call(list, peer)
			if !errors.Is(err, ErrMessageNotInChat) {
				t.Errorf("err = %v, want ErrMessageNotInChat", err)
			}

			if !slices.Equal(invoker.requests, []string{getMessagesRequest}) {
				t.Errorf("requests = %v, want only the read", invoker.requests)
			}
		})
	}
}
