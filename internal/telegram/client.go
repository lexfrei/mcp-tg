package telegram

import (
	"context"
	"time"
)

// Client defines the Telegram operations used by MCP tools.
//
//nolint:interfacebloat // composite interface embeds domain-specific sub-interfaces; each is small.
type Client interface {
	MessageClient
	MediaClient
	DialogClient
	ContactClient
	GroupClient
	ChatClient
	UserClient
	TopicClient
	StickerClient
	DraftClient
	FolderClient
	FolderLinkClient
	StatusClient
	SendAsClient
	BotClient
	ChecklistClient
	PeerResolver
}

// MessageClient handles message operations.
//
//nolint:interfacebloat // covers all message-related Telegram RPCs as a cohesive group.
type MessageClient interface {
	GetMessages(ctx context.Context, peer InputPeer, ids []int) ([]Message, error)
	GetHistory(ctx context.Context, peer InputPeer, opts HistoryOpts) ([]Message, int, bool, error)
	GetTopicMessages(ctx context.Context, peer InputPeer, topicID int, opts HistoryOpts) ([]Message, int, bool, error)
	GetNewestPage(ctx context.Context, peer InputPeer, topicID int) (NewestPage, error)
	GetPageAfter(ctx context.Context, peer InputPeer, topicID, after int) (PageAfter, error)
	SearchMessages(ctx context.Context, peer InputPeer, query string, opts SearchOpts) ([]Message, int, error)
	SearchGlobal(ctx context.Context, query string, opts *SearchGlobalOpts) (SearchGlobalPage, error)
	GetScheduledMessages(ctx context.Context, peer InputPeer) ([]Message, error)
	GetReactions(ctx context.Context, peer InputPeer, msgID int, limit int) ([]ReactionUser, error)
	TranscribeAudio(ctx context.Context, peer InputPeer, msgID int, wait time.Duration) (*Transcription, error)
	SendMessage(ctx context.Context, peer InputPeer, text string, opts SendOpts) (*Message, error)
	EditMessage(ctx context.Context, peer InputPeer, msgID int, text string, parseMode string, noWebpage bool) (*Message, error)
	DeleteMessages(ctx context.Context, peer InputPeer, ids []int, revoke bool) error
	DeleteScheduledMessages(ctx context.Context, peer InputPeer, ids []int) (int, error)
	DeleteHistory(ctx context.Context, peer InputPeer, revoke bool) error
	ForwardMessages(ctx context.Context, from, dest InputPeer, ids []int, sendAs *InputPeer) ([]Message, error)
	PinMessage(ctx context.Context, peer InputPeer, msgID int, unpin bool) error
	SendReaction(ctx context.Context, peer InputPeer, msgID int, opts ReactionOpts) error
	MarkRead(ctx context.Context, peer InputPeer, maxID int) error
	UnpinAllMessages(ctx context.Context, peer InputPeer, topicID int) error
	GetMessageLink(ctx context.Context, peer InputPeer, msgID int, thread bool) (string, error)
	GetMessageReadBy(ctx context.Context, peer InputPeer, msgID int) ([]ReadReceipt, error)
	SendContact(ctx context.Context, peer InputPeer, contact Contact, opts SendOpts) (*Message, error)
}

// MediaClient handles file and media operations.
type MediaClient interface {
	SendFile(ctx context.Context, peer InputPeer, path, caption string, opts SendOpts) (*Message, error)
	SendAlbum(ctx context.Context, peer InputPeer, paths []string, caption string, opts SendOpts) ([]Message, error)
	DownloadMedia(ctx context.Context, peer InputPeer, msgID int, outputDir string, opts DownloadOpts) (string, error)
	UploadFile(ctx context.Context, path string, opts UploadOpts) (*UploadedFile, error)
	SendVoice(ctx context.Context, peer InputPeer, path string, opts *VoiceOpts) (*Message, error)
	GetMediaInfo(ctx context.Context, peer InputPeer, msgID int) (*MediaInfo, error)
	ViewMedia(ctx context.Context, peer InputPeer, msgID, maxBytes int) (*ViewedImage, error)
	InlineQuery(ctx context.Context, bot, peer InputPeer, query, offset string) (*InlineResults, error)
	SendInlineResult(ctx context.Context, peer InputPeer, queryID int64, resultID string, opts SendOpts) (*Message, error)
}

// DialogClient handles dialog listing and search.
type DialogClient interface {
	GetDialogs(ctx context.Context, opts DialogOpts) ([]Dialog, error)
	SearchDialogs(ctx context.Context, query string) ([]Dialog, error)
	GetPeerInfo(ctx context.Context, peer InputPeer) (*PeerInfo, error)
	PinDialog(ctx context.Context, peer InputPeer, pinned bool) error
	MarkDialogUnread(ctx context.Context, peer InputPeer, unread bool) error
	SearchPublic(ctx context.Context, query string, limit int) ([]PeerInfo, error)
}

