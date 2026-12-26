package tools

import (
	"context"
	"slices"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MessagesListParams defines the parameters for the tg_messages_list tool.
type MessagesListParams struct {
	Peer           string `json:"peer"                     jsonschema:"@username, t.me/ link, or numeric ID"`
	TopicID        *int   `json:"topicId,omitempty"        jsonschema:"Forum topic or thread root (e.g. a channel post) to read"`
	Limit          *int   `json:"limit,omitempty"          jsonschema:"Max messages; pages internally beyond 100, max 1000 (default 100)"`
	OffsetID       *int   `json:"offsetId,omitempty"       jsonschema:"Message ID to start from; to continue, pass nextOffsetId, drop toDate"`
	FromDate       *int   `json:"fromDate,omitempty"       jsonschema:"Only messages at or after this unix timestamp; still capped at limit"`
	ToDate         *int   `json:"toDate,omitempty"         jsonschema:"Start from the newest message at or before this unix timestamp"`
	Type           string `json:"type,omitempty"           jsonschema:"Optional message type filter"`
	OnlyReplies    *bool  `json:"onlyReplies,omitempty"    jsonschema:"Only messages that carry replyTo (default false)"`
	RepliesTo      *int   `json:"repliesTo,omitempty"      jsonschema:"Only direct replies to this message ID"`
	ReplyChain     *int   `json:"replyChain,omitempty"     jsonschema:"Read this message and the chain it answers (limit: default 20, max 50)"`
	IncludeService *bool  `json:"includeService,omitempty" jsonschema:"Also return service messages: joins, pins, calls... (default false)"`
	Format         string `json:"format,omitempty"         jsonschema:"Output shape: full (default), json (messages only), text (output only)"`
	//nolint:lll // the description is the only account of the cost a caller gets.
	ResolveReplies *bool `json:"resolveReplies,omitempty" jsonschema:"Fetch reply parent text (default false; one call per 200 unseen, plus one to find a channel's discussion group)"`

	IncludeMarkdown *bool `json:"includeMarkdown,omitempty" jsonschema:"Add textMarkdown: text as commonmark, to send again (default false)"`
}

// MessagesListResult is the output of the tg_messages_list tool.
type MessagesListResult struct {
	Count        int               `json:"count"`
	Total        int               `json:"total"`
	HasMore      bool              `json:"hasMore"`
	NextOffsetID int               `json:"nextOffsetId,omitempty"`
	Participants []ParticipantItem `json:"participants,omitempty"`
	Messages     []MessageItem     `json:"messages,omitempty"`
	Output       string            `json:"output,omitempty"`
}

// NewMessagesListHandler creates a handler for the tg_messages_list tool.
func NewMessagesListHandler(client telegram.Client) mcp.ToolHandlerFor[MessagesListParams, MessagesListResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params MessagesListParams,
	) (*mcp.CallToolResult, MessagesListResult, error) {
		if params.Peer == "" {
			return &mcp.CallToolResult{IsError: true}, MessagesListResult{},
				validationErr(ErrPeerRequired)
		}

		peer, err := client.ResolvePeer(ctx, params.Peer)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesListResult{},
				telegramErr("failed to resolve peer", err)
		}

		paramsErr := validateMessagesListParams(&params)
		if paramsErr != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesListResult{}, validationErr(paramsErr)
		}

		result, msgs, err := fetchMessages(ctx, client, peer, &params)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesListResult{}, err
		}

		if shouldResolveReplies(params.ResolveReplies, params.Format) {
			resolveReplyParents(ctx, client, peer, result.Messages, msgs)
		}

		addTextMarkdown(params.IncludeMarkdown, params.Format, result.Messages, msgs)

		result.Messages = messagesForFormat(params.Format, result.Messages)
		result.Output = outputForFormat(params.Format, result.Output)

		return nil, result, nil
	}
}

// validateMessagesListParams checks the filters before any history is read.
// A negative topicId is refused here rather than falling through to the
// history of the whole chat. A positive one is not checked against the chat:
// messages.getReplies reads any reply thread, not only a forum topic, so the
// comments under a channel post and a thread in a group without forums are
// valid too.
func validateMessagesListParams(params *MessagesListParams) error {
	err := validateMessagesListLimit(deref(params.Limit))
	if err != nil {
		return err
	}

	err = validateDateRange(deref(params.FromDate), deref(params.ToDate))
	if err != nil {
		return err
	}

	if params.Type != "" && !telegram.IsMessageType(params.Type) {
		return ErrUnknownMessageType
	}

	if deref(params.TopicID) < 0 {
		return ErrNegativeTopicID
	}

	if deref(params.RepliesTo) < 0 || deref(params.ReplyChain) < 0 {
		return ErrNegativeReplyTarget
	}

	return validateReplyChain(params)
}

