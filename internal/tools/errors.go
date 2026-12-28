// Package tools provides MCP tool handlers for Telegram operations.
package tools

import (
	"context"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tgerr"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

// ErrValidation indicates invalid parameters provided by the caller.
var ErrValidation = errors.New("validation error")

// ErrTelegram indicates a failure communicating with the Telegram API.
var ErrTelegram = errors.New("telegram request error")

// ErrFloodWait indicates Telegram rate-limited the request (FLOOD_WAIT) and the
// auto-retry middleware either exhausted its attempts or declined to sleep a
// delay above its cap. The
// wrapped message carries a readable "retry after Ns" so the caller can back off
// and retry later — the server stays alive; this is a surfaced rate-limit, not a
// crash.
var ErrFloodWait = errors.New("flood wait")

// ErrServerError indicates Telegram answered with a 500-class internal error
// (INTERDC_X_CALL_ERROR, RPC_CALL_FAIL, WORKER_BUSY_TOO_LONG_RETRY and
// friends) and the auto-retry middleware exhausted its attempts. The wrapped
// message invites a later retry, rather than handing the caller a bare "rpc
// error code 500" it will read as a dead end.
//
// The marker classifies on the code alone, so it cannot vouch for the request:
// the 500 class is not uniformly transient, and gotd's generated docs put
// RANDOM_ID_DUPLICATE, AUTH_RESTART and CHAT_INVALID under the same code.
// RANDOM_ID_DUPLICATE is carved out in telegram.AsServerError. The others are
// not a group to reason about at once: CHAT_INVALID collects the same refusal
// on every resend, while AUTH_RESTART on auth.sendCode asks for exactly the
// resend it gets (on auth.signIn the same name means go back to sendCode). A
// carve-out needs its own reason per error, not a rule about the remainder.
var ErrServerError = errors.New("telegram server error")

// ErrConnectionLost indicates the connection to Telegram closed under a query
// the server had already acknowledged, and the one automatic resend did not
// bring an answer either — or was withheld, for a request whose repeat could
// create a duplicate. Without the marker the failure reads as "context
// canceled", which a caller takes for its own doing and never retries. It also
// marks a query that ran out of time.
var ErrConnectionLost = errors.New("telegram connection lost")

// ErrPeerRequired is returned when a peer parameter is missing.
var ErrPeerRequired = errors.New("peer is required")

// ErrBareAtUsername is returned when a username is only "@": trimmed, it
// would be the empty string that asks for removal.
var ErrBareAtUsername = errors.New("username has nothing after the @; pass an empty string to remove it")

// ErrMessageIDRequired is returned when a message ID parameter is missing.
var ErrMessageIDRequired = errors.New("message ID is required")

// ErrTextRequired is returned when a text parameter is missing.
var ErrTextRequired = errors.New("text is required")

// ErrQueryRequired is returned when a search query parameter is missing.
var ErrQueryRequired = errors.New("query is required")

// ErrNegativeLimit is returned when a numeric limit parameter is negative.
var ErrNegativeLimit = errors.New("numeric limits must not be negative")

// ErrNegativeOffset is returned when offset or offsetId is negative.
var ErrNegativeOffset = errors.New("offset and offsetId must not be negative")

// ErrLimitTooLarge is returned when a limit exceeds the auto-pagination cap
// of tg_messages_list, tg_dialogs_list or tg_groups_list. Those tools fetch
// beyond one server page by paging internally; the cap bounds the
// round-trips a single call makes.
var ErrLimitTooLarge = errors.New("limit must not exceed 1000")

// ErrTitleRequired is returned when a title parameter is missing.
var ErrTitleRequired = errors.New("title is required")

// ErrChannelWithUsers is returned when userPeers are given for a channel.
var ErrChannelWithUsers = errors.New("userPeers cannot be used with isChannel: " +
	"a channel is created without members, add them afterwards as group members")

// ErrGroupRequired is returned when a group parameter is missing.
var ErrGroupRequired = errors.New("group is required")

// ErrUserRequired is returned when a user parameter is missing.
var ErrUserRequired = errors.New("user is required")

// ErrLinkRequired is returned when a link parameter is missing.
var ErrLinkRequired = errors.New("link is required")

// ErrPathRequired is returned when a file path parameter is missing.
var ErrPathRequired = errors.New("path is required")

// ErrPathsRequired is returned when a paths list parameter is missing.
var ErrPathsRequired = errors.New("paths list is required")

// ErrFirstNameRequired is returned when a first name parameter is missing.
var ErrFirstNameRequired = errors.New("first name is required")

// ErrMessageNotFound is returned when a message cannot be found.
var ErrMessageNotFound = errors.New("message not found")

// ErrNameRequired is returned when a name parameter is missing.
var ErrNameRequired = errors.New("name is required")

// ErrFolderIDRequired is returned when a folder ID parameter is missing.
var ErrFolderIDRequired = errors.New("folder ID is required")

// ErrPeersRequired is returned when a list of chats is missing or empty.
var ErrPeersRequired = errors.New("peers must name at least one chat")

// ErrFolderLinkNothingToEdit is returned for a folder link edit that changes nothing.
var ErrFolderLinkNothingToEdit = errors.New("nothing to change: pass title, peers or both")

// ErrChatNotInFolderLink is returned when a join names a chat the link does not share.
var ErrChatNotInFolderLink = errors.New("the folder link does not share this chat, so nothing was joined")

// ErrFolderLinkChatClosed is returned when a join names a chat that is not accessible.
var ErrFolderLinkChatClosed = errors.New(
	"telegram reports this chat closed to this account or does not describe it, so nothing was joined; leave it out")

// ErrStickerFileIDRequired is returned when a sticker file ID parameter is missing.
var ErrStickerFileIDRequired = errors.New("sticker file ID is required")

// ErrInvalidStickerFileID is returned when a sticker file ID is not a
// decimal integer. It is a string rather than a number because a client
// that parses JSON numbers as float64 cannot hold the 63 bits a sticker
// document id needs.
var ErrInvalidStickerFileID = errors.New(
	"sticker file ID must be a decimal integer string, as printed in the sticker set listing",
)

// ErrInvalidStickerType is returned for an unknown sticker set type.
var ErrInvalidStickerType = errors.New("type must be stickers or custom_emoji")

// ErrInvalidStickerSource is returned for an unknown sticker set source.
var ErrInvalidStickerSource = errors.New("source must be installed or featured")

// ErrEmojiRequired is returned when an emoji parameter is missing.
var ErrEmojiRequired = errors.New("emoji is required")

// ErrTopicIDRequired is returned when a topic ID parameter is missing.
var ErrTopicIDRequired = errors.New("topic ID is required")

// ErrNegativeTopicID is returned when topicId is negative.
var ErrNegativeTopicID = errors.New("topicId must not be negative")

// ErrNegativeReplyTarget is returned when repliesTo or replyChain is negative.
var ErrNegativeReplyTarget = errors.New("repliesTo and replyChain must not be negative")

// ErrReplyChainCombined is returned when replyChain comes with a parameter that
// selects messages from the history.
var ErrReplyChainCombined = errors.New(
	"replyChain reads one chain, not the history; leave out topicId, type, onlyReplies, repliesTo, offsetId, fromDate and toDate",
)

// ErrTopicIDOnNonForum is returned when topicId is supplied for a chat
// that is not a forum-enabled supergroup.
var ErrTopicIDOnNonForum = errors.New(
	"topicId is only valid for forum-enabled supergroups; this chat is not a forum",
)

// ErrReplyToTask is returned when replyToTask cannot name a task.
var ErrReplyToTask = errors.New(
	"replyToTask is a positive task ID and needs replyTo, the message with the checklist",
)

// ErrTooManyIDs is returned when too many message IDs are provided.
var ErrTooManyIDs = errors.New("too many IDs (max 100)")

// ErrUserPeerRequired is returned when a user peer is needed but another type was provided.
var ErrUserPeerRequired = errors.New("this operation requires a user peer, not a group or channel")

// errSendAsRejected marks a send Telegram refused for its identity.
var errSendAsRejected = errors.New("send-as identity rejected")

// ErrSendAsUnresolved is returned when a sendAs reference names an
// identity whose access hash is unknown — usually a channel, since your
// own account always resolves. A bare numeric ID resolves to an access
// hash of zero without erroring, and sending that on yields a server-side
// PEER_ID_INVALID that reads as a problem with the destination instead.
var ErrSendAsUnresolved = errors.New(
	"sendAs identity has no known access hash; pass @username, " +
		"or list the send-as identities of the destination first",
)

// ErrInvalidSlowmode is returned when seconds is not an allowed Telegram slowmode value.
var ErrInvalidSlowmode = errors.New(
	"invalid slowmode seconds; allowed: 0,10,30,60,300,900,3600,21600,43200",
)

// ErrParseModeRequired is returned when parseMode is missing. There is
// no default on purpose: optional formatting params get systematically
// omitted by LLM callers, and markdown then ships as literal asterisks.
var ErrParseModeRequired = errors.New(
	"parseMode is required; pass 'plain' (no formatting), 'commonmark', 'markdownv2' or 'html'",
)

// ErrMarkdownAliasRemoved is returned for the retired 'markdown' alias.
// Over MCP the schema enum rejects the value first with its own message;
// this error covers the direct-handler path and documents the retirement.
var ErrMarkdownAliasRemoved = errors.New(
	"parseMode 'markdown' is no longer accepted; use 'commonmark'",
)

// ErrPlainLooksLikeMarkdown is returned when plain-mode text contains
// constructs the CommonMark parser would transform — the formatting
// would otherwise ship as literal characters with no error.
var ErrPlainLooksLikeMarkdown = errors.New(
	"text looks like markdown; pass parseMode='commonmark' to format it, " +
		"or set allowRawMarkdown=true to send the characters literally",
)

// errMarkupRefused marks every refusal of a text by the parser of its mode.
var errMarkupRefused = errors.New("the markup is refused")

// ErrAllowRawMarkdownWithoutPlain is returned when allowRawMarkdown is
// set outside plain mode, where it does nothing — a silently dropped
// flag is harder to debug than a refusal.
var ErrAllowRawMarkdownWithoutPlain = errors.New(
	"allowRawMarkdown only applies to parseMode='plain'; drop it or switch the mode",
)

// ErrUnknownParseMode is returned when parseMode is a value the wrapper
// does not recognise.
var ErrUnknownParseMode = errors.New(
	"unknown parseMode; allowed: 'plain', 'commonmark', 'markdownv2', 'html'",
)

// ErrUnknownMessageType is returned when a messages_list type filter is
// not one of the message types emitted in MessageItem.type.
var ErrUnknownMessageType = errors.New(
	"unknown message type; allowed: " + strings.Join(telegram.MessageTypes(), ", "),
)

// ErrUnknownMessageFilter is returned when a search filter is not one
// of the server-side filter names accepted by telegram.IsSearchFilter.
// The list is built from telegram.SearchFilters so a new filter name
// cannot silently drift out of the error text.
var ErrUnknownMessageFilter = errors.New(
	"unknown filter; allowed: " + strings.Join(telegram.SearchFilters(), ", "),
)

// ErrInvalidDateRange is returned when a date window is inverted. The
// message names both parameter spellings because validateDateRange is
// shared by the search tools (minDate/maxDate) and messages_list
// (fromDate/toDate) — a caller must not see a parameter it never used.
var ErrInvalidDateRange = errors.New(
	"the lower date bound (minDate/fromDate) must not exceed the upper bound (maxDate/toDate)",
)

// ErrNegativeDate is returned when a date is negative — unix
// timestamps only, mirroring ErrNegativeLimit. Names both parameter
// spellings for the same reason as ErrInvalidDateRange.
var ErrNegativeDate = errors.New(
	"dates (minDate/maxDate, fromDate/toDate, expireDate, offsetDate) must not be negative",
)

// ErrUnknownSearchScope is returned when a global search scope is not
// one of the dialog kinds Telegram can restrict a search to.
var ErrUnknownSearchScope = errors.New("unknown scope; allowed: users, groups, channels")

// ErrQueryOrFilterRequired is returned when a global search names
// neither a text query nor a kind filter. Either alone is a valid
// search — a bare filter means "all messages of this kind" — but both
// empty would ask the server to enumerate everything.
var ErrQueryOrFilterRequired = errors.New("query or filter is required")

// ErrSearchCriteriaRequired is the per-chat variant: alongside query
// and filter, a bare sender filter ("all messages from this member")
// is also a valid search.
var ErrSearchCriteriaRequired = errors.New("query, filter or from is required")

// ErrFromUnresolved is returned when the sender filter resolves without
// an access hash — a numeric ID the client has never seen, and which the
// server would not hand a hash out for, resolves with hash 0 and a nil
// error. Sending it on would fail with a server error naming neither the
// parameter nor the remedy.
var ErrFromUnresolved = errors.New(
	"from resolved without an access hash; pass @username, or find the peer in the dialog list first",
)

// ErrPartialCursor is returned when only part of the global search
// pagination cursor is supplied. The three fields travel together; a
// partial cursor is silently accepted by the server and yields a
// skewed page instead of an error.
var ErrPartialCursor = errors.New(
	"offsetRate, offsetId and offsetPeer travel together; copy all three from the previous " +
		"page's nextRate/nextOffsetId/nextOffsetPeer, or omit all three for the first page",
)

// ErrPartialDialogCursor is returned for a combination of dialog-list cursor
// fields that no page hands out.
var ErrPartialDialogCursor = errors.New(
	"incomplete cursor; copy every nextOffsetDate/nextOffsetId/nextOffsetPeer " +
		"field the previous page carries, or omit all three for the first page",
)

// ErrOffsetPeerUnresolved is returned when the pagination cursor's peer
// resolves without an access hash — typically after a restart cleared the
// peer cache the previous page had seeded. Sending it on would fail with a
// server error naming neither the parameter nor the fix.
var ErrOffsetPeerUnresolved = errors.New(
	"offsetPeer resolved without an access hash; re-run the first page to seed the peer cache",
)

// ErrInvalidWaitSeconds is returned when a waitSeconds value is outside
// the supported range for a bounded MCP request.
var ErrInvalidWaitSeconds = errors.New("waitSeconds must be between 0 and 120")

// ErrEmptyTranscriptionResult is returned when the transcription client returns no result and no error.
var ErrEmptyTranscriptionResult = errors.New("empty transcription result")

// validationErr marks an error as a validation error.
func validationErr(err error) error {
	//nolint:wrapcheck // Mark adds a sentinel category, the caller already provides context.
	return errors.Mark(err, ErrValidation)
}

// telegramErr wraps a message and underlying error as a Telegram request
// error. Well-known MTProto error codes (REPLY_MESSAGE_ID_INVALID etc.)
// pick up an extra human-readable layer via wrapTelegramError so callers
// see why the request failed without parsing the raw rpc-error string.
// The wrapper refusing a peer or file of the wrong kind sends no request, so
// that is a validation error instead.
func telegramErr(msg string, err error) error {
	if errors.IsAny(err, telegram.ErrNotAUser, telegram.ErrNotAGroup, telegram.ErrChannelOnly,
		telegram.ErrBasicGroupOnly, telegram.ErrChannelHistory, telegram.ErrMessageLinkUnsupported,
		telegram.ErrNotAnImage, telegram.ErrFolderLinkInvalid, telegram.ErrFolderLinkBasicGroup,
		telegram.ErrFolderLinkUser, telegram.ErrFolderLinkNotFound, telegram.ErrFolderNotShared,
		telegram.ErrChatNotInFolder, telegram.ErrEmptyDraft, telegram.ErrNotAChecklist, telegram.ErrChecklistTaskUnknown,
		telegram.ErrChecklistNoTasks, telegram.ErrChecklistBlank, telegram.ErrChecklistTaskLines,
		telegram.ErrChecklistFormatting, telegram.ErrChecklistNothingToAdd, telegram.ErrMentionUnresolved) {
		return validationErr(err)
	}

	failure := errors.Mark(errors.Wrap(wrapTelegramError(err), msg), ErrTelegram)

	// Telegram can refuse a chat's saved identity on a call that named none.
	if strings.Contains(err.Error(), "SEND_AS_PEER_INVALID") {
		failure = errors.Mark(failure, errSendAsRejected)
	}

	//nolint:wrapcheck // Mark adds a sentinel category on top of Wrap which provides context.
	return failure
}

// alreadyDone reports whether err is one of codes: refusals stating that the
// state the call asked for already holds, which the tool reports as success.
// Checked unconditionally because gotd resends below the middlewares without
// marking the error. Pass only codes whose documented meaning IS the tool's
// postcondition, and word the reply as a state, never as a first attempt.
func alreadyDone(err error, codes ...string) bool {
	return tgerr.Is(err, codes...)
}

// sendErr wraps a failed send, naming the send-as identity as a suspect
// when one was requested.
//
// Telegram does not report a disallowed identity distinctly: posting as a
// channel the account does not administrate answers CHAT_ADMIN_REQUIRED,
// and naming a foreign user answers CHAT_WRITE_FORBIDDEN. Both read as
// "you may not write here", which is false — the destination was fine and
// the identity was not. SEND_AS_PEER_INVALID exists in the schema but the
// server rarely reaches for it.
func sendErr(msg string, err error, sendAs *telegram.InputPeer) error {
	if sendAs != nil && rejectsIdentity(err) {
		//nolint:wrapcheck // Mark adds a sentinel category; telegramErr already wrapped.
		return errors.Mark(telegramErr(msg+"; the sendAs identity may be the cause, "+
			"list the send-as identities of the destination for the allowed ones", err), errSendAsRejected)
	}

	return telegramErr(msg, err)
}

// rejectsIdentity reports whether an RPC error is one of the codes
// Telegram answers with when it refuses a send-as identity.
func rejectsIdentity(err error) bool {
	raw := err.Error()

	return strings.Contains(raw, "CHAT_ADMIN_REQUIRED") ||
		strings.Contains(raw, "CHAT_WRITE_FORBIDDEN") ||
		strings.Contains(raw, "SEND_AS_PEER_INVALID")
}

// UnresolvedUserHint says which numeric user IDs can be addressed.
const UnresolvedUserHint = "a numeric user ID works only for a contact, a user this account has a chat with, " +
	"or most users this server has seen since it started; otherwise use @username"

// explainMTProtoCode returns a short human-readable explanation for a
// well-known MTProto error code, or empty string if the code is not in
// our translation table. Match is on substring of err.Error() because
// gotd/td prefixes the code with "rpc error code N:" or similar.
//
//nolint:cyclop,gocyclo // long flat switch is the clearest way to express the lookup table
func explainMTProtoCode(raw string) string {
	switch {
	case strings.Contains(raw, "RANDOM_ID_DUPLICATE"):
		return "telegram already accepted a send with this random ID; the message was most " +
			"likely delivered — check the chat before sending it again"
	case strings.Contains(raw, "BOT_RESPONSE_TIMEOUT"):
		return "the bot received the press but did not answer in time, so it may already have acted; " +
			"check whether it did before pressing again"
	case strings.Contains(raw, "REPLY_MESSAGE_ID_INVALID"):
		return "the reply target message does not exist in this chat"
	case strings.Contains(raw, "MESSAGE_ID_INVALID"):
		return "the referenced message does not exist or is no longer accessible"
	case strings.Contains(raw, "TOPIC_ID_INVALID"):
		return "the forum topic does not exist or has been deleted"
	case strings.Contains(raw, "TOPIC_DELETED"):
		return "the forum topic has been deleted"
	case strings.Contains(raw, "USER_BANNED_IN_CHANNEL"):
		return "this account is banned in the target channel"
	case strings.Contains(raw, "CHAT_WRITE_FORBIDDEN"):
		return "this account is not permitted to write in the target chat"
	case strings.Contains(raw, "CHAT_ADMIN_REQUIRED"):
		return "this action needs administrator rights this account does not have"
	case strings.Contains(raw, "USERNAME_OCCUPIED"):
		return "another chat or user already holds that username"
	case strings.Contains(raw, "CHANNELS_ADMIN_PUBLIC_TOO_MUCH"):
		return "this account owns too many public channels; make one of them private before giving this one a username"
	case strings.Contains(raw, "MESSAGE_TOO_LONG"):
		return "the message text exceeds the server's length limit"
	case strings.Contains(raw, "MEDIA_CAPTION_TOO_LONG"):
		return "the caption exceeds the server's length limit"
	case strings.Contains(raw, "SLOWMODE_WAIT"):
		return "the chat has slow mode enabled and this account must wait before sending"
	case strings.Contains(raw, "PREMIUM_ACCOUNT_REQUIRED"):
		return "this action is only available to accounts with Telegram Premium"
	case strings.Contains(raw, "SEND_AS_PEER_INVALID"):
		return "this account cannot post as the requested identity here; " +
			"list the send-as identities of the destination for the allowed ones"
	default:
		return explainPeerCode(raw)
	}
}

func explainPeerCode(raw string) string {
	switch {
	case strings.Contains(raw, "PEER_ID_INVALID"):
		return "telegram does not accept this peer; " + UnresolvedUserHint
	case strings.Contains(raw, "USER_ID_INVALID"):
		return "telegram does not accept this user; if you used a numeric ID: " + UnresolvedUserHint
	case strings.Contains(raw, "CHANNEL_INVALID"):
		return "this account cannot address that channel; resolve via @username if you used a numeric ID"
	default:
		return explainChecklistCode(raw)
	}
}

func explainChecklistCode(raw string) string {
	switch {
	case strings.Contains(raw, "MESSAGE_AUTHOR_REQUIRED"):
		return "only its author can edit this message"
	case strings.Contains(raw, "TODO_COMPLETION_FORBIDDEN"):
		return "this account may not mark tasks in this checklist; " +
			"only its creator can while othersCanComplete is false"
	case strings.Contains(raw, "TODO_APPEND_FORBIDDEN"):
		return "this account may not add tasks to this checklist; " +
			"only its creator can while othersCanAppend is false"
	case strings.Contains(raw, "TODO_ITEMS_TOO_MUCH"):
		return "the checklist would have more tasks than Telegram allows"
	case strings.Contains(raw, "TODO_ITEM_DUPLICATE"):
		return "the ID of a new task is already taken, by another client or by this call itself; " +
			"read the checklist before trying again"
	default:
		return explainFolderCode(raw)
	}
}

func explainFolderCode(raw string) string {
	switch {
	case strings.Contains(raw, "CHATLISTS_TOO_MUCH"):
		return "this account has reached its limit of shared folders, which is higher with Telegram Premium"
	case strings.Contains(raw, "INVITES_TOO_MUCH"):
		return "this folder has reached its limit of invite links, which is higher with Telegram Premium; " +
			"revoke one or edit an existing link instead"
	case strings.Contains(raw, "FILTER_NOT_SUPPORTED"):
		return "telegram cannot use this folder here; a shared folder lists its chats one by one, " +
			"with no chat-kind rules and no excluded chats"
	case strings.Contains(raw, "INVITE_SLUG_EXPIRED"):
		return "telegram does not accept this folder link; it may be revoked or mistyped"
	default:
		return ""
	}
}

// ExplainTelegramError gives err the readable wording a failed tool call
// carries, for a surface that reports errors by other means than a tool result.
func ExplainTelegramError(err error) error {
	return wrapTelegramError(err)
}

// wrapTelegramError translates well-known MTProto error codes into
// human-readable forms while leaving everything else untouched. The
// original error is preserved as the cause so callers can still match
// on the underlying type or code.
func wrapTelegramError(err error) error {
	if err == nil {
		return nil
	}

	// FLOOD_WAIT reaches here once the retry middleware gives up or declines to
	// sleep a delay above its cap. Mark it
	// with the ErrFloodWait sentinel and a readable "retry after Ns" so a caller
	// can back off, instead of a raw code or literal JSON.
	if wait, ok := tgerr.AsFloodWait(err); ok {
		//nolint:wrapcheck // Mark adds the sentinel category; Wrapf supplies the readable retry hint.
		return errors.Mark(errors.Wrapf(err, "flood wait: retry after %ds", int(wait.Seconds())), ErrFloodWait)
	}

	// A query the connection dropped after the server acknowledged it carries no
	// rpc code at all, only gotd's lost-result error, which also matches
	// context.Canceled. Checked before ErrNotResent: a
	// creating request held back from the resend carries that mark too, and the
	// server-error text below would then report a 500 that never happened.
	if errors.Is(err, telegram.ErrLostInFlight) {
		if errors.Is(err, telegram.ErrNotResent) {
			//nolint:wrapcheck // Mark adds the sentinel category; Wrap supplies the readable explanation.
			return errors.Mark(errors.Wrap(err,
				"the connection to telegram closed while this call was in flight and it was not sent "+
					"again automatically, so check whether it took effect before repeating it"),
				ErrConnectionLost)
		}

		//nolint:wrapcheck // Mark adds the sentinel category; Wrap supplies the readable explanation.
		return errors.Mark(errors.Wrap(err,
			"the connection to telegram closed while this call was in flight and the automatic "+
				"resend was lost too"+nextStep(err, "; retry the same call")), ErrConnectionLost)
	}

	// The request deadline is the usual cause: it passed, gotd resent the
	// query, and it passed again, so either copy may have run and a repeated
	// send carries a fresh random_id. A DC migration timeout and the client's
	// own limit on folder-link writes end the same way without that resend,
	// hence the wording names no mechanism.
	if errors.Is(err, context.DeadlineExceeded) {
		//nolint:wrapcheck // Mark adds the sentinel category; Wrap supplies the readable explanation.
		return errors.Mark(errors.Wrap(err,
			"telegram did not answer this call in time"+
				nextStep(err, ", so check whether it took effect before repeating it")), ErrConnectionLost)
	}

	// An unmarked 500 reaches here after the server-error middleware resent the
	// query and was refused every time. Mark it so the caller can tell "your
	// request is wrong" from "Telegram is broken right now"; the two want
	// opposite responses, and the raw code distinguishes them for nobody.
	//
	// A query the middleware refused to resend was sent ONCE, so the message
	// below would report retries that never ran and invite a repeat of the very
	// call the refusal exists to protect. The reason for the refusal stays in
	// safeToResend: it holds back several kinds of request for different
	// reasons, so any sentence here about what the call does would be false
	// for some of them.
	if errors.Is(err, telegram.ErrNotResent) {
		//nolint:wrapcheck // Mark adds the sentinel category; Wrap supplies the readable explanation.
		return errors.Mark(errors.Wrap(err,
			"telegram reported an internal server error; this call was not sent again "+
				"automatically, so check whether it took effect before repeating it"),
			ErrServerError)
	}

	// RANDOM_ID_DUPLICATE does not reach here: the classifier excludes it, so it
	// falls through to explainMTProtoCode below.
	if telegram.IsServerError(err) {
		//nolint:wrapcheck // Mark adds the sentinel category; Wrap supplies the readable explanation.
		return errors.Mark(errors.Wrap(err,
			"telegram reported an internal server error and the automatic retries did not "+
				"clear it"+nextStep(err, "; retry the same call in a few seconds")), ErrServerError)
	}

	if explanation := explainMTProtoCode(err.Error()); explanation != "" {
		return errors.Wrap(err, explanation)
	}

	return err
}

// nextStep drops the advice on repeating a call for a partly done operation,
// whose own text says to check what remains first.
func nextStep(err error, advice string) string {
	if errors.Is(err, telegram.ErrPartlyDone) {
		return ""
	}

	return advice
}
