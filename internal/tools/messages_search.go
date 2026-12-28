package tools

import (
	"context"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// searchSteps is the progress total of a search: resolve the peer, then search.
const searchSteps = 2

// MessagesSearchParams defines the parameters for the tg_messages_search tool.
type MessagesSearchParams struct {
	Peer     string `json:"peer"               jsonschema:"@username, t.me/ link, or numeric ID"`
	Query    string `json:"query,omitempty"    jsonschema:"Search query (optional when filter or from is set)"`
	TopicID  *int   `json:"topicId,omitempty"  jsonschema:"Forum topic ID to search within"`
	From     string `json:"from,omitempty"     jsonschema:"Only messages from this sender (@username, t.me/ link, or numeric ID)"`
	Filter   string `json:"filter,omitempty"   jsonschema:"Server-side kind filter (photos, video, document, url, voice, ...)"`
	MinDate  *int   `json:"minDate,omitempty"  jsonschema:"Only messages sent after this unix timestamp"`
	MaxDate  *int   `json:"maxDate,omitempty"  jsonschema:"Only messages sent before this unix timestamp"`
	Limit    *int   `json:"limit,omitempty"    jsonschema:"Max results (default 100)"`
	OffsetID *int   `json:"offsetId,omitempty" jsonschema:"Message ID to start search from (for pagination)"`
	Format   string `json:"format,omitempty"   jsonschema:"Output shape: full (default), json (messages only), text (output only)"`
	//nolint:lll // the description is the only account of the cost a caller gets.
	ResolveReplies *bool `json:"resolveReplies,omitempty" jsonschema:"Fetch reply parent text (default false; one call per 200 unseen, plus one to find a channel's discussion group)"`

	IncludeMarkdown *bool `json:"includeMarkdown,omitempty" jsonschema:"Add textMarkdown: text as commonmark, to send again (default false)"`
}

// MessagesSearchResult is the output of the tg_messages_search tool.
type MessagesSearchResult struct {
	Count        int               `json:"count"`
	Total        int               `json:"total"`
	HasMore      bool              `json:"hasMore"`
	Participants []ParticipantItem `json:"participants,omitempty"`
	Messages     []MessageItem     `json:"messages,omitempty"`
	Output       string            `json:"output,omitempty"`
}

// NewMessagesSearchHandler creates a handler for the tg_messages_search tool.
func NewMessagesSearchHandler(client telegram.Client) mcp.ToolHandlerFor[MessagesSearchParams, MessagesSearchResult] {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		params MessagesSearchParams,
	) (*mcp.CallToolResult, MessagesSearchResult, error) {
		validErr := validateSearchParams(&params)
		if validErr != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesSearchResult{},
				validationErr(validErr)
		}

		fwd := newProgressForwarder(req.Session, req.Params.GetProgressToken(), "Searching messages")
		fwd.send(ctx, 0, searchSteps, "Resolving peer")

		peer, err := client.ResolvePeer(ctx, params.Peer)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesSearchResult{},
				telegramErr("failed to resolve peer", err)
		}

		opts, err := searchOptsFromParams(ctx, client, &params)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesSearchResult{}, err
		}

		fwd.send(ctx, 1, searchSteps, "Searching messages")

		result, msgs, err := executeSearch(ctx, client, peer, params.Query, opts)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesSearchResult{}, err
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

// validateSearchParams runs every request-shape check that needs no
// network round-trip, so a malformed call fails before any RPC.
func validateSearchParams(params *MessagesSearchParams) error {
	if params.Peer == "" {
		return ErrPeerRequired
	}

	if params.Query == "" && params.Filter == "" && params.From == "" {
		return ErrSearchCriteriaRequired
	}

	limitErr := validateLimit(deref(params.Limit))
	if limitErr != nil {
		return limitErr
	}

	if params.Filter != "" && !telegram.IsSearchFilter(params.Filter) {
		return ErrUnknownMessageFilter
	}

	// The wrapper sets top_msg_id only for a positive id, so a negative one
	// would search the whole chat instead of failing.
	if deref(params.TopicID) < 0 {
		return ErrNegativeTopicID
	}

	return validateDateRange(deref(params.MinDate), deref(params.MaxDate))
}

// searchOptsFromParams threads the tool parameters into SearchOpts,
// resolving the optional sender filter into a concrete peer.
func searchOptsFromParams(
	ctx context.Context, client telegram.Client, params *MessagesSearchParams,
) (telegram.SearchOpts, error) {
	fromPeer, err := resolveOptionalPeer(ctx, client, params.From, "from")
	if err != nil {
		return telegram.SearchOpts{}, err
	}

	// A sender without an access hash cannot go on the wire. Senders
	// are users or channels, never legacy basic groups, so unlike the
	// offsetPeer guard there is no PeerChat exemption to carve out.
	if fromPeer != nil && fromPeer.AccessHash == 0 {
		return telegram.SearchOpts{}, validationErr(ErrFromUnresolved)
	}

	return telegram.SearchOpts{
		Limit:    deref(params.Limit),
		OffsetID: deref(params.OffsetID),
		TopicID:  deref(params.TopicID),
		FromID:   fromPeer,
		Filter:   params.Filter,
		MinDate:  deref(params.MinDate),
		MaxDate:  deref(params.MaxDate),
	}, nil
}

func executeSearch(
	ctx context.Context, client telegram.Client,
	peer telegram.InputPeer, query string, opts telegram.SearchOpts,
) (MessagesSearchResult, []telegram.Message, error) {
	msgs, total, err := client.SearchMessages(ctx, peer, query, opts)
	if err != nil {
		return MessagesSearchResult{}, nil, telegramErr("failed to search messages", err)
	}

	return MessagesSearchResult{
		Count: len(msgs),
		Total: total,
		// Page saturation alone overstates hasMore when the page holds
		// every match; the server's total makes that case exact.
		HasMore:      hasMorePage(len(msgs), opts.Limit) && len(msgs) < total,
		Participants: participantsFromMessages(msgs),
		Messages:     messagesToItems(msgs),
		Output:       formatMessages(msgs),
	}, msgs, nil
}

// MessagesSearchTool returns the MCP tool definition for tg_messages_search.
func MessagesSearchTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_messages_search",
		Description: "Search for messages in a Telegram chat, optionally scoped to a forum topic, " +
			"a sender, a media kind, or a date range",
		InputSchema: inputSchemaWithEnum[MessagesSearchParams]("format", formatEnum()),
		Annotations: readOnlyAnnotations(),
	}
}
