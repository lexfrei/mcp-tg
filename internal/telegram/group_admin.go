package telegram

import (
	"cmp"
	"context"
	"strconv"
	"strings"
	"unicode"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
)

// maxTopicDeleteRounds bounds DeleteForumTopic's batch loop. The server
// deletes a topic's history in batches and reports a non-zero offset while
// some is left, so the loop repeats the call; the bound keeps a server that
// never reports zero from turning one tool call into an endless one.
const maxTopicDeleteRounds = 1000

// ErrChannelOnly is returned for an operation Telegram offers only on
// channels and supergroups.
var ErrChannelOnly = errors.New("this works only for channels and supergroups")

// ErrChannelHistory is returned when deleting a whole history is asked of a
// channel or supergroup. Telegram has channels.deleteHistory for those, which
// nothing here calls.
var ErrChannelHistory = errors.New("deleting the whole history works only for private chats and basic groups")

// ErrBasicGroupOnly is returned when a supergroup upgrade is asked of
// something that is not a basic group.
var ErrBasicGroupOnly = errors.New("only a basic group can be upgraded to a supergroup")

// ErrJoinNeedsWebView is returned when joining a public channel answers
// with a web view instead of a join.
var ErrJoinNeedsWebView = errors.New("not joined: this channel needs a step confirmed in an official Telegram app")

// ErrInviteNeedsWebView is returned when an invite link leads to a paid
// subscription, which can only be joined through the bot's web view.
var ErrInviteNeedsWebView = errors.New("this invite link needs a paid subscription confirmed in an official Telegram app")

// ErrNotAGroup is returned when a chat operation is asked of something that
// is neither a basic group nor a channel or supergroup. A positive numeric ID
// resolves to a user, so the text says how to write a group's and a channel's.
var ErrNotAGroup = errors.New("this works only for groups and channels; a positive numeric ID names a user, " +
	"so pass a basic group as -N and a channel or supergroup as -100N, as their [group:...] and [channel:...] labels print them")

// ErrNoChatInReply is returned when an updates envelope that must name a chat
// carries none.
var ErrNoChatInReply = errors.New("the reply names no chat")

// ErrTopicDeleteIncomplete is returned when a topic still has history after
// maxTopicDeleteRounds batches.
var ErrTopicDeleteIncomplete = errors.New("the topic still has messages after the maximum number of delete rounds")

// InviteInfo describes the chat behind an invite link.
type InviteInfo struct {
	Title             string    `json:"title"`
	About             string    `json:"about,omitempty"`
	Type              string    `json:"type"`
	ParticipantsCount int       `json:"participantsCount,omitempty"`
	RequestNeeded     bool      `json:"requestNeeded,omitempty"`
	AlreadyJoined     bool      `json:"alreadyJoined"`
	Peer              InputPeer `json:"peer,omitzero"`
}

// AdminLogEvent is one entry of a channel's or supergroup's admin log.
//
// ID is a decimal string, not a number: event IDs are 64-bit, and a client
// that parses JSON numbers as float64 (JavaScript's JSON.parse) rounds one
// above 2^53, so a maxId copied from it would page from the wrong event.
// The field is a string rather than an int64 with the ",string" option
// because the tool's output schema is inferred from the Go type, and go-sdk
// validates every result against it: ",string" would advertise an integer
// and fail each result that carries a string.
type AdminLogEvent struct {
	ID     string `json:"id"`
	Date   int    `json:"date"`
	UserID int64  `json:"userId"`
	Action string `json:"action"`
	Detail string `json:"detail,omitempty" jsonschema:"What changed; for a message, its text, or its type such as photo when it has no text"`
}

// AdminLogOpts filters an admin log read.
type AdminLogOpts struct {
	Query string
	Limit int
	MaxID int64
}

// BanMember bans a user from a channel or supergroup until untilDate (0:
// forever), or lifts the ban when unban is set. Basic groups have no bans;
// tg_groups_members_remove is the only way out there.
func (w *Wrapper) BanMember(ctx context.Context, group, user InputPeer, untilDate int, unban bool) error {
	if group.Type != PeerChannel {
		return ErrChannelOnly
	}

	rights := tg.ChatBannedRights{UntilDate: untilDate}
	if !unban {
		rights.SetViewMessages(true)
	}

	_, err := w.api.ChannelsEditBanned(ctx, &tg.ChannelsEditBannedRequest{
		Channel:      InputChannelFromPeer(group),
		Participant:  InputPeerToTG(user),
		BannedRights: rights,
	})
	if err != nil {
		return errors.Wrap(err, "editing ban")
	}

	return nil
}

