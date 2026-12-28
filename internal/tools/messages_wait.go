package tools

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	defaultWaitTimeout = 60
	maxWaitTimeout     = 300

	// waitPollInterval re-reads the history even without a wake-up: the
	// update stream is the fast path, not a guarantee, and a gap in it must
	// cost a short delay rather than a missed message.
	waitPollInterval = 15 * time.Second

	// waitMinReadGap is the least time between two looks at the history, except
	// before a last one when the timeout cuts the pause short. The
	// listener coalesces a burst into one signal but does not limit how
	// often signals come: in a busy chat every message would cost a
	// getHistory, and a FLOOD_WAIT there stalls every tool on the connection.
	waitMinReadGap = 2 * time.Second

	// waitLastLookGrace is how far past the timeout a look at the history may
	// run: one owed at the timeout only starts there.
	waitLastLookGrace = 2 * time.Second

	// waitProgressInterval is how often a wait reports that it is alive.
	waitProgressInterval = 20 * time.Second
)

// ErrWaitTimeoutRange is returned when timeoutSeconds is outside 1..300.
var ErrWaitTimeoutRange = errors.New("timeoutSeconds must be between 1 and 300")

// MessageListener wakes a waiter when a new message arrives in a peer.
// *telegram.SubscriptionBroker is the implementation.
type MessageListener interface {
	Listen(peer telegram.InputPeer) telegram.Listener
}

// MessagesWaitParams defines the parameters for the tg_messages_wait tool.
type MessagesWaitParams struct {
	Peer           string `json:"peer"                     jsonschema:"@username, t.me/ link, or numeric ID"`
	AfterMessageID int    `json:"afterMessageId,omitempty" jsonschema:"Return messages newer than this ID (default: newest at call time)"`
	From           string `json:"from,omitempty"           jsonschema:"Only count messages from this sender (@username or numeric ID)"`
	//nolint:lll // a model sees no other account of a client ending the wait first.
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty" jsonschema:"Seconds to wait, 1-300 (default 60); a last read may add a little. The client may cut a long call before it answers, unless it asks for progress and extends its limit on it: otherwise a value below that limit is the safe choice"`
	IncludeOwn     *bool    `json:"includeOwn,omitempty"     jsonschema:"Also count this account's own messages (default false)"`
	ServiceActions []string `json:"serviceActions,omitempty" jsonschema:"Wait for service messages with these actions, not for ordinary ones"`
}

// MessagesWaitResult is the output of the tg_messages_wait tool.
type MessagesWaitResult struct {
	Count         int               `json:"count"`
	TimedOut      bool              `json:"timedOut"`
	LastMessageID int               `json:"lastMessageId"`
	HasMore       bool              `json:"hasMore,omitempty"`
	Truncated     bool              `json:"truncated,omitempty"`
	Participants  []ParticipantItem `json:"participants,omitempty"`
	Messages      []MessageItem     `json:"messages,omitempty"`
	Output        string            `json:"output"`
}

// NewMessagesWaitHandler creates a handler for the tg_messages_wait tool.
func NewMessagesWaitHandler(
	client telegram.Client, listener MessageListener,
) mcp.ToolHandlerFor[MessagesWaitParams, MessagesWaitResult] {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		params MessagesWaitParams,
	) (*mcp.CallToolResult, MessagesWaitResult, error) {
		timeout, err := waitTimeout(params.TimeoutSeconds)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesWaitResult{}, validationErr(err)
		}

		if params.Peer == "" {
			return &mcp.CallToolResult{IsError: true}, MessagesWaitResult{}, validationErr(ErrPeerRequired)
		}

		defer reportWaiting(ctx, req, timeout)()

		result, err := waitForMessages(ctx, client, listener, &params, timeout)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesWaitResult{}, err
		}

		return nil, result, nil
	}
}

