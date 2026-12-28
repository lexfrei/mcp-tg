package tools

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

// mockClient implements telegram.Client for testing.
type mockClient struct {
	lastDialogOpts telegram.DialogOpts
	// Return values
	messages       []telegram.Message
	newestPage     *telegram.NewestPage
	pageAfterFn    func(after int) telegram.PageAfter
	parentMessages []telegram.Message // see getMessages for selection rules
	getMessagesFn  func(ids []int) []telegram.Message
	// getMessagesErrFn fails a GetMessages call based on the request,
	// so a test can model a server that rejects an over-long id list.
	getMessagesErrFn  func(ids []int) error
	getHistoryFn      func(peer telegram.InputPeer, opts telegram.HistoryOpts) ([]telegram.Message, int, error)
	resolvePeerFn     func(identifier string) (telegram.InputPeer, error)
	message           *telegram.Message
	total             int
	historyHasMore    bool
	contactsHasMore   bool
	lastBlockedOffset int
	dialogs           []telegram.Dialog
	user              *telegram.User
	users             []telegram.User
	group             *telegram.GroupInfo
	info              *telegram.PeerInfo
	missingInvitees   []int64
	infos             []telegram.PeerInfo
	photos            []telegram.Photo
	topics            []telegram.ForumTopic
	topic             *telegram.ForumTopic
	sets              []telegram.StickerSet
	setFull           *telegram.StickerSetFull
	folders           []telegram.Folder
	folder            *telegram.Folder
	// editFolderPeers is the peer list the last EditFolder got: nil keeps
	// the folder's chats, an empty non-nil list empties it.
	editFolderPeers   []telegram.InputPeer
	editFolderCalls   int
	uploaded          *telegram.UploadedFile
	reactions         []telegram.ReactionUser
	statuses          []telegram.ContactStatus
	link              string
	createdInvite     *telegram.InviteLink
	inviteLinks       []telegram.InviteLink
	inviteTotal       int
	replacementLink   string
	lastInviteOpts    telegram.InviteLinkOpts
	lastInviteRevoked bool
	lastInviteLimit   int
	filePath          string
	peer              telegram.InputPeer
	transcription     *telegram.Transcription

	// Error to return
	err           error
	transcribeErr error

	// Last call tracking
	// deleteIDs and deleteScheduledIDs record which of the two delete
	// RPCs ran, so a test can prove where the scheduled flag routes;
	// deleteRevoke pins the nil-means-true default of the revoke param.
	// deleteAffected is what DeleteScheduledMessages reports back — it
	// stands in for Telegram's own queue-affected count, deliberately
	// settable to something other than len(ids) so a test can prove the
	// result reports the server's count, not the request's. Ordinary
	// DeleteMessages has no equivalent server-verified count to mock.
	deleteIDs          []int
	deleteScheduledIDs []int
	deleteRevoke       bool
	deleteAffected     int
	lastPeer           telegram.InputPeer
	lastQuery          string
	lastTopicID        int
	lastSendOpts       telegram.SendOpts
	lastEditNoWebpage  bool
	lastUploadOpts     telegram.UploadOpts
	lastDownloadOpts   telegram.DownloadOpts
	transferFn         func(ctx context.Context, progress telegram.TransferProgress) // runs in every upload and download
	lastReactionOpts   telegram.ReactionOpts
	lastSearchOpts     telegram.SearchOpts

	// lastSearchGlobalOpts records the opts of the latest SearchGlobal
	// call; nextRate is the cursor SearchGlobal hands back.
	lastSearchGlobalOpts telegram.SearchGlobalOpts
	nextRate             int
	getMessagesCalls     int
	getMessagesIDs       []int
	getMessagesSizes     []int // per-call id count, to assert chunking
	getHistoryCalls      int
	getHistoryOpts       []telegram.HistoryOpts
	lastTranscribeID     int
	lastWait             time.Duration
	groupInfoCalls       int
	// lastSendAs records the identity passed to the send methods that
	// take it as a trailing argument rather than through SendOpts.
	lastSendAs *telegram.InputPeer
	// lastSetSendAs records the identity SetDefaultSendAs was asked to
	// store. A nil value is meaningful there: it resets the chat to the
	// account itself, so setSendAsCalls disambiguates "not called".
	lastSetSendAs   *telegram.InputPeer
	setSendAsCalls  int
	sendAsOptions   []telegram.SendAsOption
	getSendAsCalls  int
	resolvedQueries []string
	lastStickerID   int64
	lastStickerKind telegram.StickerKind

	lastStickerFeatured bool
	lastEmojiSearch     telegram.CustomEmojiSearch
	emojiPage           telegram.CustomEmojiPage
	lastEmojiIDs        []int64
	customEmoji         []telegram.Sticker
	// Media extras.
	lastVoicePath   string
	lastVoiceOpts   telegram.VoiceOpts
	mediaInfo       *telegram.MediaInfo
	viewed          *telegram.ViewedImage
	lastViewLimit   int
	inlineResults   *telegram.InlineResults
	lastInlineBot   telegram.InputPeer
	lastInlineQuery string
	lastQueryID     int64
	lastResultID    string

	// Message utilities.
	messageLink   string
	lastThread    bool
	readReceipts  []telegram.ReadReceipt
	unpinAllTopic int
	unpinAllCalls int
	drafts        []telegram.Draft
	lastParseMode string
	lastContact   telegram.Contact
	// Account settings and contacts.
	privacy           *telegram.PrivacySetting
	lastPrivacyUpdate *telegram.PrivacyUpdate
	profilePhotoGone  bool
	importResult      *telegram.ImportResult
	lastImported      []telegram.PhoneContact
	lastSearchLimit   int
	lastFolderOrder   []int
	// folderLinks answers the folder-link calls; every write is appended to
	// folderLinkWrites.
	folderLinks      []telegram.FolderLink
	folderInvites    []*telegram.FolderInvite
	joinedFolderID   int
	folderLinkWrites []string
	folderLinkPeers  []telegram.InputPeer

	// Bot keyboards and polls.
	buttons           []telegram.MessageButton
	press             *telegram.ButtonPress
	lastPress         [2]int
	botInfo           *telegram.BotInfo
	poll              *telegram.Poll
	lastPollOpts      *telegram.PollOpts
	lastVote          []int
	checklist         telegram.Checklist
	lastNewChecklist  *telegram.NewChecklist
	lastMarks         [2][]int
	lastAddedTasks    []string
	lastChecklistEdit *telegram.ChecklistEdit

	// Group administration.
	lastBan        [2]telegram.InputPeer
	lastBanUntil   int
	lastUnban      bool
	inviteInfo     *telegram.InviteInfo
	lastInviteLink string
	lastForum      *bool
	adminLog       []telegram.AdminLogEvent
	lastAdminLog   telegram.AdminLogOpts
	deletedTopic   int
	photoDeleted   bool
	lastUsername   *string
}