func fetchMessages(
	ctx context.Context, client telegram.Client,
	peer telegram.InputPeer, params *MessagesListParams,
) (MessagesListResult, []telegram.Message, error) {
	if deref(params.ReplyChain) != 0 {
		return fetchReplyChain(ctx, client, peer, params)
	}

	if params.filtersHistory() {
		return fetchFilteredMessages(ctx, client, peer, params)
	}

	return fetchMessagePage(ctx, client, peer, params, telegram.HistoryOpts{
		Limit:      deref(params.Limit),
		OffsetID:   deref(params.OffsetID),
		OffsetDate: deref(params.ToDate),
		MinDate:    deref(params.FromDate),

		IncludeService: deref(params.IncludeService),
	})
}

func fetchMessagePage(
	ctx context.Context, client telegram.Client,
	peer telegram.InputPeer, params *MessagesListParams, opts telegram.HistoryOpts,
) (MessagesListResult, []telegram.Message, error) {
	topicID := deref(params.TopicID)

	var (
		msgs    []telegram.Message
		total   int
		hasMore bool
		err     error
	)

	if topicID > 0 {
		msgs, total, hasMore, err = client.GetTopicMessages(ctx, peer, topicID, opts)
	} else {
		msgs, total, hasMore, err = client.GetHistory(ctx, peer, opts)
	}

	if err != nil {
		return MessagesListResult{}, nil, telegramErr("failed to get messages", err)
	}

	nextOffsetID := 0
	if hasMore {
		nextOffsetID = nextHistoryOffsetID(msgs)
	}

	return MessagesListResult{
		Count: len(msgs),
		Total: total,
		// The wrapper's paginator reports this directly: it stays true
		// when the scan cap stops the walk with the limit unfilled, which
		// a len-vs-limit compare would misreport as "no more".
		HasMore:      hasMore,
		NextOffsetID: nextOffsetID,
		Participants: participantsFromMessages(msgs),
		Messages:     messagesToItems(msgs),
		Output:       formatMessages(msgs),
	}, msgs, nil
}

// maxFilterScan bounds how many messages, service ones included, a filtered
// read scans in one call.
const maxFilterScan = 5000

// filtersHistory reports whether the caller asked for a filter Telegram does
// not apply, so matches have to be picked out of the history here.
func (params *MessagesListParams) filtersHistory() bool {
	return params.Type != "" || deref(params.OnlyReplies) || deref(params.RepliesTo) != 0
}

// keeps reports whether msg passes every filter the caller set.
func (params *MessagesListParams) keeps(msg *telegram.Message) bool {
	msgType := messageTypeOrText(msg.Type)

	if params.Type != "" && msgType != params.Type {
		return false
	}

	if params.Type == "" && msgType == telegram.MessageTypeService && !deref(params.IncludeService) {
		return false
	}

	if target := deref(params.RepliesTo); target != 0 && !isDirectReply(msg, target) {
		return false
	}

	return !deref(params.OnlyReplies) || msg.ReplyTo != nil
}

// isDirectReply reports whether msg answers message target of its own chat. The
// chat is the message's, not the one being read: a channel post's comments live
// in the discussion group.
func isDirectReply(msg *telegram.Message, target int) bool {
	return msg.ReplyTo != nil && msg.ReplyTo.MessageID == target && !isCrossChatReply(msg.ReplyTo, msg.PeerID)
}

// maxMessagesListLimit caps how many messages a single tg_messages_list
// call fetches. Requests above one server page are paged internally, so
// the cap bounds the number of round-trips one call can trigger.
const maxMessagesListLimit = 1000

// validateMessagesListLimit rejects a negative limit and one above the
// auto-pagination cap.
func validateMessagesListLimit(limit int) error {
	if limit < 0 {
		return ErrNegativeLimit
	}

	if limit > maxMessagesListLimit {
		return ErrLimitTooLarge
	}

	return nil
}

func fetchFilteredMessages(
	ctx context.Context, client telegram.Client,
	peer telegram.InputPeer, params *MessagesListParams,
) (MessagesListResult, []telegram.Message, error) {
	effectiveLimit := messageListEffectiveLimit(deref(params.Limit))
	state := newMessageFilterState(deref(params.OffsetID))

	for state.shouldFetch(effectiveLimit) {
		// offset_date anchors the first page only; later pages advance
		// by offset_id. The fromDate floor rides every page inside
		// GetHistory, so it need not be threaded here.
		offsetDate := 0
		if state.scanned == 0 {
			offsetDate = deref(params.ToDate)
		}

		page, err := fetchMessageFilterPage(ctx, client, peer, params, state.offsetID, offsetDate)
		if err != nil {
			return MessagesListResult{}, nil, telegramErr("failed to get messages", err)
		}

		state.applyPage(page, params.keeps, effectiveLimit)

		if !page.hasNext(state.offsetID) {
			break
		}

		state.offsetID = page.nextOffsetID
	}

	return MessagesListResult{
		Count:        len(state.filtered),
		Total:        state.total,
		HasMore:      state.hasMore,
		NextOffsetID: state.resumeOffsetID(effectiveLimit),
		Participants: participantsFromMessages(state.filtered),
		Messages:     messagesToItems(state.filtered),
		Output:       formatMessages(state.filtered),
	}, state.filtered, nil
}

