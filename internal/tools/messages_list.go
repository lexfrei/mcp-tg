package tools

import (
	"context"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MessagesListParams defines the parameters for the tg_messages_list tool.
type MessagesListParams struct {
	Peer           string `json:"peer"                     jsonschema:"@username, t.me/ link, or numeric ID"`
	TopicID        *int   `json:"topicId,omitempty"        jsonschema:"Forum topic or thread root (e.g. a channel post) to read"`
	Limit          *int   `json:"limit,omitempty"          jsonschema:"Max messages; pages internally beyond 100, max 1000 (default 100)"`
	OffsetID       *int   `json:"offsetId,omitempty"       jsonschema:"Message ID to start from"`
	FromDate       *int   `json:"fromDate,omitempty"       jsonschema:"Only messages at or after this unix timestamp; still capped at limit"`
	ToDate         *int   `json:"toDate,omitempty"         jsonschema:"Start from the newest message at or before this unix timestamp"`
	Type           string `json:"type,omitempty"           jsonschema:"Optional message type filter"`
	IncludeService *bool  `json:"includeService,omitempty" jsonschema:"Also return service messages: joins, pins, calls... (default false)"`
	Format         string `json:"format,omitempty"         jsonschema:"Output shape: full (default), json (messages only), text (output only)"`
	ResolveReplies *bool  `json:"resolveReplies,omitempty" jsonschema:"Fetch reply parent text (default false; one call per 200 unseen)"`
}

// MessagesListResult is the output of the tg_messages_list tool.
type MessagesListResult struct {
	Count        int               `json:"count"`
	Total        int               `json:"total"`
	HasMore      bool              `json:"hasMore"`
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

	return nil
}

func fetchMessages(
	ctx context.Context, client telegram.Client,
	peer telegram.InputPeer, params *MessagesListParams,
) (MessagesListResult, []telegram.Message, error) {
	if params.Type != "" {
		return fetchMessagesByType(ctx, client, peer, params)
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

	return MessagesListResult{
		Count: len(msgs),
		Total: total,
		// The wrapper's paginator reports this directly: it stays true
		// when the scan cap stops the walk with the limit unfilled, which
		// a len-vs-limit compare would misreport as "no more".
		HasMore:      hasMore,
		Participants: participantsFromMessages(msgs),
		Messages:     messagesToItems(msgs),
		Output:       formatMessages(msgs),
	}, msgs, nil
}

const maxTypeFilterScan = 5000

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

func fetchMessagesByType(
	ctx context.Context, client telegram.Client,
	peer telegram.InputPeer, params *MessagesListParams,
) (MessagesListResult, []telegram.Message, error) {
	effectiveLimit := messageListEffectiveLimit(deref(params.Limit))
	state := newMessageTypeFilterState(deref(params.OffsetID))

	for state.shouldFetch(effectiveLimit) {
		// offset_date anchors the first page only; later pages advance
		// by offset_id. The fromDate floor rides every page inside
		// GetHistory, so it need not be threaded here.
		offsetDate := 0
		if state.scanned == 0 {
			offsetDate = deref(params.ToDate)
		}

		page, err := fetchMessageTypeFilterPage(ctx, client, peer, params, state.offsetID, offsetDate)
		if err != nil {
			return MessagesListResult{}, nil, telegramErr("failed to get messages", err)
		}

		state.applyPage(page, params.Type, effectiveLimit)

		if !page.hasNext(state.offsetID) {
			break
		}

		state.offsetID = page.nextOffsetID
	}

	state.applyScanLimit(effectiveLimit)

	return MessagesListResult{
		Count:        len(state.filtered),
		Total:        state.total,
		HasMore:      state.hasMore,
		Participants: participantsFromMessages(state.filtered),
		Messages:     messagesToItems(state.filtered),
		Output:       formatMessages(state.filtered),
	}, state.filtered, nil
}

type messageTypeFilterState struct {
	filtered []telegram.Message
	total    int
	scanned  int
	hasMore  bool
	offsetID int
}

func newMessageTypeFilterState(offsetID int) messageTypeFilterState {
	return messageTypeFilterState{offsetID: offsetID}
}

func (state *messageTypeFilterState) shouldFetch(effectiveLimit int) bool {
	return len(state.filtered) < effectiveLimit && state.scanned < maxTypeFilterScan
}

func (state *messageTypeFilterState) applyPage(page messageTypeFilterPage, messageType string, effectiveLimit int) {
	if state.total == 0 {
		state.total = page.total
	}

	if len(page.messages) == 0 {
		state.hasMore = false

		return
	}

	state.scanned += len(page.messages)
	state.hasMore = page.hasMore

	for idx := range page.messages {
		msg := &page.messages[idx]
		if messageTypeOrText(msg.Type) != messageType {
			continue
		}

		state.filtered = append(state.filtered, *msg)
		if len(state.filtered) >= effectiveLimit {
			return
		}
	}
}

func (state *messageTypeFilterState) applyScanLimit(effectiveLimit int) {
	if state.scanned >= maxTypeFilterScan && len(state.filtered) < effectiveLimit {
		state.hasMore = true
	}
}

type messageTypeFilterPage struct {
	messages     []telegram.Message
	total        int
	hasMore      bool
	nextOffsetID int
}

func fetchMessageTypeFilterPage(
	ctx context.Context,
	client telegram.Client,
	peer telegram.InputPeer,
	params *MessagesListParams,
	offsetID int,
	offsetDate int,
) (messageTypeFilterPage, error) {
	// Bound each call to one VISIBLE page (DefaultLimit=100), not
	// effectiveLimit: the outer loop drives its own pagination and counts
	// filtered matches against effectiveLimit, so a larger Limit here
	// would page far beyond one outer step against GetHistory's internal
	// pager. This is "one visible page per call", NOT literally one server
	// page — GetHistory may itself issue several server RPCs to fill 100
	// visible messages in a service-message-heavy chat (bounded by
	// maxHistoryScan). Do NOT set SinglePage to make that literal: it would
	// break the outer loop's hasMorePage(visible, 100) signal when service
	// messages thin a page. The fromDate floor rides every page;
	// offset_date only the first.
	opts := telegram.HistoryOpts{
		Limit:      telegram.DefaultLimit,
		OffsetID:   offsetID,
		OffsetDate: offsetDate,
		MinDate:    deref(params.FromDate),

		IncludeService: params.Type == telegram.MessageTypeService,
	}

	msgs, total, err := getMessageHistoryPage(ctx, client, peer, deref(params.TopicID), opts)
	if err != nil {
		return messageTypeFilterPage{}, err
	}

	return messageTypeFilterPage{
		messages:     msgs,
		total:        total,
		hasMore:      hasMorePage(len(msgs), opts.Limit),
		nextOffsetID: nextHistoryOffsetID(msgs),
	}, nil
}

func (p messageTypeFilterPage) hasNext(currentOffsetID int) bool {
	return p.hasMore && p.nextOffsetID != 0 && p.nextOffsetID != currentOffsetID
}

func getMessageHistoryPage(
	ctx context.Context, client telegram.Client,
	peer telegram.InputPeer, topicID int, opts telegram.HistoryOpts,
) ([]telegram.Message, int, error) {
	// The type-filter path drives its own outer scan loop and derives
	// hasMore from maxTypeFilterScan (applyScanLimit), so the wrapper's
	// per-call hasMore is not used here.
	if topicID > 0 {
		msgs, total, _, err := client.GetTopicMessages(ctx, peer, topicID, opts)
		if err != nil {
			return nil, 0, errors.Wrap(err, "getting topic messages")
		}

		return msgs, total, nil
	}

	msgs, total, _, err := client.GetHistory(ctx, peer, opts)
	if err != nil {
		return nil, 0, errors.Wrap(err, "getting message history")
	}

	return msgs, total, nil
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
		Description: "List messages in a Telegram chat",
		InputSchema: inputSchemaWithEnum[MessagesListParams]("format", formatEnum()),
		Annotations: readOnlyAnnotations(),
	}
}