// CheckInvite reads the chat behind an invite link without joining it.
func (w *Wrapper) CheckInvite(ctx context.Context, link string) (*InviteInfo, error) {
	invite, err := w.api.MessagesCheckChatInvite(ctx, inviteHash(link))
	if err != nil {
		return nil, errors.Wrap(err, "checking invite link")
	}

	return inviteInfo(invite), nil
}

// JoinByInvite joins the chat behind a private invite link and returns it.
func (w *Wrapper) JoinByInvite(ctx context.Context, link string) (*PeerInfo, error) {
	// USER_ALREADY_PARTICIPANT and INVITE_REQUEST_SENT come back as the
	// error they are: the tool layer turns each into the state it states
	// (alreadyDone), like every other already-done refusal.
	result, err := w.api.MessagesImportChatInvite(ctx, inviteHash(link))
	if err != nil {
		return nil, errors.Wrap(err, "joining by invite link")
	}

	joined, ok := result.(*tg.MessagesChatInviteJoinResultOk)
	if !ok {
		return nil, ErrInviteNeedsWebView
	}

	chat, found := firstChat(joined.Updates)
	if !found {
		return nil, errors.Wrap(ErrNoChatInReply, "the join succeeded; find the chat in the dialog list")
	}

	return chat, nil
}

// UpgradeToSupergroup migrates a basic group into a new supergroup and
// returns the supergroup. The basic group stops accepting messages.
func (w *Wrapper) UpgradeToSupergroup(ctx context.Context, peer InputPeer) (*PeerInfo, error) {
	if peer.Type != PeerChat {
		return nil, ErrBasicGroupOnly
	}

	updates, err := w.api.MessagesMigrateChat(ctx, peer.ID)
	if err != nil {
		return nil, errors.Wrap(err, "upgrading to supergroup")
	}

	// The new supergroup is reported only to this attempt, so a reply that
	// does not name it must say so rather than report an empty success.
	channel, found := migratedChannel(updates, peer.ID)
	if !found {
		return nil, errors.Wrap(ErrNoChatInReply, "the group was upgraded; find the new supergroup in the dialog list")
	}

	w.cache.Store(channel.Peer)

	return channel, nil
}

// SetForum turns forum topics on or off in a supergroup.
func (w *Wrapper) SetForum(ctx context.Context, peer InputPeer, enabled bool) error {
	if peer.Type != PeerChannel {
		return ErrChannelOnly
	}

	_, err := w.api.ChannelsToggleForum(ctx, &tg.ChannelsToggleForumRequest{
		Channel: InputChannelFromPeer(peer),
		Enabled: enabled,
	})
	if err != nil {
		return errors.Wrap(err, "toggling forum")
	}

	return nil
}

// DeleteForumTopic deletes a forum topic with all its messages.
func (w *Wrapper) DeleteForumTopic(ctx context.Context, peer InputPeer, topicID int) error {
	err := w.checkInChat(ctx, peer, topicID)
	if err != nil {
		return err
	}

	req := &tg.MessagesDeleteTopicHistoryRequest{Peer: InputPeerToTG(peer), TopMsgID: topicID}

	for round := range maxTopicDeleteRounds {
		result, err := w.api.MessagesDeleteTopicHistory(ctx, req)
		if err != nil {
			return RoundError(err, round, "deleting forum topic")
		}

		if result.Offset <= 0 {
			return nil
		}
	}

	return ErrTopicDeleteIncomplete
}

// GetAdminLog reads the recent admin actions of a channel or supergroup,
// newest first.
func (w *Wrapper) GetAdminLog(ctx context.Context, peer InputPeer, opts AdminLogOpts) ([]AdminLogEvent, error) {
	if peer.Type != PeerChannel {
		return nil, ErrChannelOnly
	}

	result, err := w.api.ChannelsGetAdminLog(ctx, &tg.ChannelsGetAdminLogRequest{
		Channel: InputChannelFromPeer(peer),
		Q:       opts.Query,
		MaxID:   opts.MaxID,
		Limit:   opts.Limit,
	})
	if err != nil {
		return nil, errors.Wrap(err, "reading admin log")
	}

	w.cachePeersOf(result.Chats, result.Users)

	events := make([]AdminLogEvent, 0, len(result.Events))
	for _, event := range result.Events {
		events = append(events, AdminLogEvent{
			ID:     strconv.FormatInt(event.ID, 10),
			Date:   event.Date,
			UserID: event.UserID,
			Action: adminLogActionName(event.Action),
			Detail: adminLogDetail(event.Action),
		})
	}

	return events, nil
}