// reportWaiting sends a progress notification every waitProgressInterval, so
// that a client watching for silence can keep the call. Without a progress
// token it sends nothing: progress is the only notification the specification
// lets a client reset its timeout on. The returned function ends the reporting
// and waits for a notification being sent, so that none follows the answer.
func reportWaiting(ctx context.Context, req *mcp.CallToolRequest, timeout time.Duration) func() {
	if req == nil || req.Params.GetProgressToken() == nil {
		return func() {}
	}

	ctx, cancel := context.WithCancel(ctx)
	started, ticker := time.Now(), time.NewTicker(waitProgressInterval)
	message := fmt.Sprintf("Waiting for messages, for up to %s", timeout)
	fwd := newProgressForwarder(req.Session, req.Params.GetProgressToken(), message)

	var reporting sync.WaitGroup

	reporting.Go(func() {
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// No total: the time spent does not tell how near a message is.
				fwd.send(ctx, time.Since(started).Seconds(), 0, message)
			}
		}
	})

	return func() {
		cancel()
		reporting.Wait()
	}
}

// waiter re-reads the chat on every wake-up and poll tick until a message
// newer than the baseline passes the filter, or the timeout runs out.
type waiter struct {
	client  telegram.Client
	peer    telegram.InputPeer
	filter  *NewMessageFilter
	signal  <-chan struct{}
	timeout time.Duration
	until   time.Time // when timeout runs out; zero: timeout from the start of run
	poll    time.Duration
	minGap  time.Duration
	seen    int  // nothing up to this ID is left to read
	behind  bool // the last page read may not have reached the newest message
}

// cancelAfter returns a context that a timer cancels, instead of one with a
// deadline: another call may be sharing a lookup made under it, and a shared
// lookup is retried for that call after a cancellation, not after a deadline.
func cancelAfter(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	timed, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(limit, cancel)

	return timed, func() {
		timer.Stop()
		cancel()
	}
}

// promptly makes a request and stops waiting for it when ctx ends. Cancelling
// is not enough: gotd first tells the server to drop the request and waits for
// the answer to that, which a connection gone silent never gives.
func promptly[T any](ctx context.Context, request func() (T, error)) (T, error) {
	type answer struct {
		value T
		err   error
	}

	answers := make(chan answer, 1)

	go func() {
		value, err := request()
		answers <- answer{value, err}
	}()

	select {
	case got := <-answers:
		return got.value, got.err
	case <-ctx.Done():
		var none T

		return none, errors.Wrap(ctx.Err(), "waiting for an answer from Telegram")
	}
}

// cutOff reports whether err is a request ended by the timer of timed, which
// cancelAfter made from ctx, and not by the caller.
func cutOff(ctx, timed context.Context, err error) bool {
	return errors.Is(err, context.Canceled) && timed.Err() != nil && ctx.Err() == nil
}

// waitForMessages counts the requests made before the wait against its
// timeout.
func waitForMessages(
	ctx context.Context, client telegram.Client, listener MessageListener,
	params *MessagesWaitParams, timeout time.Duration,
) (MessagesWaitResult, error) {
	setup, cancel := cancelAfter(ctx, timeout)
	defer cancel()

	wait := waiter{
		client: client, timeout: timeout, until: time.Now().Add(timeout),
		poll: waitPollInterval, minGap: waitMinReadGap,
	}

	var (
		after    int
		lastRead time.Time
	)

	stop, err := wait.prepare(setup, listener, params)
	defer stop()

	if err == nil {
		after, lastRead, err = wait.baseline(setup, params.AfterMessageID)
	}

	if cutOff(ctx, setup, err) {
		positioned, next := params.AfterMessageID != 0, "No position was read, "+nextStartsAnew
		if positioned {
			next = moreFollow
		}

		return MessagesWaitResult{
			TimedOut: true, HasMore: positioned, LastMessageID: params.AfterMessageID,
			Output: fmt.Sprintf("The %s timeout ran out before the wait could start. %s", timeout, next),
		}, nil
	}

	if err != nil {
		return MessagesWaitResult{}, err
	}

	return wait.run(ctx, after, lastRead)
}

