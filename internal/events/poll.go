package events

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/gotd/td/tgerr"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
)

const (
	// nextPollMs is the polling interval suggested to clients. A poll normally
	// costs one history read.
	nextPollMs = 5000

	// unresolvedPollMs is the interval suggested while the watched user cannot be
	// addressed. Each poll then asks for the dialogs instead of the history.
	unresolvedPollMs = 60000

	// textLimit caps the message text in a payload, in runes.
	textLimit = 500

	// peerTTL is how long a resolved peer is reused. Resolving a username is a
	// request to Telegram every time, and one per poll would draw a FLOOD_WAIT.
	peerTTL = time.Hour

	// peersLimit caps how many resolved peers are kept, since a caller names them.
	peersLimit = 1000
)

// PollParams are the params of events/poll.
type PollParams struct {
	mcp.ParamsBase

	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Cursor    *string         `json:"cursor,omitempty"`
	MaxAgeMs  *int64          `json:"maxAgeMs,omitempty"`
	MaxEvents *int            `json:"maxEvents,omitempty"`
}

// PollResult is the result of events/poll.
type PollResult struct {
	mcp.ResultBase

	ResultType string       `json:"resultType"`
	Events     []Occurrence `json:"events"`
	Cursor     string       `json:"cursor"`
	Truncated  bool         `json:"truncated"`
	HasMore    bool         `json:"hasMore"`
	NextPollMs int          `json:"nextPollMs"`
}

// Occurrence is one event.
type Occurrence struct {
	EventID   string `json:"eventId"`
	Name      string `json:"name"`
	Timestamp string `json:"timestamp"`
	Data      any    `json:"data"` // MessageData or ServiceMessageData, by Name
}

// poller answers events/poll. What it keeps between polls is a cache: every
// poll carries its whole subscription.
type poller struct {
	client    telegram.Client
	arguments *jsonschema.Resolved
	selfID    atomic.Int64

	mu    sync.Mutex
	peers map[string]resolvedPeer
}

type resolvedPeer struct {
	peer    telegram.InputPeer
	expires time.Time
}

func newPoller(client telegram.Client) *poller {
	arguments, err := argumentsSchema().Resolve(nil)
	if err != nil {
		panic(err)
	}

	return &poller{client: client, arguments: arguments, peers: make(map[string]resolvedPeer)}
}

func (poll *poller) handle(ctx context.Context, _ *mcp.ServerSession, params *PollParams) (*PollResult, error) {
	args, err := poll.validate(params)
	if err != nil {
		return nil, err
	}

	peer, err := poll.resolve(ctx, args.Peer)
	if err != nil {
		return nil, telegramError(err)
	}

	if peer.ID == 0 {
		return nil, invalidParams("peer resolved to no chat")
	}

	if peer.Type == telegram.PeerUser && peer.AccessHash == 0 {
		return unresolvedUser(params.Cursor)
	}

	after, usable := parseCursor(params.Cursor, peer)
	if !usable {
		newest, readErr := tools.NewestMessageID(ctx, poll.client, peer, args.TopicID)
		if readErr != nil {
			return nil, telegramError(readErr)
		}

		return newResult(nil, position(peer, newest), params.Cursor != nil), nil
	}

	filter, err := poll.othersOnly(ctx, params.Name)
	if err != nil {
		return nil, telegramError(err)
	}

	page, err := tools.NewMessages(ctx, poll.client, peer, args.TopicID, after, filter)
	if err != nil {
		return nil, telegramError(err)
	}

	return buildResult(peer, after, &page, params), nil
}

// unresolvedUser answers a poll for a numeric user whose access hash was not
// found, which can change with their next message. A watch that has a cursor
// keeps it and misses nothing. A first poll has no position to keep, and an
// answer without an error would pass for a working watch.
func unresolvedUser(cursor *string) (*PollResult, error) {
	if cursor == nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "user not found: " + tools.UnresolvedUserHint}
	}

	result := newResult(nil, *cursor, false)
	result.NextPollMs = unresolvedPollMs

	return result, nil
}