// requireGroup refuses a peer that is neither a basic group nor a channel.
// The basic-group requests take a bare chat ID, so a user's ID would name
// whichever basic group shares it.
func requireGroup(peer InputPeer) error {
	if peer.Type != PeerChat && peer.Type != PeerChannel {
		return ErrNotAGroup
	}

	return nil
}

// DeleteChatPhoto removes the photo of a group or channel.
func (w *Wrapper) DeleteChatPhoto(ctx context.Context, peer InputPeer) error {
	err := requireGroup(peer)
	if err != nil {
		return err
	}

	if peer.Type == PeerChannel {
		_, err = w.api.ChannelsEditPhoto(ctx, &tg.ChannelsEditPhotoRequest{
			Channel: InputChannelFromPeer(peer),
			Photo:   &tg.InputChatPhotoEmpty{},
		})

		return errors.Wrap(err, "deleting channel photo")
	}

	_, err = w.api.MessagesEditChatPhoto(ctx, &tg.MessagesEditChatPhotoRequest{
		ChatID: peer.ID,
		Photo:  &tg.InputChatPhotoEmpty{},
	})

	return errors.Wrap(err, "deleting chat photo")
}

// SetChatUsername sets the editable username of a channel or supergroup. An
// empty username removes it; collectible usernames stay active.
func (w *Wrapper) SetChatUsername(ctx context.Context, peer InputPeer, username string) error {
	if peer.Type != PeerChannel {
		return ErrChannelOnly
	}

	_, err := w.api.ChannelsUpdateUsername(ctx, &tg.ChannelsUpdateUsernameRequest{
		Channel:  InputChannelFromPeer(peer),
		Username: username,
	})

	return errors.Wrap(err, "updating channel username")
}

// inviteHash takes an invite link in any common spelling — a full
// t.me/+hash or t.me/joinchat/hash URL, "+hash", or the bare hash — and
// returns the hash.
func inviteHash(link string) string {
	ident := normalizePeerIdentifier(strings.TrimSpace(link))
	if hash := extractInviteHash(ident); hash != "" {
		return hash
	}

	return ident
}

func inviteInfo(invite tg.ChatInviteClass) *InviteInfo {
	switch typed := invite.(type) {
	case *tg.ChatInvite:
		return &InviteInfo{
			Title:             typed.Title,
			About:             typed.About,
			Type:              inviteType(typed),
			ParticipantsCount: typed.ParticipantsCount,
			RequestNeeded:     typed.RequestNeeded,
		}
	case *tg.ChatInviteAlready:
		info := chatInfo(typed.Chat)
		info.AlreadyJoined = true

		return info
	case *tg.ChatInvitePeek:
		return chatInfo(typed.Chat)
	default:
		return &InviteInfo{}
	}
}

func inviteType(invite *tg.ChatInvite) string {
	switch {
	case invite.Broadcast:
		return PeerInfoTypeChannel
	case invite.Megagroup:
		return PeerInfoTypeSupergroup
	default:
		return PeerInfoTypeChat
	}
}

func chatInfo(chat tg.ChatClass) *InviteInfo {
	info := &InviteInfo{}

	switch typed := chat.(type) {
	case *tg.Channel:
		info.Title = typed.Title
		info.Type = PeerInfoTypeSupergroup
		info.ParticipantsCount = typed.ParticipantsCount

		if typed.Broadcast {
			info.Type = PeerInfoTypeChannel
		}
	case *tg.Chat:
		info.Title = typed.Title
		info.Type = PeerInfoTypeChat
		info.ParticipantsCount = typed.ParticipantsCount
	}

	peer, err := peerFromChat(chat)
	if err == nil {
		info.Peer = peer
	}

	return info
}