// ResolvePeer answers with m.peer unless resolvePeerFn is set. Tools
// that resolve two references per call — a destination and a send-as
// identity — need the hook to tell the two apart.
func (m *mockClient) ResolvePeer(_ context.Context, identifier string) (telegram.InputPeer, error) {
	m.lastQuery = identifier
	m.resolvedQueries = append(m.resolvedQueries, identifier)

	if m.resolvePeerFn != nil {
		return m.resolvePeerFn(identifier)
	}

	return m.peer, m.err
}

func (m *mockClient) GetMessages(_ context.Context, peer telegram.InputPeer, ids []int) ([]telegram.Message, error) {
	m.lastPeer = peer
	m.getMessagesCalls++
	m.getMessagesIDs = append(m.getMessagesIDs, ids...)
	m.getMessagesSizes = append(m.getMessagesSizes, len(ids))

	// Per-call error, keyed on the request itself. The flat err field
	// cannot express a server that rejects THIS call and accepts the
	// next — which is what an id-count cap is, and why nothing caught
	// the resolver sending an unchunked list.
	if m.getMessagesErrFn != nil {
		err := m.getMessagesErrFn(ids)
		if err != nil {
			return nil, err
		}
	}

	if m.getMessagesFn != nil {
		return m.getMessagesFn(ids), m.err
	}

	if m.parentMessages != nil && requestedMatchesParents(ids, m.parentMessages) {
		return m.parentMessages, m.err
	}

	return m.messages, m.err
}

// requestedMatchesParents returns true when at least one requested id
// is present in the parentMessages set AND every requested id is in
// that set, meaning this is the resolver's lookup call rather than the
// primary message fetch.
//
// This heuristic assumes primary-batch and parentMessages IDs do NOT
// overlap. Tests that need overlap must set getMessagesFn for explicit
// per-call control instead of relying on id-based dispatch.
func requestedMatchesParents(ids []int, parents []telegram.Message) bool {
	if len(ids) == 0 {
		return false
	}

	have := make(map[int]bool, len(parents))
	for i := range parents {
		have[parents[i].ID] = true
	}

	for _, id := range ids {
		if !have[id] {
			return false
		}
	}

	return true
}