// prepare resolves what the wait needs and starts listening. stop ends the
// listening and is never nil.
func (wait *waiter) prepare(
	ctx context.Context, listener MessageListener, params *MessagesWaitParams,
) (func(), error) {
	stop := func() {}

	peer, err := promptly(ctx, func() (telegram.InputPeer, error) { return wait.client.ResolvePeer(ctx, params.Peer) })
	if err != nil {
		return stop, telegramErr("failed to resolve peer", err)
	}

	filter, err := newWaitFilter(ctx, wait.client, params)
	if err != nil {
		return stop, err
	}

	// Listen BEFORE the first read: a message landing between the read
	// and the wait would otherwise go unnoticed until the next poll.
	listening := listener.Listen(peer)
	wait.peer, wait.filter, wait.signal = peer, &filter, listening.Signal

	return listening.Stop, nil
}

func waitTimeout(seconds int) (time.Duration, error) {
	if seconds == 0 {
		return defaultWaitTimeout * time.Second, nil
	}

	if seconds < 1 || seconds > maxWaitTimeout {
		return 0, ErrWaitTimeoutRange
	}

	return time.Duration(seconds) * time.Second, nil
}

func newWaitFilter(ctx context.Context, client telegram.Client, params *MessagesWaitParams) (NewMessageFilter, error) {
	from, err := promptly(ctx, func() (*telegram.InputPeer, error) {
		return resolveOptionalPeer(ctx, client, params.From, "from")
	})
	if err != nil {
		return NewMessageFilter{}, err
	}

	filter := NewMessageFilter{
		From: from, IncludeOwn: deref(params.IncludeOwn), ServiceActions: params.ServiceActions,
	}
	if filter.IncludeOwn {
		return filter, nil
	}

	self, err := promptly(ctx, func() (*telegram.User, error) { return client.GetSelf(ctx) })
	if err != nil {
		return NewMessageFilter{}, telegramErr("failed to identify the account", err)
	}

	if self != nil {
		filter.SelfID = self.ID
	}

	return filter, nil
}

// baseline is after, or, when after is 0, the newest message at call time.
// That read then doubles as the first look, and its time is returned: nothing
// on the page is newer than itself, and reading it again right away would
// break the minGap between reads.
func (wait *waiter) baseline(ctx context.Context, after int) (int, time.Time, error) {
	if after != 0 {
		return after, time.Time{}, nil
	}

	readAt := time.Now()

	newest, err := promptly(ctx, func() (int, error) { return NewestMessageID(ctx, wait.client, wait.peer, 0) })
	if err != nil {
		return 0, time.Time{}, telegramErr("failed to read the chat", err)
	}

	return newest, readAt, nil
}

// run waits for messages newer than after. A non-zero lastRead is the time
// of a read already made at that baseline, which stands in for the first.
func (wait *waiter) run(ctx context.Context, after int, lastRead time.Time) (MessagesWaitResult, error) {
	left := wait.timeout
	if !wait.until.IsZero() {
		left = time.Until(wait.until)
	}

	looks, cancel := cancelAfter(ctx, left+waitLastLookGrace)
	defer cancel()

	deadline := time.NewTimer(left)
	defer deadline.Stop()

	ticker := time.NewTicker(wait.poll)
	defer ticker.Stop()

	readAt, read, expired := lastRead, lastRead.IsZero(), false
	wait.seen = after

	for {
		if read {
			readAt = time.Now()

			result, found, err := wait.lookWithin(ctx, looks, after)
			if err != nil || found {
				return result, err
			}

			if expired {
				return wait.timedOut(after), nil
			}
		}

		read = true

		outcome, err := wait.rest(ctx, deadline.C, ticker.C, readAt)
		if err != nil {
			return MessagesWaitResult{}, err
		}

		if outcome == giveUp {
			return wait.timedOut(after), nil
		}

		expired = outcome == readLast
	}
}

// restOutcome is how a rest between reads ended.
type restOutcome int