func (poll *poller) validate(params *PollParams) (Arguments, error) {
	switch {
	case params == nil:
		return Arguments{}, invalidParams("missing params")
	case params.Name != MessageReceived && params.Name != ServiceMessageReceived:
		return Arguments{}, unknownEvent(params.Name)
	case params.MaxAgeMs != nil && *params.MaxAgeMs < 0:
		return Arguments{}, invalidParams("maxAgeMs must not be negative")
	case params.MaxEvents != nil && *params.MaxEvents < 1:
		return Arguments{}, invalidParams("maxEvents must be at least 1")
	}

	return poll.decodeArguments(params.Arguments)
}

func (poll *poller) decodeArguments(raw json.RawMessage) (Arguments, error) {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}

	var (
		instance any
		args     Arguments
	)

	err := json.Unmarshal(raw, &instance)
	if err == nil {
		err = poll.arguments.Validate(instance)
	}

	if err == nil {
		err = json.Unmarshal(raw, &args)
	}

	if err != nil {
		return Arguments{}, invalidParams("arguments: " + err.Error())
	}

	return args, nil
}

func (poll *poller) resolve(ctx context.Context, identifier string) (telegram.InputPeer, error) {
	now := time.Now()

	poll.mu.Lock()
	known, hit := poll.peers[identifier]
	poll.mu.Unlock()

	if hit && now.Before(known.expires) {
		return known.peer, nil
	}

	peer, err := poll.client.ResolvePeer(ctx, identifier)
	if err != nil {
		return telegram.InputPeer{}, errors.Wrap(err, "resolving peer")
	}

	// A user or channel without an access hash is a failed lookup, and the next
	// one may succeed. A basic group never has one.
	if peer.AccessHash != 0 || peer.Type == telegram.PeerChat {
		poll.remember(identifier, resolvedPeer{peer: peer, expires: now.Add(peerTTL)})
	}

	return peer, nil
}

func (poll *poller) remember(identifier string, resolved resolvedPeer) {
	now := time.Now()

	poll.mu.Lock()
	defer poll.mu.Unlock()

	maps.DeleteFunc(poll.peers, func(_ string, entry resolvedPeer) bool { return !now.Before(entry.expires) })

	// Which one goes does not matter: losing it costs one more lookup.
	for name := range poll.peers {
		if len(poll.peers) < peersLimit {
			break
		}

		delete(poll.peers, name)
	}

	poll.peers[identifier] = resolved
}

// othersOnly is a filter that keeps the messages the named event type reports
// and drops the account's own. The account cannot change while the process
// runs, so its ID is read once.
func (poll *poller) othersOnly(ctx context.Context, name string) (*tools.NewMessageFilter, error) {
	if poll.selfID.Load() == 0 {
		self, err := poll.client.GetSelf(ctx)
		if err != nil {
			return nil, errors.Wrap(err, "identifying the account")
		}

		if self != nil {
			poll.selfID.Store(self.ID)
		}
	}

	filter := &tools.NewMessageFilter{SelfID: poll.selfID.Load()}
	if name == ServiceMessageReceived {
		filter.ServiceActions = telegram.ServiceActions()
	}

	return filter, nil
}

func buildResult(peer telegram.InputPeer, after int, page *tools.NewMessagePage, params *PollParams) *PollResult {
	msgs, truncated := page.Fresh, page.Truncated

	if params.MaxAgeMs != nil {
		floor := time.Now().UnixMilli() - *params.MaxAgeMs
		msgs = slices.DeleteFunc(msgs, func(msg telegram.Message) bool {
			return int64(msg.Date)*time.Second.Milliseconds() < floor
		})
		truncated = truncated || len(msgs) < len(page.Fresh)
	}

	next := max(after, page.Newest)
	hasMore := params.MaxEvents != nil && len(msgs) > *params.MaxEvents

	if hasMore {
		msgs = msgs[:*params.MaxEvents]
		next = msgs[len(msgs)-1].ID
	}

	events := make([]Occurrence, len(msgs))
	for idx := range msgs {
		events[idx] = occurrence(params.Name, peer, &msgs[idx])
	}

	result := newResult(events, position(peer, next), truncated)
	result.HasMore = hasMore || page.HasMore

	return result
}

func newResult(events []Occurrence, cursor string, truncated bool) *PollResult {
	if events == nil {
		events = []Occurrence{}
	}

	return &PollResult{
		ResultType: resultComplete, Events: events, Cursor: cursor, Truncated: truncated, NextPollMs: nextPollMs,
	}
}