// GetHistory returns m.historyHasMore as the pager's "more available"
// signal so a test can drive tg_messages_list's HasMore field. getHistoryFn
// keeps its 3-value shape — the bool rides alongside it.
func (m *mockClient) GetHistory(
	_ context.Context, peer telegram.InputPeer, opts telegram.HistoryOpts,
) ([]telegram.Message, int, bool, error) {
	m.lastPeer = peer
	m.getHistoryCalls++
	m.getHistoryOpts = append(m.getHistoryOpts, opts)

	if m.getHistoryFn != nil {
		msgs, total, err := m.getHistoryFn(peer, opts)

		return msgs, total, m.historyHasMore, err
	}

	return m.messages, m.total, m.historyHasMore, m.err
}

// GetNewestPage serves newestPage when set, and otherwise the page GetHistory
// would, with every message visible.
func (m *mockClient) GetNewestPage(
	ctx context.Context, peer telegram.InputPeer, _ int,
) (telegram.NewestPage, error) {
	if m.newestPage != nil {
		return *m.newestPage, nil
	}

	msgs, _, hasMore, err := m.GetHistory(ctx, peer, telegram.HistoryOpts{Limit: telegram.DefaultLimit})
	page := telegram.NewestPage{Messages: msgs, HasMore: hasMore}

	for idx := range msgs {
		page.Newest = max(page.Newest, msgs[idx].ID)

		if page.Oldest == 0 || msgs[idx].ID < page.Oldest {
			page.Oldest = msgs[idx].ID
		}
	}

	return page, err
}

// GetPageAfter serves pageAfterFn when set, and otherwise what the wrapper
// makes of the newest page when it has nothing better.
func (m *mockClient) GetPageAfter(
	ctx context.Context, peer telegram.InputPeer, topicID, after int,
) (telegram.PageAfter, error) {
	if m.pageAfterFn != nil {
		return m.pageAfterFn(after), nil
	}

	page, err := m.GetNewestPage(ctx, peer, topicID)

	return telegram.PageAfter{
		Messages: page.Messages, Oldest: page.Oldest, Newest: page.Newest,
		Truncated: page.HasMore && page.Oldest > after+1,
	}, err
}

func (m *mockClient) GetTopicMessages(
	_ context.Context, peer telegram.InputPeer, topicID int, _ telegram.HistoryOpts,
) ([]telegram.Message, int, bool, error) {
	m.lastPeer = peer
	m.lastTopicID = topicID

	return m.messages, m.total, m.historyHasMore, m.err
}

func (m *mockClient) SearchMessages(
	_ context.Context, peer telegram.InputPeer, query string, opts telegram.SearchOpts,
) ([]telegram.Message, int, error) {
	m.lastPeer = peer
	m.lastQuery = query
	m.lastSearchOpts = opts

	return m.messages, m.total, m.err
}

func (m *mockClient) SendMessage(
	_ context.Context, peer telegram.InputPeer, _ string, opts telegram.SendOpts,
) (*telegram.Message, error) {
	m.lastPeer = peer
	m.lastSendOpts = opts

	return m.message, m.err
}

func (m *mockClient) EditMessage(
	_ context.Context, peer telegram.InputPeer, _ int, _, _ string, noWebpage bool,
) (*telegram.Message, error) {
	m.lastPeer = peer
	m.lastEditNoWebpage = noWebpage

	return m.message, m.err
}

func (m *mockClient) DeleteMessages(
	_ context.Context, peer telegram.InputPeer, ids []int, revoke bool,
) error {
	m.lastPeer = peer
	m.deleteIDs = ids
	m.deleteRevoke = revoke

	return m.err
}

func (m *mockClient) DeleteScheduledMessages(
	_ context.Context, peer telegram.InputPeer, ids []int,
) (int, error) {
	m.lastPeer = peer
	m.deleteScheduledIDs = ids

	return m.deleteAffected, m.err
}

func (m *mockClient) ForwardMessages(
	_ context.Context, _, dest telegram.InputPeer, _ []int, sendAs *telegram.InputPeer,
) ([]telegram.Message, error) {
	m.lastPeer = dest
	m.lastSendAs = sendAs

	return m.messages, m.err
}

func (m *mockClient) PinMessage(_ context.Context, peer telegram.InputPeer, _ int, _ bool) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) SendReaction(_ context.Context, peer telegram.InputPeer, _ int, opts telegram.ReactionOpts) error {
	m.lastPeer = peer
	m.lastReactionOpts = opts

	return m.err
}

func (m *mockClient) MarkRead(_ context.Context, peer telegram.InputPeer, _ int) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) TranscribeAudio(
	_ context.Context, peer telegram.InputPeer, msgID int, wait time.Duration,
) (*telegram.Transcription, error) {
	m.lastPeer = peer
	m.lastTranscribeID = msgID
	m.lastWait = wait

	return m.transcription, m.transcribeErr
}