// firstChat returns the first group or channel carried by an updates
// envelope, which is the joined chat for importChatInvite.
func firstChat(updates tg.UpdatesClass) (*PeerInfo, bool) {
	_, _, chats, ok := unwrapUpdates(updates)
	if !ok {
		return nil, false
	}

	for _, chat := range chats {
		if info, found := chatPeerInfo(chat); found {
			return info, true
		}
	}

	return nil, false
}

// migratedChannel finds the supergroup a basic group was migrated into. The
// envelope carries the old chat with migrated_to naming the new channel, and
// only that channel is taken: when it is missing from the envelope, another
// channel there is not the new supergroup, and reporting (and caching) it
// would send the caller to the wrong chat. Only an envelope whose old chat
// names no successor falls back to the last channel in it.
func migratedChannel(updates tg.UpdatesClass, chatID int64) (*PeerInfo, bool) {
	_, _, chats, ok := unwrapUpdates(updates)
	if !ok {
		return nil, false
	}

	target := migratedTo(chats, chatID)

	var fallback *PeerInfo

	for _, chat := range chats {
		channel, isChannel := chat.(*tg.Channel)
		if !isChannel {
			continue
		}

		info, _ := chatPeerInfo(channel)
		if channel.ID == target {
			return info, true
		}

		fallback = info
	}

	if target != 0 {
		return nil, false
	}

	return fallback, fallback != nil
}

// migratedTo returns the channel ID the old chat's migrated_to names, or 0.
func migratedTo(chats []tg.ChatClass, chatID int64) int64 {
	for _, chat := range chats {
		old, isChat := chat.(*tg.Chat)
		if !isChat || old.ID != chatID {
			continue
		}

		if moved, set := old.GetMigratedTo(); set {
			if channel, isChannel := moved.(*tg.InputChannel); isChannel {
				return channel.ChannelID
			}
		}
	}

	return 0
}

func chatPeerInfo(chat tg.ChatClass) (*PeerInfo, bool) {
	switch typed := chat.(type) {
	case *tg.Channel:
		kind := PeerInfoTypeSupergroup
		if typed.Broadcast {
			kind = PeerInfoTypeChannel
		}

		return &PeerInfo{
			Peer:     peerOfChannel(typed),
			Title:    typed.Title,
			Username: typed.Username,
			Type:     kind,
		}, true
	case *tg.Chat:
		return &PeerInfo{Peer: InputPeer{Type: PeerChat, ID: typed.ID}, Title: typed.Title, Type: PeerInfoTypeChat}, true
	default:
		return nil, false
	}
}

// adminLogActionName turns an action constructor into a snake_case label:
// channelAdminLogEventActionChangeTitle becomes change_title.
func adminLogActionName(action tg.ChannelAdminLogEventActionClass) string {
	if action == nil {
		return "unrecognized"
	}

	name := strings.TrimPrefix(action.TypeName(), "channelAdminLogEventAction")

	var buf strings.Builder

	for idx, char := range name {
		if unicode.IsUpper(char) {
			if idx > 0 {
				buf.WriteByte('_')
			}

			char = unicode.ToLower(char)
		}

		buf.WriteRune(char)
	}

	return buf.String()
}

// adminLogDetail summarizes the actions an admin most often looks for. The
// rest are named by adminLogActionName alone.
func adminLogDetail(action tg.ChannelAdminLogEventActionClass) string {
	switch typed := action.(type) {
	case *tg.ChannelAdminLogEventActionChangeTitle:
		return typed.PrevValue + " → " + typed.NewValue
	case *tg.ChannelAdminLogEventActionChangeAbout:
		return typed.PrevValue + " → " + typed.NewValue
	case *tg.ChannelAdminLogEventActionDeleteMessage:
		return logMessageText(typed.Message)
	case *tg.ChannelAdminLogEventActionEditMessage:
		return logMessageText(typed.PrevMessage) + " → " + logMessageText(typed.NewMessage)
	case *tg.ChannelAdminLogEventActionUpdatePinned:
		return logMessageText(typed.Message)
	default:
		return ""
	}
}

// logMessageText is the message's text, or its type label when it has none.
func logMessageText(msg tg.MessageClass) string {
	switch typed := msg.(type) {
	case *tg.Message:
		return cmp.Or(typed.Message, MessageType(typed))
	case *tg.MessageService:
		return MessageTypeService
	default:
		return ""
	}
}