type messageFilterState struct {
	filtered []telegram.Message
	total    int
	scanned  int
	hasMore  bool
	offsetID int
}

func newMessageFilterState(offsetID int) messageFilterState {
	return messageFilterState{offsetID: offsetID}
}

func (state *messageFilterState) shouldFetch(effectiveLimit int) bool {
	return len(state.filtered) < effectiveLimit && state.scanned < maxFilterScan
}

func (state *messageFilterState) applyPage(
	page messageFilterPage, keeps func(*telegram.Message) bool, effectiveLimit int,
) {
	if state.total == 0 {
		state.total = page.total
	}

	state.scanned += len(page.messages)
	state.hasMore = page.hasMore

	for idx := range page.messages {
		msg := &page.messages[idx]
		if !keeps(msg) {
			continue
		}

		if len(state.filtered) >= effectiveLimit {
			state.hasMore = true

			return
		}

		state.filtered = append(state.filtered, *msg)
	}
}

// resumeOffsetID is where the next call goes on from. A scan that filled the
// limit may have left matches behind in its last page, so it resumes after the
// last match returned; one that stopped short resumes after everything it read.
func (state *messageFilterState) resumeOffsetID(effectiveLimit int) int {
	if !state.hasMore {
		return 0
	}

	if len(state.filtered) >= effectiveLimit {
		return nextHistoryOffsetID(state.filtered)
	}

	return state.offsetID
}

type messageFilterPage struct {
	messages     []telegram.Message
	total        int
	hasMore      bool
	nextOffsetID int
}

func fetchMessageFilterPage(
	ctx context.Context,
	client telegram.Client,
	peer telegram.InputPeer,
	params *MessagesListParams,
	offsetID int,
	offsetDate int,
) (messageFilterPage, error) {
	// Each call is bounded to one page (DefaultLimit), not effectiveLimit:
	// the outer loop drives its own pagination and counts matches against
	// effectiveLimit, so a larger Limit here would page far beyond one
	// outer step against GetHistory's internal pager. Service messages are
	// always read and dropped by the filter: left out by the pager, a
	// stretch of them would hand back a page with no cursor to go on from.
	// The fromDate floor rides every page; offset_date only the first.
	opts := telegram.HistoryOpts{
		Limit:      telegram.DefaultLimit,
		OffsetID:   offsetID,
		OffsetDate: offsetDate,
		MinDate:    deref(params.FromDate),

		IncludeService: true,
	}

	msgs, total, hasMore, err := getMessageHistoryPage(ctx, client, peer, deref(params.TopicID), opts)
	if err != nil {
		return messageFilterPage{}, err
	}

	// A reply is always newer than the message it answers, so nothing at or
	// below the target can match.
	target := deref(params.RepliesTo)

	reached := slices.IndexFunc(msgs, func(msg telegram.Message) bool { return msg.ID <= target })
	if reached >= 0 {
		msgs, hasMore = msgs[:reached], false
	}

	return messageFilterPage{
		messages:     msgs,
		total:        total,
		hasMore:      hasMore,
		nextOffsetID: nextHistoryOffsetID(msgs),
	}, nil
}

func (p messageFilterPage) hasNext(currentOffsetID int) bool {
	return p.hasMore && p.nextOffsetID != 0 && p.nextOffsetID != currentOffsetID
}

//nolint:gocritic // unnamedResult: a named (msgs, total, hasMore, err) tuple adds no clarity.
func getMessageHistoryPage(
	ctx context.Context, client telegram.Client,
	peer telegram.InputPeer, topicID int, opts telegram.HistoryOpts,
) ([]telegram.Message, int, bool, error) {
	if topicID > 0 {
		msgs, total, hasMore, err := client.GetTopicMessages(ctx, peer, topicID, opts)

		return msgs, total, hasMore, errors.Wrap(err, "getting topic messages")
	}

	msgs, total, hasMore, err := client.GetHistory(ctx, peer, opts)

	return msgs, total, hasMore, errors.Wrap(err, "getting message history")
}

func messageListEffectiveLimit(requestedLimit int) int {
	if requestedLimit <= 0 {
		return telegram.DefaultLimit
	}

	return requestedLimit
}

func nextHistoryOffsetID(msgs []telegram.Message) int {
	next := 0

	for idx := range msgs {
		msg := &msgs[idx]
		if msg.ID <= 0 {
			continue
		}

		if next == 0 || msg.ID < next {
			next = msg.ID
		}
	}

	return next
}

// MessagesListTool returns the MCP tool definition for tg_messages_list.
func MessagesListTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "tg_messages_list",
		Description: "List messages in a Telegram chat, only the replies among them, or the reply chain above one message",
		InputSchema: inputSchemaWithEnum[MessagesListParams]("format", formatEnum()),
		Annotations: readOnlyAnnotations(),
	}
}