// ContactClient handles contact operations.
type ContactClient interface {
	GetContact(ctx context.Context, peer InputPeer) (*User, error)
	SearchContacts(ctx context.Context, query string, limit int) (ContactPage, error)
	GetBlockedContacts(ctx context.Context, offset, limit int) (ContactPage, error)
	GetContactStatuses(ctx context.Context) ([]ContactStatus, error)
	AddContact(ctx context.Context, peer InputPeer, firstName, lastName, phone string) error
	DeleteContact(ctx context.Context, peer InputPeer) error
	ListContacts(ctx context.Context) ([]User, error)
	ImportContacts(ctx context.Context, contacts []PhoneContact) (*ImportResult, error)
}

// GroupClient handles group-specific operations.
//
//nolint:interfacebloat // covers all group-related Telegram RPCs as a cohesive group.
type GroupClient interface {
	GetGroupInfo(ctx context.Context, peer InputPeer) (*GroupInfo, error)
	GetGroupMembers(ctx context.Context, peer InputPeer, filter string, limit int) ([]User, error)
	JoinGroup(ctx context.Context, peer InputPeer) error
	LeaveGroup(ctx context.Context, peer InputPeer) error
	RenameGroup(ctx context.Context, peer InputPeer, title string) error
	AddGroupMember(ctx context.Context, group, user InputPeer) error
	RemoveGroupMember(ctx context.Context, group, user InputPeer) error
	SetAdmin(ctx context.Context, group, user InputPeer, rights AdminRights, rank string) error
	SetSlowMode(ctx context.Context, peer InputPeer, seconds int) error
	GetInviteLink(ctx context.Context, peer InputPeer) (string, error)
	CreateInviteLink(ctx context.Context, peer InputPeer, opts InviteLinkOpts) (*InviteLink, error)
	ListInviteLinks(ctx context.Context, peer InputPeer, revoked bool, limit int) ([]InviteLink, int, error)
	RevokeInviteLink(ctx context.Context, peer InputPeer, link string) (string, error)
	BanMember(ctx context.Context, group, user InputPeer, untilDate int, unban bool) error
	CheckInvite(ctx context.Context, link string) (*InviteInfo, error)
	JoinByInvite(ctx context.Context, link string) (*PeerInfo, error)
	UpgradeToSupergroup(ctx context.Context, peer InputPeer) (*PeerInfo, error)
	SetForum(ctx context.Context, peer InputPeer, enabled bool) error
	GetAdminLog(ctx context.Context, peer InputPeer, opts AdminLogOpts) ([]AdminLogEvent, error)
}

// ChatClient handles chat management operations.
type ChatClient interface {
	CreateChat(ctx context.Context, title string, users []InputPeer, isChannel bool) (*PeerInfo, []int64, error)
	ArchiveChat(ctx context.Context, peer InputPeer, archive bool) error
	MuteChat(ctx context.Context, peer InputPeer, muteUntil int) error
	DeleteChat(ctx context.Context, peer InputPeer) error
	SetChatPhoto(ctx context.Context, peer InputPeer, path string) error
	SetChatAbout(ctx context.Context, peer InputPeer, about string) error
	GetChatAdmins(ctx context.Context, peer InputPeer) ([]User, error)
	SetChatPermissions(ctx context.Context, peer InputPeer, perms ChatPermissions) error
	DeleteChatPhoto(ctx context.Context, peer InputPeer) error
	SetChatUsername(ctx context.Context, peer InputPeer, username string) error
}

// UserClient handles user and profile operations.
//
//nolint:interfacebloat // covers all user, profile and privacy RPCs as a cohesive group.
type UserClient interface {
	GetSelf(ctx context.Context) (*User, error)
	GetUser(ctx context.Context, peer InputPeer) (*User, error)
	GetUserPhotos(ctx context.Context, peer InputPeer, limit int) ([]Photo, error)
	SetProfileName(ctx context.Context, firstName, lastName string) error
	SetProfileBio(ctx context.Context, bio string) error
	SetProfilePhoto(ctx context.Context, path string) error
	BlockUser(ctx context.Context, peer InputPeer, block bool) error
	GetCommonChats(ctx context.Context, peer InputPeer) ([]PeerInfo, error)
	GetPrivacy(ctx context.Context, key string) (*PrivacySetting, error)
	SetPrivacy(ctx context.Context, update *PrivacyUpdate) error
	DeleteProfilePhoto(ctx context.Context) error
}