func (m *mockClient) SendFile(
	ctx context.Context, peer telegram.InputPeer, _, _ string, opts telegram.SendOpts,
) (*telegram.Message, error) {
	m.lastPeer = peer
	m.lastSendOpts = opts

	if m.transferFn != nil {
		m.transferFn(ctx, opts.Progress)
	}

	return m.message, m.err
}

func (m *mockClient) SendAlbum(
	ctx context.Context, peer telegram.InputPeer, _ []string, _ string, opts telegram.SendOpts,
) ([]telegram.Message, error) {
	m.lastPeer = peer
	m.lastSendOpts = opts

	if m.transferFn != nil {
		m.transferFn(ctx, opts.Progress)
	}

	return m.messages, m.err
}

func (m *mockClient) DownloadMedia(
	ctx context.Context, _ telegram.InputPeer, _ int, _ string, opts telegram.DownloadOpts,
) (string, error) {
	m.lastDownloadOpts = opts

	if m.transferFn != nil {
		m.transferFn(ctx, opts.Progress)
	}

	return m.filePath, m.err
}

func (m *mockClient) UploadFile(ctx context.Context, _ string, opts telegram.UploadOpts) (*telegram.UploadedFile, error) {
	m.lastUploadOpts = opts

	if m.transferFn != nil {
		m.transferFn(ctx, opts.Progress)
	}

	return m.uploaded, m.err
}

func (m *mockClient) GetDialogs(_ context.Context, opts telegram.DialogOpts) ([]telegram.Dialog, error) {
	m.lastDialogOpts = opts

	return m.dialogs, m.err
}

func (m *mockClient) SearchDialogs(_ context.Context, query string) ([]telegram.Dialog, error) {
	m.lastQuery = query

	return m.dialogs, m.err
}

func (m *mockClient) GetPeerInfo(_ context.Context, peer telegram.InputPeer) (*telegram.PeerInfo, error) {
	m.lastPeer = peer

	return m.info, m.err
}

func (m *mockClient) GetContact(_ context.Context, peer telegram.InputPeer) (*telegram.User, error) {
	m.lastPeer = peer

	return m.user, m.err
}

func (m *mockClient) SearchContacts(_ context.Context, query string, _ int) (telegram.ContactPage, error) {
	m.lastQuery = query

	return telegram.ContactPage{Users: m.users, HasMore: m.contactsHasMore}, m.err
}

func (m *mockClient) GetGroupInfo(_ context.Context, peer telegram.InputPeer) (*telegram.GroupInfo, error) {
	m.lastPeer = peer
	m.groupInfoCalls++

	return m.group, m.err
}

func (m *mockClient) JoinGroup(_ context.Context, peer telegram.InputPeer) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) LeaveGroup(_ context.Context, peer telegram.InputPeer) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) RenameGroup(_ context.Context, peer telegram.InputPeer, _ string) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) AddGroupMember(_ context.Context, group, _ telegram.InputPeer) error {
	m.lastPeer = group

	return m.err
}

func (m *mockClient) RemoveGroupMember(_ context.Context, group, _ telegram.InputPeer) error {
	m.lastPeer = group

	return m.err
}

func (m *mockClient) GetInviteLink(_ context.Context, peer telegram.InputPeer) (string, error) {
	m.lastPeer = peer

	return m.link, m.err
}

func (m *mockClient) CreateInviteLink(
	_ context.Context, peer telegram.InputPeer, opts telegram.InviteLinkOpts,
) (*telegram.InviteLink, error) {
	m.lastPeer = peer
	m.lastInviteOpts = opts

	return m.createdInvite, m.err
}

func (m *mockClient) ListInviteLinks(
	_ context.Context, peer telegram.InputPeer, revoked bool, limit int,
) ([]telegram.InviteLink, int, error) {
	m.lastPeer = peer
	m.lastInviteRevoked = revoked
	m.lastInviteLimit = limit

	return m.inviteLinks, m.inviteTotal, m.err
}

func (m *mockClient) RevokeInviteLink(
	_ context.Context, peer telegram.InputPeer, _ string,
) (string, error) {
	m.lastPeer = peer

	return m.replacementLink, m.err
}

func (m *mockClient) CreateChat(_ context.Context, _ string, _ []telegram.InputPeer, _ bool) (*telegram.PeerInfo, []int64, error) {
	return m.info, m.missingInvitees, m.err
}