const (
	readDue  restOutcome = iota // read again and keep waiting
	readLast                    // the timeout ran out during the pause: one last read is owed
	giveUp                      // the timeout ran out with no read owed
)

// rest blocks until the next read is due. With more to read already, that is
// as soon as minGap allows.
func (wait *waiter) rest(ctx context.Context, deadline, ticker <-chan time.Time, readAt time.Time) (restOutcome, error) {
	if !wait.behind {
		woken, err := wait.next(ctx, deadline, ticker)
		if err != nil || !woken {
			return giveUp, err
		}
	}

	// A signal may come right after a read; hold the next read back so a
	// burst of messages costs one read per minGap, not one per message.
	expired, err := wait.pause(ctx, deadline, time.Until(readAt.Add(wait.minGap)))
	if expired {
		return readLast, err
	}

	return readDue, err
}

// lookWithin is a look that ends the wait when the timer of timed cuts it off.
func (wait *waiter) lookWithin(ctx, timed context.Context, after int) (MessagesWaitResult, bool, error) {
	result, found, err := wait.look(timed)
	if cutOff(ctx, timed, err) {
		return wait.cutShort(after), true, nil
	}

	return result, found, err
}

// look reads one page and reports whether it ends the wait. A page the filter
// rejects whole does not, however many follow it. A truncated
// page does even when the filter rejects all of it: the awaited message may
// be among the unread older ones, and waiting on would report that none came.
func (wait *waiter) look(ctx context.Context) (MessagesWaitResult, bool, error) {
	page, err := promptly(ctx, func() (NewMessagePage, error) {
		return NewMessages(ctx, wait.client, wait.peer, 0, wait.seen, wait.filter)
	})
	if err != nil {
		return MessagesWaitResult{}, false, telegramErr("failed to read new messages", err)
	}

	if len(page.Fresh) == 0 && !page.Truncated {
		// The page can end below seen when the newest messages were deleted.
		wait.seen = max(wait.seen, page.Newest)
		wait.behind = page.HasMore

		return MessagesWaitResult{}, false, nil
	}

	return buildMessagesWaitResult(&page, len(wait.filter.ServiceActions) > 0), true, nil
}

// next blocks until a reason to read again. It reports false when the
// timeout ran out first.
func (wait *waiter) next(ctx context.Context, deadline, ticker <-chan time.Time) (bool, error) {
	select {
	case <-ctx.Done():
		return false, errors.Wrap(ctx.Err(), "waiting for messages")
	case <-deadline:
		return false, nil
	case <-wait.signal:
		return true, nil
	case <-ticker:
		return true, nil
	}
}

// pause sleeps for gap, cut short by cancellation or the deadline. It
// reports whether the deadline fired: its timer fires once, so the loop must
// be told, make its last read and stop, rather than wait on it again.
func (wait *waiter) pause(ctx context.Context, deadline <-chan time.Time, gap time.Duration) (bool, error) {
	// A read that outlasted the gap leaves both timers ready below, and select
	// would then pick either one.
	select {
	case <-deadline:
		return true, nil
	default:
	}

	pause := time.NewTimer(gap)
	defer pause.Stop()

	select {
	case <-ctx.Done():
		return false, errors.Wrap(ctx.Err(), "waiting for messages")
	case <-deadline:
		return true, nil
	case <-pause.C:
		return false, nil
	}
}

func (wait *waiter) timedOut(after int) MessagesWaitResult {
	output := fmt.Sprintf("No matching message after %d within %s", after, wait.timeout)
	if wait.behind {
		output = fmt.Sprintf("No matching message after %d up to %d. %s", after, wait.seen, moreFollow)
	}

	return MessagesWaitResult{TimedOut: true, HasMore: wait.behind, LastMessageID: wait.seen, Output: output}
}