func occurrence(name string, watched telegram.InputPeer, msg *telegram.Message) Occurrence {
	// The comments under a channel post belong to its discussion group.
	peer := msg.PeerID
	if peer.ID == 0 {
		peer = watched
	}

	return Occurrence{
		EventID:   position(peer, msg.ID),
		Name:      name,
		Timestamp: time.Unix(int64(msg.Date), 0).UTC().Format(time.RFC3339),
		Data:      payload(tools.FormatPeer(peer), msg),
	}
}

// payload goes by the message: the filter admits service messages for one
// event type and ordinary ones for the other.
func payload(peer string, msg *telegram.Message) any {
	item := tools.MessageToItem(msg)

	var from *tools.ParticipantItem
	if item.FromID != 0 {
		from = &tools.ParticipantItem{
			ID: item.FromID, Type: item.FromType, Name: item.FromName, Username: item.FromUsername,
		}
	}

	if msg.Service == nil {
		return MessageData{
			MessageID: item.ID, Peer: peer, TopicID: item.TopicID, From: from,
			Type: item.Type, Text: tools.TruncateText(item.Text, textLimit),
			Checklist: checklistData(msg.Checklist),
		}
	}

	return ServiceMessageData{
		MessageID: item.ID, Peer: peer, TopicID: item.TopicID, From: from,
		Action: msg.Service.Action, Users: tools.PeerRefsToItems(msg.Service.Users),
	}
}

func checklistData(list *telegram.Checklist) *ChecklistData {
	if list == nil {
		return nil
	}

	data := &ChecklistData{
		Title: list.Title, TitleEntities: list.TitleEntities, Tasks: make([]ChecklistTaskData, len(list.Tasks)),
		OthersCanAppend: list.OthersCanAppend, OthersCanComplete: list.OthersCanComplete,
	}

	for idx, task := range list.Tasks {
		data.Tasks[idx] = ChecklistTaskData{ID: task.ID, Text: task.Text, Entities: task.Entities, CompletedAt: task.CompletedAt}

		if task.CompletedBy != nil {
			data.Tasks[idx].CompletedBy = &tools.PeerRefsToItems([]telegram.PeerRef{*task.CompletedBy})[0]
		}
	}

	return data
}

// position names a message: as an event ID with the message's own chat, as a
// cursor with the watched one. A cursor carries the chat because message IDs
// are numbered per chat: once a username moves to another one, the old position
// would silently hide everything below it.
func position(peer telegram.InputPeer, messageID int) string {
	return tools.FormatPeer(peer) + ":" + strconv.Itoa(messageID)
}

// parseCursor reports false for a cursor that names no position in peer:
// absent, malformed, or issued for another chat.
func parseCursor(cursor *string, peer telegram.InputPeer) (int, bool) {
	if cursor == nil {
		return 0, false
	}

	raw, found := strings.CutPrefix(*cursor, tools.FormatPeer(peer)+":")
	if !found {
		return 0, false
	}

	after, err := strconv.Atoi(raw)

	return after, err == nil && after >= 0
}

// telegramError picks the JSON-RPC code: whether the account may not read the
// chat, the arguments name nothing Telegram knows, or Telegram failed.
func telegramError(err error) error {
	var code int64 = jsonrpc.CodeInternalError

	rpcErr, isRPC := tgerr.As(err)

	switch {
	case errors.Is(err, telegram.ErrAllowlistEntry): // the operator's to fix, whatever Telegram answered
	case errors.IsAny(err, telegram.ErrPeerNotAllowed, telegram.ErrInviteNotJoined),
		tgerr.Is(err, "CHANNEL_PRIVATE"),
		isRPC && rpcErr.Code == http.StatusForbidden:
		code = codeForbidden
	case errors.IsAny(err, telegram.ErrPeerNotFound, telegram.ErrEmptyPeer, telegram.ErrMessageNotInChat),
		isRPC && rpcErr.Code == http.StatusBadRequest:
		code = jsonrpc.CodeInvalidParams
	}

	return &jsonrpc.Error{Code: code, Message: tools.ExplainTelegramError(err).Error()}
}