func (m *mockClient) ArchiveChat(_ context.Context, peer telegram.InputPeer, _ bool) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) MuteChat(_ context.Context, peer telegram.InputPeer, _ int) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) DeleteChat(_ context.Context, peer telegram.InputPeer) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) SetChatPhoto(_ context.Context, peer telegram.InputPeer, _ string) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) SetChatAbout(_ context.Context, peer telegram.InputPeer, _ string) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) GetChatAdmins(_ context.Context, peer telegram.InputPeer) ([]telegram.User, error) {
	m.lastPeer = peer

	return m.users, m.err
}

func (m *mockClient) SetChatPermissions(_ context.Context, peer telegram.InputPeer, _ telegram.ChatPermissions) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) GetSelf(_ context.Context) (*telegram.User, error) {
	return m.user, m.err
}

func (m *mockClient) GetUser(_ context.Context, peer telegram.InputPeer) (*telegram.User, error) {
	m.lastPeer = peer

	return m.user, m.err
}

func (m *mockClient) GetUserPhotos(_ context.Context, peer telegram.InputPeer, _ int) ([]telegram.Photo, error) {
	m.lastPeer = peer

	return m.photos, m.err
}

func (m *mockClient) SetProfileName(_ context.Context, _, _ string) error {
	return m.err
}

func (m *mockClient) SetProfileBio(_ context.Context, _ string) error {
	return m.err
}

func (m *mockClient) SetProfilePhoto(_ context.Context, _ string) error {
	return m.err
}

func (m *mockClient) BlockUser(_ context.Context, peer telegram.InputPeer, _ bool) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) GetCommonChats(_ context.Context, peer telegram.InputPeer) ([]telegram.PeerInfo, error) {
	m.lastPeer = peer

	return m.infos, m.err
}

func (m *mockClient) GetForumTopics(_ context.Context, peer telegram.InputPeer, _ telegram.TopicOpts) ([]telegram.ForumTopic, error) {
	m.lastPeer = peer

	return m.topics, m.err
}

func (m *mockClient) SearchStickerSets(
	_ context.Context, kind telegram.StickerKind, query string,
) ([]telegram.StickerSet, error) {
	m.lastStickerKind = kind
	m.lastQuery = query

	return m.sets, m.err
}

func (m *mockClient) ListStickerSets(
	_ context.Context, kind telegram.StickerKind, featured bool,
) ([]telegram.StickerSet, error) {
	m.lastStickerKind = kind
	m.lastStickerFeatured = featured

	return m.sets, m.err
}

func (m *mockClient) SearchCustomEmoji(
	_ context.Context, search telegram.CustomEmojiSearch,
) (telegram.CustomEmojiPage, error) {
	m.lastEmojiSearch = search

	return m.emojiPage, m.err
}

func (m *mockClient) GetCustomEmoji(_ context.Context, ids []int64) ([]telegram.Sticker, error) {
	m.lastEmojiIDs = ids

	return m.customEmoji, m.err
}

func (m *mockClient) GetStickerSet(_ context.Context, _ string) (*telegram.StickerSetFull, error) {
	return m.setFull, m.err
}

func (m *mockClient) SendSticker(
	_ context.Context, peer telegram.InputPeer, stickerFileID int64, sendAs *telegram.InputPeer,
) (*telegram.Message, error) {
	m.lastPeer = peer
	m.lastSendAs = sendAs
	m.lastStickerID = stickerFileID

	return m.message, m.err
}

func (m *mockClient) SetDraft(_ context.Context, peer telegram.InputPeer, _, parseMode string, _ int) error {
	m.lastPeer = peer
	m.lastParseMode = parseMode

	return m.err
}

func (m *mockClient) ClearDraft(_ context.Context, peer telegram.InputPeer) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) GetFolders(_ context.Context) ([]telegram.Folder, error) {
	return m.folders, m.err
}

func (m *mockClient) CreateFolder(_ context.Context, _ string, _ []telegram.InputPeer) (*telegram.Folder, error) {
	return m.folder, m.err
}

func (m *mockClient) EditFolder(_ context.Context, _ int, _ string, peers []telegram.InputPeer) error {
	m.editFolderCalls++
	m.editFolderPeers = peers

	return m.err
}

func (m *mockClient) DeleteFolder(_ context.Context, _ int) error {
	return m.err
}

func (m *mockClient) SendTyping(_ context.Context, peer telegram.InputPeer, _ string) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) SetOnlineStatus(_ context.Context, _ bool) error {
	return m.err
}

func (m *mockClient) GetScheduledMessages(_ context.Context, peer telegram.InputPeer) ([]telegram.Message, error) {
	m.lastPeer = peer

	return m.messages, m.err
}