// cutShort is the timeout of a wait whose last read did not finish.
func (wait *waiter) cutShort(after int) MessagesWaitResult {
	next := moreFollow
	if wait.seen == 0 {
		next = "The chat had no messages when the wait started, " + nextStartsAnew
	}

	return MessagesWaitResult{
		TimedOut: true, HasMore: wait.seen != 0, LastMessageID: wait.seen,
		Output: fmt.Sprintf("No matching message after %d was found before the last read was cut off after the %s timeout. %s",
			after, wait.timeout, next),
	}
}

const (
	moreFollow     = "More messages may follow: pass lastMessageId back as afterMessageId to read on."
	nextStartsAnew = "so a next call without afterMessageId starts from the newest message."
)

// buildMessagesWaitResult reports a page with new messages or a truncated
// one. lastMessageId is the newest message returned, or, when the filter
// rejected the whole page, the page's newest, so passing it back waits past
// the page instead of reading it again.
func buildMessagesWaitResult(page *NewMessagePage, service bool) MessagesWaitResult {
	msgs := page.Fresh
	output := formatMessages(msgs)
	last := page.Newest

	if len(msgs) == 0 {
		output = "No new message on the newest page passed the filter.\n"
	} else {
		last = msgs[len(msgs)-1].ID
	}

	if page.HasMore {
		output = moreFollow + "\n" + output
	}

	if page.Truncated {
		listArgs := fmt.Sprintf("offsetId %d", page.Oldest)
		if service {
			listArgs += fmt.Sprintf(" and type %q", telegram.MessageTypeService)
		}

		output = "More than one page of messages may have arrived; older ones may not have been read. " +
			"Page them from the message history with " + listArgs + ".\n" + output
	}

	return MessagesWaitResult{
		Count:         len(msgs),
		LastMessageID: last,
		HasMore:       page.HasMore,
		Truncated:     page.Truncated,
		Participants:  participantsFromMessages(msgs),
		Messages:      messagesToItems(msgs),
		Output:        output,
	}
}

func (r *MessagesWaitResult) addCompanionHint(registry *Registry) {
	if r.Truncated {
		// The first line is the sentence about the unread messages.
		paging, rest, _ := strings.Cut(r.Output, "\n")
		r.Output = paging + "\n" + registry.Mention(MessagesListTool, "%s reads the history.\n") + rest
	}
}

func serviceActionEnum() []any {
	actions := telegram.ServiceActions()
	values := make([]any, len(actions))

	for idx, action := range actions {
		values[idx] = action
	}

	return values
}

// MessagesWaitTool returns the MCP tool definition for tg_messages_wait.
func MessagesWaitTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_messages_wait",
		Description: "Wait until a new message arrives in a Telegram chat, then return it. " +
			"To wait for a reply, pass the messageId of the message you sent as afterMessageId: " +
			"a quick reply can land before this call starts, and the default baseline would then skip it. " +
			"To wait for a join, a pin or another service event, set serviceActions: ordinary messages then do not end the wait. " +
			"from matches the sender of the service message, normally who did it: a member somebody else added is in service.users, not in from. " +
			"Pass the returned lastMessageId back to keep waiting. It can be past messages the filter rejected: " +
			"to wait with another filter, pass the earlier afterMessageId again. " +
			fmt.Sprintf("Messages are normally read oldest first, up to %d at a time, and a page the filter rejects is followed by the next one, "+
				"about %d messages per second of timeoutSeconds. ",
				telegram.PageAfterLimit, telegram.DefaultLimit/int(waitMinReadGap.Seconds())) +
			"Expect hasMore when a lot has arrived: more may follow, nothing was skipped, and passing lastMessageId back reads on. " +
			"It can come with timedOut, when the backlog may not have been read to its end in time or a read was cut off. " +
			"truncated is rare: the server could not tell what follows afterMessageId, so the newest messages were read instead " +
			"and older ones may have been skipped (even with count 0). Page those from the message history. " +
			"It leaves service messages out by default: read it with type service for them",
		InputSchema: inputSchemaWithEnum[MessagesWaitParams]("serviceActions", serviceActionEnum()),
		Annotations: readOnlyAnnotations(),
	}
}
