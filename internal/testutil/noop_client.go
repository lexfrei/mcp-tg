// Package testutil provides test utilities for the mcp-tg project.
package testutil

import (
	"context"
	"time"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

// NoopClient implements telegram.Client returning zero values for all methods.
// Used for registration sanity checks in tests.
type NoopClient struct{}

func (NoopClient) ResolvePeer(_ context.Context, _ string) (telegram.InputPeer, error) {
	return telegram.InputPeer{}, nil
}

func (NoopClient) GetMessages(_ context.Context, _ telegram.InputPeer, _ []int) ([]telegram.Message, error) {
	return nil, nil
}

//nolint:gocritic // unnamedResult: a named (msgs, total, hasMore, err) tuple adds no clarity.
func (NoopClient) GetHistory(
	_ context.Context, _ telegram.InputPeer, _ telegram.HistoryOpts,
) ([]telegram.Message, int, bool, error) {
	return nil, 0, false, nil
}

//nolint:gocritic // unnamedResult: a named (msgs, total, hasMore, err) tuple adds no clarity.
func (NoopClient) GetTopicMessages(
	_ context.Context, _ telegram.InputPeer, _ int, _ telegram.HistoryOpts,
) ([]telegram.Message, int, bool, error) {
	return nil, 0, false, nil
}

func (NoopClient) GetNewestPage(context.Context, telegram.InputPeer, int) (telegram.NewestPage, error) {
	return telegram.NewestPage{}, nil
}

func (NoopClient) GetPageAfter(context.Context, telegram.InputPeer, int, int) (telegram.PageAfter, error) {
	return telegram.PageAfter{}, nil
}

func (NoopClient) SearchMessages(
	_ context.Context, _ telegram.InputPeer, _ string, _ telegram.SearchOpts,
) ([]telegram.Message, int, error) {
	return nil, 0, nil
}

func (NoopClient) SendMessage(_ context.Context, _ telegram.InputPeer, _ string, _ telegram.SendOpts) (*telegram.Message, error) {
	return &telegram.Message{}, nil
}

func (NoopClient) EditMessage(_ context.Context, _ telegram.InputPeer, _ int, _, _ string, _ bool) (*telegram.Message, error) {
	return &telegram.Message{}, nil
}

func (NoopClient) DeleteMessages(_ context.Context, _ telegram.InputPeer, _ []int, _ bool) error {
	return nil
}

func (NoopClient) DeleteScheduledMessages(_ context.Context, _ telegram.InputPeer, _ []int) (int, error) {
	return 0, nil
}

func (NoopClient) ForwardMessages(
	_ context.Context, _, _ telegram.InputPeer, _ []int, _ *telegram.InputPeer,
) ([]telegram.Message, error) {
	return nil, nil
}

func (NoopClient) PinMessage(_ context.Context, _ telegram.InputPeer, _ int, _ bool) error {
	return nil
}

func (NoopClient) SendReaction(_ context.Context, _ telegram.InputPeer, _ int, _ telegram.ReactionOpts) error {
	return nil
}

func (NoopClient) MarkRead(_ context.Context, _ telegram.InputPeer, _ int) error {
	return nil
}

func (NoopClient) TranscribeAudio(
	_ context.Context, _ telegram.InputPeer, _ int, _ time.Duration,
) (*telegram.Transcription, error) {
	return &telegram.Transcription{}, nil
}

func (NoopClient) SendFile(_ context.Context, _ telegram.InputPeer, _, _ string, _ telegram.SendOpts) (*telegram.Message, error) {
	return &telegram.Message{}, nil
}

func (NoopClient) SendAlbum(
	_ context.Context, _ telegram.InputPeer, _ []string, _ string, _ telegram.SendOpts,
) ([]telegram.Message, error) {
	return nil, nil
}

func (NoopClient) DownloadMedia(_ context.Context, _ telegram.InputPeer, _ int, _ string, _ telegram.DownloadOpts) (string, error) {
	return "", nil
}

func (NoopClient) UploadFile(_ context.Context, _ string, _ telegram.UploadOpts) (*telegram.UploadedFile, error) {
	return &telegram.UploadedFile{}, nil
}

func (NoopClient) GetDialogs(_ context.Context, _ telegram.DialogOpts) ([]telegram.Dialog, error) {
	return nil, nil
}

func (NoopClient) SearchDialogs(_ context.Context, _ string) ([]telegram.Dialog, error) {
	return nil, nil
}

func (NoopClient) GetPeerInfo(_ context.Context, _ telegram.InputPeer) (*telegram.PeerInfo, error) {
	return &telegram.PeerInfo{}, nil
}

func (NoopClient) GetContact(_ context.Context, _ telegram.InputPeer) (*telegram.User, error) {
	return &telegram.User{}, nil
}

func (NoopClient) SearchContacts(_ context.Context, _ string, _ int) (telegram.ContactPage, error) {
	return telegram.ContactPage{}, nil
}

func (NoopClient) GetGroupInfo(_ context.Context, _ telegram.InputPeer) (*telegram.GroupInfo, error) {
	return &telegram.GroupInfo{}, nil
}

func (NoopClient) JoinGroup(_ context.Context, _ telegram.InputPeer) error  { return nil }
func (NoopClient) LeaveGroup(_ context.Context, _ telegram.InputPeer) error { return nil }

func (NoopClient) RenameGroup(_ context.Context, _ telegram.InputPeer, _ string) error {
	return nil
}

func (NoopClient) AddGroupMember(_ context.Context, _, _ telegram.InputPeer) error    { return nil }
func (NoopClient) RemoveGroupMember(_ context.Context, _, _ telegram.InputPeer) error { return nil }

func (NoopClient) GetInviteLink(_ context.Context, _ telegram.InputPeer) (string, error) {
	return "", nil
}

func (NoopClient) CreateInviteLink(
	_ context.Context, _ telegram.InputPeer, _ telegram.InviteLinkOpts,
) (*telegram.InviteLink, error) {
	return &telegram.InviteLink{}, nil
}

func (NoopClient) ListInviteLinks(
	_ context.Context, _ telegram.InputPeer, _ bool, _ int,
) ([]telegram.InviteLink, int, error) {
	return nil, 0, nil
}

func (NoopClient) RevokeInviteLink(_ context.Context, _ telegram.InputPeer, _ string) (string, error) {
	return "", nil
}

func (NoopClient) CreateChat(_ context.Context, _ string, _ []telegram.InputPeer, _ bool) (*telegram.PeerInfo, []int64, error) {
	return &telegram.PeerInfo{}, nil, nil
}

func (NoopClient) ArchiveChat(_ context.Context, _ telegram.InputPeer, _ bool) error { return nil }
func (NoopClient) MuteChat(_ context.Context, _ telegram.InputPeer, _ int) error     { return nil }
func (NoopClient) DeleteChat(_ context.Context, _ telegram.InputPeer) error          { return nil }

func (NoopClient) SetChatPhoto(_ context.Context, _ telegram.InputPeer, _ string) error { return nil }

func (NoopClient) SetChatAbout(_ context.Context, _ telegram.InputPeer, _ string) error { return nil }

func (NoopClient) GetChatAdmins(_ context.Context, _ telegram.InputPeer) ([]telegram.User, error) {
	return nil, nil
}

func (NoopClient) SetChatPermissions(_ context.Context, _ telegram.InputPeer, _ telegram.ChatPermissions) error {
	return nil
}

func (NoopClient) GetSelf(_ context.Context) (*telegram.User, error) { return &telegram.User{}, nil }

func (NoopClient) GetUser(_ context.Context, _ telegram.InputPeer) (*telegram.User, error) {
	return &telegram.User{}, nil
}

func (NoopClient) GetUserPhotos(_ context.Context, _ telegram.InputPeer, _ int) ([]telegram.Photo, error) {
	return nil, nil
}

func (NoopClient) SetProfileName(_ context.Context, _, _ string) error             { return nil }
func (NoopClient) SetProfileBio(_ context.Context, _ string) error                 { return nil }
func (NoopClient) SetProfilePhoto(_ context.Context, _ string) error               { return nil }
func (NoopClient) BlockUser(_ context.Context, _ telegram.InputPeer, _ bool) error { return nil }

func (NoopClient) GetCommonChats(_ context.Context, _ telegram.InputPeer) ([]telegram.PeerInfo, error) {
	return nil, nil
}

func (NoopClient) GetForumTopics(_ context.Context, _ telegram.InputPeer, _ telegram.TopicOpts) ([]telegram.ForumTopic, error) {
	return nil, nil
}

func (NoopClient) SearchStickerSets(_ context.Context, _ telegram.StickerKind, _ string) ([]telegram.StickerSet, error) {
	return nil, nil
}

func (NoopClient) ListStickerSets(_ context.Context, _ telegram.StickerKind, _ bool) ([]telegram.StickerSet, error) {
	return nil, nil
}

func (NoopClient) SearchCustomEmoji(_ context.Context, _ telegram.CustomEmojiSearch) (telegram.CustomEmojiPage, error) {
	return telegram.CustomEmojiPage{}, nil
}

func (NoopClient) GetCustomEmoji(_ context.Context, _ []int64) ([]telegram.Sticker, error) {
	return nil, nil
}

func (NoopClient) GetStickerSet(_ context.Context, _ string) (*telegram.StickerSetFull, error) {
	return &telegram.StickerSetFull{}, nil
}

func (NoopClient) SendSticker(
	_ context.Context, _ telegram.InputPeer, _ int64, _ *telegram.InputPeer,
) (*telegram.Message, error) {
	return &telegram.Message{}, nil
}

func (NoopClient) SetDraft(_ context.Context, _ telegram.InputPeer, _, _ string, _ int) error {
	return nil
}
func (NoopClient) ClearDraft(_ context.Context, _ telegram.InputPeer) error { return nil }

func (NoopClient) GetFolders(_ context.Context) ([]telegram.Folder, error) { return nil, nil }

func (NoopClient) CreateFolder(_ context.Context, _ string, _ []telegram.InputPeer) (*telegram.Folder, error) {
	return &telegram.Folder{}, nil
}

func (NoopClient) EditFolder(_ context.Context, _ int, _ string, _ []telegram.InputPeer) error {
	return nil
}

func (NoopClient) DeleteFolder(_ context.Context, _ int) error                        { return nil }
func (NoopClient) SendTyping(_ context.Context, _ telegram.InputPeer, _ string) error { return nil }
func (NoopClient) SetOnlineStatus(_ context.Context, _ bool) error                    { return nil }

func (NoopClient) GetScheduledMessages(_ context.Context, _ telegram.InputPeer) ([]telegram.Message, error) {
	return nil, nil
}

func (NoopClient) SearchGlobal(
	_ context.Context, _ string, _ *telegram.SearchGlobalOpts,
) (telegram.SearchGlobalPage, error) {
	return telegram.SearchGlobalPage{}, nil
}

func (NoopClient) GetBlockedContacts(_ context.Context, _, _ int) (telegram.ContactPage, error) {
	return telegram.ContactPage{}, nil
}

func (NoopClient) GetReactions(
	_ context.Context, _ telegram.InputPeer, _ int, _ int,
) ([]telegram.ReactionUser, error) {
	return nil, nil
}

func (NoopClient) GetGroupMembers(
	_ context.Context, _ telegram.InputPeer, _ string, _ int,
) ([]telegram.User, error) {
	return nil, nil
}

func (NoopClient) GetContactStatuses(_ context.Context) ([]telegram.ContactStatus, error) {
	return nil, nil
}

func (NoopClient) PinDialog(_ context.Context, _ telegram.InputPeer, _ bool) error { return nil }

func (NoopClient) MarkDialogUnread(_ context.Context, _ telegram.InputPeer, _ bool) error { return nil }

func (NoopClient) SetSlowMode(_ context.Context, _ telegram.InputPeer, _ int) error { return nil }

func (NoopClient) CreateForumTopic(
	_ context.Context, _ telegram.InputPeer, _ string, _ *telegram.InputPeer,
) (*telegram.ForumTopic, error) {
	return &telegram.ForumTopic{}, nil
}

func (NoopClient) EditForumTopic(_ context.Context, _ telegram.InputPeer, _ int, _ string) error {
	return nil
}

func (NoopClient) AddContact(_ context.Context, _ telegram.InputPeer, _, _, _ string) error {
	return nil
}

func (NoopClient) DeleteContact(_ context.Context, _ telegram.InputPeer) error { return nil }

func (NoopClient) SetAdmin(
	_ context.Context, _, _ telegram.InputPeer, _ telegram.AdminRights, _ string,
) error {
	return nil
}

func (NoopClient) DeleteHistory(_ context.Context, _ telegram.InputPeer, _ bool) error { return nil }

func (NoopClient) ClearAllDrafts(_ context.Context) error { return nil }

func (NoopClient) GetSendAs(_ context.Context, _ telegram.InputPeer) ([]telegram.SendAsOption, error) {
	return nil, nil
}

func (NoopClient) SetDefaultSendAs(_ context.Context, _ telegram.InputPeer, _ *telegram.InputPeer) error {
	return nil
}

func (NoopClient) SendVoice(
	_ context.Context, _ telegram.InputPeer, _ string, _ *telegram.VoiceOpts,
) (*telegram.Message, error) {
	return &telegram.Message{}, nil
}

func (NoopClient) GetMediaInfo(_ context.Context, _ telegram.InputPeer, _ int) (*telegram.MediaInfo, error) {
	return &telegram.MediaInfo{}, nil
}

func (NoopClient) ViewMedia(_ context.Context, _ telegram.InputPeer, _, _ int) (*telegram.ViewedImage, error) {
	return &telegram.ViewedImage{MimeType: "image/jpeg"}, nil
}

func (NoopClient) InlineQuery(
	_ context.Context, _, _ telegram.InputPeer, _, _ string,
) (*telegram.InlineResults, error) {
	return &telegram.InlineResults{}, nil
}

func (NoopClient) SendInlineResult(
	_ context.Context, _ telegram.InputPeer, _ int64, _ string, _ telegram.SendOpts,
) (*telegram.Message, error) {
	return &telegram.Message{}, nil
}

func (NoopClient) UnpinAllMessages(_ context.Context, _ telegram.InputPeer, _ int) error {
	return nil
}

func (NoopClient) GetMessageLink(_ context.Context, _ telegram.InputPeer, _ int, _ bool) (string, error) {
	return "", nil
}

func (NoopClient) GetMessageReadBy(_ context.Context, _ telegram.InputPeer, _ int) ([]telegram.ReadReceipt, error) {
	return nil, nil
}

func (NoopClient) SendContact(
	_ context.Context, _ telegram.InputPeer, _ telegram.Contact, _ telegram.SendOpts,
) (*telegram.Message, error) {
	return &telegram.Message{}, nil
}

func (NoopClient) GetAllDrafts(_ context.Context) ([]telegram.Draft, error) {
	return nil, nil
}

func (NoopClient) GetPrivacy(_ context.Context, key string) (*telegram.PrivacySetting, error) {
	return &telegram.PrivacySetting{Key: key, Value: telegram.PrivacyEverybody}, nil
}

func (NoopClient) SetPrivacy(_ context.Context, _ *telegram.PrivacyUpdate) error {
	return nil
}

func (NoopClient) DeleteProfilePhoto(_ context.Context) error {
	return nil
}

func (NoopClient) ListContacts(_ context.Context) ([]telegram.User, error) {
	return nil, nil
}

func (NoopClient) ImportContacts(_ context.Context, _ []telegram.PhoneContact) (*telegram.ImportResult, error) {
	return &telegram.ImportResult{}, nil
}

func (NoopClient) SearchPublic(_ context.Context, _ string, _ int) ([]telegram.PeerInfo, error) {
	return nil, nil
}

func (NoopClient) ReorderFolders(_ context.Context, _ []int) error {
	return nil
}

func (NoopClient) GetMessageButtons(_ context.Context, _ telegram.InputPeer, _ int) ([]telegram.MessageButton, error) {
	return nil, nil
}

func (NoopClient) PressButton(_ context.Context, _ telegram.InputPeer, _, _, _ int) (*telegram.ButtonPress, error) {
	return &telegram.ButtonPress{}, nil
}

func (NoopClient) GetBotInfo(_ context.Context, _ telegram.InputPeer) (*telegram.BotInfo, error) {
	return &telegram.BotInfo{}, nil
}

func (NoopClient) SendPoll(_ context.Context, _ telegram.InputPeer, _ *telegram.PollOpts) (*telegram.Message, error) {
	return &telegram.Message{}, nil
}

func (NoopClient) GetPoll(_ context.Context, _ telegram.InputPeer, _ int) (*telegram.Poll, error) {
	return &telegram.Poll{}, nil
}

func (NoopClient) VotePoll(_ context.Context, _ telegram.InputPeer, _ int, _ []int) error {
	return nil
}

func (NoopClient) SendChecklist(
	_ context.Context, _ telegram.InputPeer, _ *telegram.NewChecklist, _ telegram.SendOpts,
) (*telegram.Message, error) {
	return &telegram.Message{}, nil
}

func (NoopClient) MarkChecklistTasks(_ context.Context, _ telegram.InputPeer, _ int, _, _ []int) error {
	return nil
}

func (NoopClient) AddChecklistTasks(
	_ context.Context, _ telegram.InputPeer, _ int, _ []string, _ string,
) ([]telegram.ChecklistTask, error) {
	return nil, nil
}

func (NoopClient) EditChecklist(
	_ context.Context, _ telegram.InputPeer, _ int, _ *telegram.ChecklistEdit,
) (*telegram.Checklist, error) {
	return &telegram.Checklist{}, nil
}

func (NoopClient) BanMember(_ context.Context, _, _ telegram.InputPeer, _ int, _ bool) error {
	return nil
}

func (NoopClient) CheckInvite(_ context.Context, _ string) (*telegram.InviteInfo, error) {
	return &telegram.InviteInfo{}, nil
}

func (NoopClient) JoinByInvite(_ context.Context, _ string) (*telegram.PeerInfo, error) {
	return &telegram.PeerInfo{}, nil
}

func (NoopClient) UpgradeToSupergroup(_ context.Context, _ telegram.InputPeer) (*telegram.PeerInfo, error) {
	return &telegram.PeerInfo{}, nil
}

func (NoopClient) SetForum(_ context.Context, _ telegram.InputPeer, _ bool) error {
	return nil
}

func (NoopClient) GetAdminLog(
	_ context.Context, _ telegram.InputPeer, _ telegram.AdminLogOpts,
) ([]telegram.AdminLogEvent, error) {
	return nil, nil
}

func (NoopClient) DeleteChatPhoto(_ context.Context, _ telegram.InputPeer) error {
	return nil
}

func (NoopClient) SetChatUsername(_ context.Context, _ telegram.InputPeer, _ string) error {
	return nil
}

func (NoopClient) DeleteForumTopic(_ context.Context, _ telegram.InputPeer, _ int) error {
	return nil
}

func (NoopClient) CreateFolderLink(_ context.Context, _ int, _ string, _ []telegram.InputPeer) (*telegram.FolderLink, error) {
	return &telegram.FolderLink{}, nil
}

func (NoopClient) ListFolderLinks(_ context.Context, _ int) ([]telegram.FolderLink, error) {
	return nil, nil
}

func (NoopClient) EditFolderLink(
	_ context.Context, _ int, _ string, _ *string, _ []telegram.InputPeer,
) (*telegram.FolderLink, error) {
	return &telegram.FolderLink{}, nil
}

func (NoopClient) RevokeFolderLink(_ context.Context, _ int, _ string) error { return nil }

func (NoopClient) CheckFolderLink(_ context.Context, _ string) (*telegram.FolderInvite, error) {
	return &telegram.FolderInvite{}, nil
}

func (NoopClient) JoinFolderLink(_ context.Context, _ string, _ []telegram.InputPeer) (int, error) {
	return 0, nil
}

func (NoopClient) LeaveFolder(_ context.Context, _ int, _ []telegram.InputPeer) error { return nil }