func (m *mockClient) SearchGlobal(
	_ context.Context, query string, opts *telegram.SearchGlobalOpts,
) (telegram.SearchGlobalPage, error) {
	m.lastQuery = query

	if opts != nil {
		m.lastSearchGlobalOpts = *opts
	}

	return telegram.SearchGlobalPage{Messages: m.messages, Total: m.total, NextRate: m.nextRate}, m.err
}

func (m *mockClient) GetBlockedContacts(_ context.Context, offset, _ int) (telegram.ContactPage, error) {
	m.lastBlockedOffset = offset

	return telegram.ContactPage{Users: m.users, HasMore: m.contactsHasMore, NextOffset: offset + len(m.users)}, m.err
}

func (m *mockClient) GetReactions(
	_ context.Context, peer telegram.InputPeer, _ int, _ int,
) ([]telegram.ReactionUser, error) {
	m.lastPeer = peer

	return m.reactions, m.err
}

func (m *mockClient) GetGroupMembers(
	_ context.Context, peer telegram.InputPeer, _ string, _ int,
) ([]telegram.User, error) {
	m.lastPeer = peer

	return m.users, m.err
}

func (m *mockClient) GetContactStatuses(_ context.Context) ([]telegram.ContactStatus, error) {
	return m.statuses, m.err
}

func (m *mockClient) PinDialog(_ context.Context, peer telegram.InputPeer, _ bool) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) MarkDialogUnread(_ context.Context, peer telegram.InputPeer, _ bool) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) SetSlowMode(_ context.Context, peer telegram.InputPeer, _ int) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) CreateForumTopic(
	_ context.Context, peer telegram.InputPeer, _ string, sendAs *telegram.InputPeer,
) (*telegram.ForumTopic, error) {
	m.lastPeer = peer
	m.lastSendAs = sendAs

	return m.topic, m.err
}

func (m *mockClient) EditForumTopic(_ context.Context, peer telegram.InputPeer, _ int, _ string) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) AddContact(
	_ context.Context, peer telegram.InputPeer, _, _, _ string,
) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) DeleteContact(_ context.Context, peer telegram.InputPeer) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) SetAdmin(
	_ context.Context, group, _ telegram.InputPeer, _ telegram.AdminRights, _ string,
) error {
	m.lastPeer = group

	return m.err
}

func (m *mockClient) DeleteHistory(_ context.Context, peer telegram.InputPeer, _ bool) error {
	m.lastPeer = peer

	return m.err
}

func (m *mockClient) ClearAllDrafts(_ context.Context) error {
	return m.err
}

func (m *mockClient) GetSendAs(_ context.Context, peer telegram.InputPeer) ([]telegram.SendAsOption, error) {
	m.lastPeer = peer
	m.getSendAsCalls++

	return m.sendAsOptions, m.err
}

func (m *mockClient) SetDefaultSendAs(
	_ context.Context, peer telegram.InputPeer, sendAs *telegram.InputPeer,
) error {
	m.lastPeer = peer
	m.lastSetSendAs = sendAs
	m.setSendAsCalls++

	return m.err
}

func (m *mockClient) SendVoice(
	ctx context.Context, peer telegram.InputPeer, path string, opts *telegram.VoiceOpts,
) (*telegram.Message, error) {
	m.lastPeer = peer
	m.lastVoicePath = path
	m.lastVoiceOpts = *opts

	if m.transferFn != nil {
		m.transferFn(ctx, opts.Send.Progress)
	}

	return m.message, m.err
}

func (m *mockClient) GetMediaInfo(_ context.Context, peer telegram.InputPeer, _ int) (*telegram.MediaInfo, error) {
	m.lastPeer = peer

	return m.mediaInfo, m.err
}

func (m *mockClient) ViewMedia(
	_ context.Context, peer telegram.InputPeer, _, maxBytes int,
) (*telegram.ViewedImage, error) {
	m.lastPeer = peer
	m.lastViewLimit = maxBytes

	return m.viewed, m.err
}

func (m *mockClient) InlineQuery(
	_ context.Context, bot, peer telegram.InputPeer, query, _ string,
) (*telegram.InlineResults, error) {
	m.lastInlineBot = bot
	m.lastPeer = peer
	m.lastInlineQuery = query

	return m.inlineResults, m.err
}

func (m *mockClient) SendInlineResult(
	_ context.Context, peer telegram.InputPeer, queryID int64, resultID string, opts telegram.SendOpts,
) (*telegram.Message, error) {
	m.lastPeer = peer
	m.lastQueryID = queryID
	m.lastResultID = resultID
	m.lastSendOpts = opts

	return m.message, m.err
}