// TopicClient handles forum topic operations.
type TopicClient interface {
	GetForumTopics(ctx context.Context, peer InputPeer, opts TopicOpts) ([]ForumTopic, error)
	CreateForumTopic(ctx context.Context, peer InputPeer, title string, sendAs *InputPeer) (*ForumTopic, error)
	EditForumTopic(ctx context.Context, peer InputPeer, topicID int, title string) error
	DeleteForumTopic(ctx context.Context, peer InputPeer, topicID int) error
}

// StickerClient handles sticker operations.
type StickerClient interface {
	SearchStickerSets(ctx context.Context, kind StickerKind, query string) ([]StickerSet, error)
	ListStickerSets(ctx context.Context, kind StickerKind, featured bool) ([]StickerSet, error)
	SearchCustomEmoji(ctx context.Context, search CustomEmojiSearch) (CustomEmojiPage, error)
	GetCustomEmoji(ctx context.Context, ids []int64) ([]Sticker, error)
	GetStickerSet(ctx context.Context, name string) (*StickerSetFull, error)
	SendSticker(ctx context.Context, peer InputPeer, stickerFileID int64, sendAs *InputPeer) (*Message, error)
}

// DraftClient handles draft message operations.
type DraftClient interface {
	SetDraft(ctx context.Context, peer InputPeer, text, parseMode string, replyTo int) error
	ClearDraft(ctx context.Context, peer InputPeer) error
	ClearAllDrafts(ctx context.Context) error
	GetAllDrafts(ctx context.Context) ([]Draft, error)
}

// FolderClient handles chat folder operations.
type FolderClient interface {
	GetFolders(ctx context.Context) ([]Folder, error)
	CreateFolder(ctx context.Context, title string, peers []InputPeer) (*Folder, error)
	EditFolder(ctx context.Context, folderID int, title string, peers []InputPeer) error
	DeleteFolder(ctx context.Context, folderID int) error
	ReorderFolders(ctx context.Context, folderIDs []int) error
}

// FolderLinkClient handles folder invite links and the shared folders behind them.
type FolderLinkClient interface {
	CreateFolderLink(ctx context.Context, folderID int, title string, peers []InputPeer) (*FolderLink, error)
	ListFolderLinks(ctx context.Context, folderID int) ([]FolderLink, error)
	EditFolderLink(ctx context.Context, folderID int, link string, title *string, peers []InputPeer) (*FolderLink, error)
	RevokeFolderLink(ctx context.Context, folderID int, link string) error
	CheckFolderLink(ctx context.Context, link string) (*FolderInvite, error)
	JoinFolderLink(ctx context.Context, link string, peers []InputPeer) (int, error)
	LeaveFolder(ctx context.Context, folderID int, leave []InputPeer) error
}

// StatusClient handles presence and typing operations.
type StatusClient interface {
	SendTyping(ctx context.Context, peer InputPeer, action string) error
	SetOnlineStatus(ctx context.Context, online bool) error
}

// SendAsClient handles the identities an account may post under.
type SendAsClient interface {
	GetSendAs(ctx context.Context, peer InputPeer) ([]SendAsOption, error)
	SetDefaultSendAs(ctx context.Context, peer InputPeer, sendAs *InputPeer) error
}

// BotClient handles what bots attach to messages: keyboards and polls.
type BotClient interface {
	GetMessageButtons(ctx context.Context, peer InputPeer, msgID int) ([]MessageButton, error)
	PressButton(ctx context.Context, peer InputPeer, msgID, row, column int) (*ButtonPress, error)
	GetBotInfo(ctx context.Context, peer InputPeer) (*BotInfo, error)
	SendPoll(ctx context.Context, peer InputPeer, opts *PollOpts) (*Message, error)
	GetPoll(ctx context.Context, peer InputPeer, msgID int) (*Poll, error)
	VotePoll(ctx context.Context, peer InputPeer, msgID int, indexes []int) error
}

// ChecklistClient writes checklists; a read of the message returns one.
type ChecklistClient interface {
	SendChecklist(ctx context.Context, peer InputPeer, list *NewChecklist, opts SendOpts) (*Message, error)
	MarkChecklistTasks(ctx context.Context, peer InputPeer, msgID int, done, notDone []int) error
	AddChecklistTasks(ctx context.Context, peer InputPeer, msgID int, tasks []string, parseMode string) ([]ChecklistTask, error)
	EditChecklist(ctx context.Context, peer InputPeer, msgID int, edit *ChecklistEdit) (*Checklist, error)
}

// PeerResolver resolves string identifiers to InputPeer.
type PeerResolver interface {
	ResolvePeer(ctx context.Context, identifier string) (InputPeer, error)
}