func (m *mockClient) UnpinAllMessages(_ context.Context, peer telegram.InputPeer, topicID int) error {
	m.lastPeer = peer
	m.unpinAllTopic = topicID
	m.unpinAllCalls++

	return m.err
}

func (m *mockClient) GetPrivacy(_ context.Context, key string) (*telegram.PrivacySetting, error) {
	m.lastQuery = key

	return m.privacy, m.err
}

func (m *mockClient) SetPrivacy(_ context.Context, update *telegram.PrivacyUpdate) error {
	m.lastPrivacyUpdate = update

	return m.err
}

func (m *mockClient) GetMessageLink(_ context.Context, peer telegram.InputPeer, _ int, thread bool) (string, error) {
	m.lastPeer = peer
	m.lastThread = thread

	return m.messageLink, m.err
}

func (m *mockClient) GetMessageReadBy(_ context.Context, peer telegram.InputPeer, _ int) ([]telegram.ReadReceipt, error) {
	m.lastPeer = peer

	return m.readReceipts, m.err
}

func (m *mockClient) SendContact(
	_ context.Context, peer telegram.InputPeer, contact telegram.Contact, opts telegram.SendOpts,
) (*telegram.Message, error) {
	m.lastPeer = peer
	m.lastContact = contact
	m.lastSendOpts = opts

	return m.message, m.err
}

func (m *mockClient) GetAllDrafts(_ context.Context) ([]telegram.Draft, error) {
	return m.drafts, m.err
}

func (m *mockClient) DeleteProfilePhoto(_ context.Context) error {
	m.profilePhotoGone = true

	return m.err
}

func (m *mockClient) ListContacts(_ context.Context) ([]telegram.User, error) {
	return m.users, m.err
}

func (m *mockClient) ImportContacts(
	_ context.Context, contacts []telegram.PhoneContact,
) (*telegram.ImportResult, error) {
	m.lastImported = contacts

	return m.importResult, m.err
}

func (m *mockClient) SearchPublic(_ context.Context, query string, limit int) ([]telegram.PeerInfo, error) {
	m.lastQuery = query
	m.lastSearchLimit = limit

	return m.infos, m.err
}

func (m *mockClient) ReorderFolders(_ context.Context, folderIDs []int) error {
	m.lastFolderOrder = folderIDs

	return m.err
}

func (m *mockClient) GetMessageButtons(
	_ context.Context, peer telegram.InputPeer, _ int,
) ([]telegram.MessageButton, error) {
	m.lastPeer = peer

	return m.buttons, m.err
}

func (m *mockClient) PressButton(
	_ context.Context, peer telegram.InputPeer, _, row, column int,
) (*telegram.ButtonPress, error) {
	m.lastPeer = peer
	m.lastPress = [2]int{row, column}

	return m.press, m.err
}

func (m *mockClient) GetBotInfo(_ context.Context, peer telegram.InputPeer) (*telegram.BotInfo, error) {
	m.lastPeer = peer

	return m.botInfo, m.err
}

func (m *mockClient) SendPoll(
	_ context.Context, peer telegram.InputPeer, opts *telegram.PollOpts,
) (*telegram.Message, error) {
	m.lastPeer = peer
	m.lastPollOpts = opts

	return m.message, m.err
}

func (m *mockClient) GetPoll(_ context.Context, peer telegram.InputPeer, _ int) (*telegram.Poll, error) {
	m.lastPeer = peer

	return m.poll, m.err
}

func (m *mockClient) VotePoll(_ context.Context, peer telegram.InputPeer, _ int, indexes []int) error {
	m.lastPeer = peer
	m.lastVote = indexes

	return m.err
}

func (m *mockClient) SendChecklist(
	_ context.Context, peer telegram.InputPeer, list *telegram.NewChecklist, opts telegram.SendOpts,
) (*telegram.Message, error) {
	m.lastPeer = peer
	m.lastNewChecklist = list
	m.lastSendOpts = opts

	return m.message, m.err
}

func (m *mockClient) MarkChecklistTasks(
	_ context.Context, peer telegram.InputPeer, _ int, done, notDone []int,
) error {
	m.lastPeer = peer
	m.lastMarks = [2][]int{done, notDone}

	return m.err
}

func (m *mockClient) AddChecklistTasks(
	_ context.Context, peer telegram.InputPeer, _ int, tasks []string, parseMode string,
) ([]telegram.ChecklistTask, error) {
	m.lastPeer = peer
	m.lastAddedTasks = tasks
	m.lastParseMode = parseMode

	return m.checklist.Tasks, m.err
}

func (m *mockClient) EditChecklist(
	_ context.Context, peer telegram.InputPeer, _ int, edit *telegram.ChecklistEdit,
) (*telegram.Checklist, error) {
	m.lastPeer = peer
	m.lastChecklistEdit = edit

	return &m.checklist, m.err
}

func (m *mockClient) BanMember(_ context.Context, group, user telegram.InputPeer, untilDate int, unban bool) error {
	m.lastBan = [2]telegram.InputPeer{group, user}
	m.lastBanUntil = untilDate
	m.lastUnban = unban

	return m.err
}

func (m *mockClient) CheckInvite(_ context.Context, link string) (*telegram.InviteInfo, error) {
	m.lastInviteLink = link

	return m.inviteInfo, m.err
}

func (m *mockClient) JoinByInvite(_ context.Context, link string) (*telegram.PeerInfo, error) {
	m.lastInviteLink = link

	return m.info, m.err
}

func (m *mockClient) UpgradeToSupergroup(_ context.Context, peer telegram.InputPeer) (*telegram.PeerInfo, error) {
	m.lastPeer = peer

	return m.info, m.err
}

func (m *mockClient) SetForum(_ context.Context, peer telegram.InputPeer, enabled bool) error {
	m.lastPeer = peer
	m.lastForum = &enabled

	return m.err
}

func (m *mockClient) GetAdminLog(
	_ context.Context, peer telegram.InputPeer, opts telegram.AdminLogOpts,
) ([]telegram.AdminLogEvent, error) {
	m.lastPeer = peer
	m.lastAdminLog = opts

	return m.adminLog, m.err
}

func (m *mockClient) DeleteChatPhoto(_ context.Context, peer telegram.InputPeer) error {
	m.lastPeer = peer
	m.photoDeleted = true

	return m.err
}

func (m *mockClient) SetChatUsername(_ context.Context, peer telegram.InputPeer, username string) error {
	m.lastPeer = peer
	m.lastUsername = &username

	return m.err
}

func (m *mockClient) DeleteForumTopic(_ context.Context, peer telegram.InputPeer, topicID int) error {
	m.lastPeer = peer
	m.deletedTopic = topicID

	return m.err
}

func (m *mockClient) CreateFolderLink(
	_ context.Context, folderID int, title string, peers []telegram.InputPeer,
) (*telegram.FolderLink, error) {
	m.folderLinkWrites = append(m.folderLinkWrites, fmt.Sprintf("create %d %q", folderID, title))
	m.folderLinkPeers = peers

	return &telegram.FolderLink{Link: "https://t.me/addlist/abc", Title: title, Peers: peers}, m.err
}

func (m *mockClient) ListFolderLinks(context.Context, int) ([]telegram.FolderLink, error) {
	return m.folderLinks, m.err
}

func (m *mockClient) EditFolderLink(
	_ context.Context, folderID int, link string, title *string, peers []telegram.InputPeer,
) (*telegram.FolderLink, error) {
	name := "kept"
	if title != nil {
		name = strconv.Quote(*title)
	}

	m.folderLinkWrites = append(m.folderLinkWrites, fmt.Sprintf("edit %d %s %s", folderID, link, name))
	m.folderLinkPeers = peers

	return &telegram.FolderLink{Link: "https://t.me/addlist/abc", Peers: peers}, m.err
}

func (m *mockClient) RevokeFolderLink(_ context.Context, folderID int, link string) error {
	m.folderLinkWrites = append(m.folderLinkWrites, fmt.Sprintf("revoke %d %s", folderID, link))

	return m.err
}

// CheckFolderLink answers with folderInvites in turn; once they run out it
// fails. m.err fails only the call after it, so a join can fail on its own.
func (m *mockClient) CheckFolderLink(context.Context, string) (*telegram.FolderInvite, error) {
	if len(m.folderInvites) == 0 {
		return nil, errors.New("no invite scripted")
	}

	invite := m.folderInvites[0]
	m.folderInvites = m.folderInvites[1:]

	return invite, nil
}

func (m *mockClient) JoinFolderLink(_ context.Context, link string, peers []telegram.InputPeer) (int, error) {
	m.folderLinkWrites = append(m.folderLinkWrites, "join "+link)
	m.folderLinkPeers = peers

	return m.joinedFolderID, m.err
}

func (m *mockClient) LeaveFolder(_ context.Context, folderID int, leave []telegram.InputPeer) error {
	m.folderLinkWrites = append(m.folderLinkWrites, fmt.Sprintf("leave %d", folderID))
	m.folderLinkPeers = leave

	return m.err
}
