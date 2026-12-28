package tools

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	waitSelfID   = 1
	waitFriendID = 2
	waitOtherID  = 3
)

// fakeListener hands out one signal channel and lets the test fire it.
type fakeListener struct {
	signal  chan struct{}
	stopped bool
}

func newFakeListener() *fakeListener {
	return &fakeListener{signal: make(chan struct{}, 1)}
}

func (listener *fakeListener) Listen(telegram.InputPeer) telegram.Listener {
	return telegram.Listener{Signal: listener.signal, Stop: func() { listener.stopped = true }}
}

// historyScript serves the chat history newest first, and lets the test
// append messages while a wait is in progress.
type historyScript struct {
	mu    sync.Mutex
	msgs  []telegram.Message
	reads chan struct{} // receives once per read when non-nil
}

func (script *historyScript) add(msgs ...telegram.Message) {
	script.mu.Lock()
	defer script.mu.Unlock()

	script.msgs = append(msgs, script.msgs...)
}

func (script *historyScript) read(_ telegram.InputPeer, opts telegram.HistoryOpts) ([]telegram.Message, int, error) {
	script.mu.Lock()
	defer script.mu.Unlock()

	out := script.msgs
	if opts.Limit > 0 && len(out) > opts.Limit {
		out = out[:opts.Limit]
	}

	if script.reads != nil {
		script.reads <- struct{}{}
	}

	return append([]telegram.Message(nil), out...), len(script.msgs), nil
}

func waitMessage(id int, from int64) telegram.Message {
	return telegram.Message{ID: id, FromID: from, FromType: telegram.PeerUser, Text: "msg"}
}

func newWaitMock(script *historyScript) *mockClient {
	return &mockClient{
		peer:         telegram.InputPeer{Type: telegram.PeerUser, ID: waitFriendID, AccessHash: 1},
		user:         &telegram.User{ID: waitSelfID},
		getHistoryFn: script.read,
	}
}

func TestMessagesWait_ReturnsMessagesAlreadyNewerThanAfter(t *testing.T) {
	script := &historyScript{}
	script.add(waitMessage(10, waitFriendID), waitMessage(11, waitFriendID), waitMessage(12, waitFriendID))

	handler := NewMessagesWaitHandler(newWaitMock(script), newFakeListener())

	_, result, err := handler(context.Background(), nil, MessagesWaitParams{Peer: "@friend", AfterMessageID: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result.TimedOut || result.Count != 2 {
		t.Fatalf("result = %+v, want two messages", result)
	}

	if result.Messages[0].ID != 11 || result.Messages[1].ID != 12 || result.LastMessageID != 12 {
		t.Errorf("messages = %d, %d (last %d), want 11, 12 oldest first", result.Messages[0].ID,
			result.Messages[1].ID, result.LastMessageID)
	}
}

// Without afterMessageId only messages arriving during the call count: the
// one already there when it starts is the baseline, not the answer.
func TestMessagesWait_DefaultBaselineIsTheNewestMessage(t *testing.T) {
	script := &historyScript{reads: make(chan struct{}, 4)}
	script.add(waitMessage(10, waitFriendID))

	listener := newFakeListener()
	handler := NewMessagesWaitHandler(newWaitMock(script), listener)

	done := make(chan MessagesWaitResult, 1)

	go func() {
		_, result, err := handler(context.Background(), nil, MessagesWaitParams{Peer: "@friend", TimeoutSeconds: 5})
		if err != nil {
			t.Errorf("unexpected error: %v", err)
		}

		done <- result
	}()

	<-script.reads // the baseline, which is also the first look

	script.add(waitMessage(11, waitFriendID))
	listener.signal <- struct{}{}

	result := <-done
	if result.Count != 1 || result.Messages[0].ID != 11 {
		t.Fatalf("result = %+v, want only message 11", result)
	}

	if !listener.stopped {
		t.Error("the listener was not released")
	}
}

func TestMessagesWait_SkipsOwnMessagesUnlessAsked(t *testing.T) {
	script := &historyScript{}
	script.add(waitMessage(11, waitSelfID), waitMessage(12, waitFriendID))

	handler := NewMessagesWaitHandler(newWaitMock(script), newFakeListener())

	_, result, err := handler(context.Background(), nil, MessagesWaitParams{Peer: "@friend", AfterMessageID: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result.Count != 1 || result.Messages[0].ID != 12 {
		t.Errorf("default wait returned %+v, want only the friend's message 12", result.Messages)
	}

	_, result, err = handler(context.Background(), nil,
		MessagesWaitParams{Peer: "@friend", AfterMessageID: 10, IncludeOwn: new(true)})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result.Count != 2 {
		t.Errorf("includeOwn wait returned %d messages, want 2", result.Count)
	}
}

func TestMessagesWait_FromFilter(t *testing.T) {
	script := &historyScript{}
	script.add(waitMessage(11, waitOtherID), waitMessage(12, waitFriendID))

	mock := newWaitMock(script)
	handler := NewMessagesWaitHandler(mock, newFakeListener())

	_, result, err := handler(context.Background(), nil,
		MessagesWaitParams{Peer: "@friend", From: "@friend", AfterMessageID: 10})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result.Count != 1 || result.Messages[0].ID != 12 {
		t.Errorf("returned %+v, want only message 12 from the sender", result.Messages)
	}
}

func TestMessagesWait_TimesOut(t *testing.T) {
	script := &historyScript{}
	script.add(waitMessage(10, waitFriendID))

	handler := NewMessagesWaitHandler(newWaitMock(script), newFakeListener())

	_, result, err := handler(context.Background(), nil, MessagesWaitParams{Peer: "@friend", TimeoutSeconds: 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !result.TimedOut || result.Count != 0 || result.LastMessageID != 10 {
		t.Errorf("result = %+v, want a timeout that reports the baseline 10", result)
	}
}

func TestMessagesWait_RejectsTimeoutOutOfRange(t *testing.T) {
	handler := NewMessagesWaitHandler(&mockClient{}, newFakeListener())

	for _, seconds := range []int{-1, maxWaitTimeout + 1} {
		result, _, err := handler(context.Background(), nil, MessagesWaitParams{Peer: "@friend", TimeoutSeconds: seconds})
		if !errors.Is(err, ErrWaitTimeoutRange) || result == nil || !result.IsError {
			t.Errorf("timeoutSeconds=%d: err = %v, want ErrWaitTimeoutRange", seconds, err)
		}
	}
}

func TestMessagesWait_EmptyPeer(t *testing.T) {
	handler := NewMessagesWaitHandler(&mockClient{}, newFakeListener())

	_, _, err := handler(context.Background(), nil, MessagesWaitParams{})
	if !errors.Is(err, ErrPeerRequired) {
		t.Errorf("err = %v, want ErrPeerRequired", err)
	}
}

// Telegram marks what the account sent, whoever the message is credited to.
func TestMessagesWait_OutgoingMarkMakesAMessageOwn(t *testing.T) {
	noSender := telegram.Message{ID: 11, Out: true}
	asChannel := telegram.Message{ID: 12, Out: true, FromID: 500, FromType: telegram.PeerChannel}

	script := &historyScript{}
	script.add(waitMessage(13, waitFriendID), asChannel, noSender)

	handler := NewMessagesWaitHandler(newWaitMock(script), newFakeListener())

	for _, includeOwn := range []bool{false, true} {
		want := 1
		if includeOwn {
			want = 3
		}

		_, result, err := handler(context.Background(), nil,
			MessagesWaitParams{Peer: "@friend", AfterMessageID: 10, IncludeOwn: &includeOwn, TimeoutSeconds: 1})
		if err != nil || result.Count != want || result.LastMessageID != 13 {
			t.Errorf("includeOwn %v: result = %+v, err = %v; want %d messages up to 13", includeOwn, result, err, want)
		}
	}
}

func serviceMessage(id int, from int64, action string) telegram.Message {
	return telegram.Message{
		ID: id, FromID: from, FromType: telegram.PeerUser, Type: telegram.MessageTypeService,
		Service: &telegram.ServiceAction{Action: action},
	}
}

func TestMessagesWait_ServiceActions(t *testing.T) {
	script := &historyScript{}
	script.add(
		serviceMessage(16, waitOtherID, telegram.ServiceMemberJoined),
		serviceMessage(15, waitSelfID, telegram.ServiceMessagePinned),
		serviceMessage(14, waitFriendID, telegram.ServiceMessagePinned),
		serviceMessage(13, waitFriendID, telegram.ServiceMemberJoined),
		waitMessage(12, waitFriendID),
	)

	pin := []string{telegram.ServiceMessagePinned}
	join := []string{telegram.ServiceMemberJoined}
	both := []string{telegram.ServiceMessagePinned, telegram.ServiceMemberJoined}

	tests := map[string]struct {
		params MessagesWaitParams
		want   []int
	}{
		"unset returns ordinary messages only": {want: []int{12}},
		"one action":                           {params: MessagesWaitParams{ServiceActions: join}, want: []int{13, 16}},
		"several actions":                      {params: MessagesWaitParams{ServiceActions: both}, want: []int{13, 14, 16}},
		"from is who did it":                   {params: MessagesWaitParams{ServiceActions: join, From: "2"}, want: []int{13}},
		"own action when asked":                {params: MessagesWaitParams{ServiceActions: pin, IncludeOwn: new(true)}, want: []int{14, 15}},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			tt.params.Peer, tt.params.AfterMessageID, tt.params.TimeoutSeconds = "@friend", 11, 1

			_, result, err := NewMessagesWaitHandler(newWaitMock(script), newFakeListener())(
				context.Background(), nil, tt.params)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			var got []int
			for idx := range result.Messages {
				got = append(got, result.Messages[idx].ID)
			}

			if !slices.Equal(got, tt.want) {
				t.Errorf("returned %v, want %v", got, tt.want)
			}
		})
	}
}

// A service message is not returned, but the baseline must count it.
func TestMessagesWait_BaselineSurvivesAServiceNewestMessage(t *testing.T) {
	mock := newWaitMock(&historyScript{})
	mock.newestPage = &telegram.NewestPage{
		Messages: []telegram.Message{
			serviceMessage(11, waitFriendID, telegram.ServiceMemberJoined),
			waitMessage(10, waitFriendID), waitMessage(9, waitFriendID),
		},
		Oldest: 9, Newest: 11,
	}

	_, result, err := NewMessagesWaitHandler(mock, newFakeListener())(
		context.Background(), nil, MessagesWaitParams{Peer: "@friend", TimeoutSeconds: 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !result.TimedOut || result.Count != 0 || result.LastMessageID != 11 ||
		!strings.Contains(result.Output, "after 11 ") {
		t.Errorf("result = %+v, want a timeout at baseline 11", result)
	}
}

// A hundred joins push the awaited message off the page and leave nothing on
// it to return. The wait must say so, and not again from where it left off.
func TestMessagesWait_FullPageOfServiceMessagesIsTruncated(t *testing.T) {
	mock := newWaitMock(&historyScript{})
	joins := make([]telegram.Message, 0, telegram.DefaultLimit)
	for id := 151; id >= 52; id-- {
		joins = append(joins, serviceMessage(id, waitFriendID, telegram.ServiceMemberJoined))
	}

	mock.newestPage = &telegram.NewestPage{Messages: joins, Oldest: 52, Newest: 151, HasMore: true}

	handler := NewMessagesWaitHandler(mock, newFakeListener())

	_, result, err := handler(context.Background(), nil,
		MessagesWaitParams{Peer: "@friend", AfterMessageID: 1, TimeoutSeconds: 1})
	if err != nil || !result.Truncated || result.Count != 0 || result.LastMessageID != 151 {
		t.Fatalf("result = %+v, err = %v; want truncated at 151 with no messages", result, err)
	}

	if !strings.Contains(result.Output, "message history with offsetId 52") {
		t.Errorf("output = %q, want it to point below the page", result.Output)
	}

	_, result, err = handler(context.Background(), nil,
		MessagesWaitParams{Peer: "@friend", AfterMessageID: result.LastMessageID, TimeoutSeconds: 1})
	if err != nil || !result.TimedOut || result.Truncated {
		t.Errorf("result = %+v, err = %v; want a timeout from the new position", result, err)
	}
}

// When more than a page arrived since afterMessageId, the result says so
// instead of silently skipping the older ones.
func TestMessagesWait_ReportsTruncationPastOnePage(t *testing.T) {
	script := &historyScript{}
	for id := 2; id <= 151; id++ {
		script.add(waitMessage(id, waitFriendID))
	}

	mock := newWaitMock(script)
	mock.historyHasMore = true

	_, result, err := NewMessagesWaitHandler(mock, newFakeListener())(
		context.Background(), nil, MessagesWaitParams{Peer: "@friend", AfterMessageID: 1, TimeoutSeconds: 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !result.Truncated || result.Count != 100 || result.Messages[0].ID != 52 || result.LastMessageID != 151 {
		t.Errorf("truncated = %v, count = %d, lastMessageId = %d; want truncated, 100 messages 52..151",
			result.Truncated, result.Count, result.LastMessageID)
	}
}

func TestMessagesWait_NoTruncationWhenThePageCoversTheGap(t *testing.T) {
	script := &historyScript{}
	script.add(waitMessage(11, waitFriendID), waitMessage(10, waitFriendID))

	mock := newWaitMock(script)
	mock.historyHasMore = true

	_, result, err := NewMessagesWaitHandler(mock, newFakeListener())(
		context.Background(), nil, MessagesWaitParams{Peer: "@friend", AfterMessageID: 10, TimeoutSeconds: 1})
	if err != nil || result.Truncated || result.Count != 1 {
		t.Errorf("result = %+v, err = %v; want message 11, not truncated", result, err)
	}
}

// A stream of wake-ups must not turn into a read per message.
func TestWaiter_SignalsInARowCostBoundedReads(t *testing.T) {
	var (
		mu    sync.Mutex
		reads int
	)

	mock := newWaitMock(&historyScript{})
	mock.getHistoryFn = func(telegram.InputPeer, telegram.HistoryOpts) ([]telegram.Message, int, error) {
		mu.Lock()
		reads++
		mu.Unlock()

		return nil, 0, nil
	}

	signal := make(chan struct{}, 1)
	stop := make(chan struct{})

	go func() {
		for {
			select {
			case <-stop:
				return
			case signal <- struct{}{}:
			default:
			}

			time.Sleep(time.Millisecond)
		}
	}()

	wait := waiter{
		client: mock, peer: mock.peer, filter: &NewMessageFilter{}, signal: signal,
		timeout: 500 * time.Millisecond, poll: time.Hour, minGap: 100 * time.Millisecond,
	}

	result, err := wait.run(context.Background(), 0, time.Time{})

	close(stop)

	if err != nil || !result.TimedOut {
		t.Fatalf("result = %+v, err = %v; want a timeout", result, err)
	}

	mu.Lock()
	defer mu.Unlock()

	// 500ms at one read per 100ms, plus the first read and the one the
	// deadline cuts short.
	if reads > 7 {
		t.Errorf("reads = %d over 500ms of constant signals, want at most 7", reads)
	}
}

func TestMessagesWait_AcceptsTheTimeoutBounds(t *testing.T) {
	for _, seconds := range []int{1, maxWaitTimeout} {
		got, err := waitTimeout(seconds)
		if err != nil || got != time.Duration(seconds)*time.Second {
			t.Errorf("timeoutSeconds=%d: got %v, %v", seconds, got, err)
		}
	}
}

func TestMessagesWait_PropagatesClientErrors(t *testing.T) {
	errBoom := errors.New("boom")

	for name, mock := range map[string]*mockClient{
		"ResolvePeer": func() *mockClient {
			mock := newWaitMock(&historyScript{})
			mock.resolvePeerFn = func(string) (telegram.InputPeer, error) { return telegram.InputPeer{}, errBoom }

			return mock
		}(),
		"GetSelf": func() *mockClient {
			mock := newWaitMock(&historyScript{})
			mock.err = errBoom

			return mock
		}(),
		"GetHistory": func() *mockClient {
			mock := newWaitMock(&historyScript{})
			mock.getHistoryFn = func(telegram.InputPeer, telegram.HistoryOpts) ([]telegram.Message, int, error) {
				return nil, 0, errBoom
			}

			return mock
		}(),
	} {
		result, _, err := NewMessagesWaitHandler(mock, newFakeListener())(
			context.Background(), nil, MessagesWaitParams{Peer: "@friend", TimeoutSeconds: 1})
		if !errors.Is(err, errBoom) || result == nil || !result.IsError {
			t.Errorf("%s failing: err = %v, want it passed through as a tool error", name, err)
		}
	}
}

func TestMessagesWait_StopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	started := time.Now()

	result, _, err := NewMessagesWaitHandler(newWaitMock(&historyScript{}), newFakeListener())(
		ctx, nil, MessagesWaitParams{Peer: "@friend", TimeoutSeconds: 60})
	if !errors.Is(err, context.Canceled) || result == nil || !result.IsError {
		t.Errorf("err = %v, want context.Canceled as a tool error", err)
	}

	if time.Since(started) > 5*time.Second {
		t.Error("the wait did not stop on cancellation")
	}
}

// The reviewer's case: the reply is the oldest new message and a busy chat
// buried it under a full page that the from filter rejects. The wait must
// report the truncation at once, not wait out the timeout with none found.
func TestMessagesWait_TruncatedPageEndsTheWaitWhenTheFilterRejectsIt(t *testing.T) {
	script := &historyScript{}
	script.add(waitMessage(2, waitFriendID))

	for id := 3; id <= 151; id++ {
		script.add(waitMessage(id, waitOtherID))
	}

	mock := newWaitMock(script)
	mock.historyHasMore = true

	started := time.Now()

	_, result, err := NewMessagesWaitHandler(mock, newFakeListener())(context.Background(), nil,
		MessagesWaitParams{Peer: "@friend", From: "2", AfterMessageID: 1, TimeoutSeconds: 5})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result.TimedOut || !result.Truncated || result.Count != 0 {
		t.Fatalf("result = %+v, want truncated with no messages, not a timeout", result)
	}

	if result.LastMessageID != 151 {
		t.Errorf("lastMessageId = %d, want the page's newest 151 so the next call waits past it",
			result.LastMessageID)
	}

	if !strings.Contains(result.Output, "message history with offsetId 52") {
		t.Errorf("output = %q, want it to point at the history below the page's oldest message", result.Output)
	}

	if time.Since(started) > 2*time.Second {
		t.Error("the truncated page did not end the wait at once")
	}
}

// Traffic the filter rejects adds up to more than a page over a long wait. The
// wait read every page of it, so nothing was missed and it must go on.
func TestWaiter_RejectedPagesDoNotAddUpToATruncation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		script := &historyScript{reads: make(chan struct{}, 8)}
		for id := 1; id <= 100; id++ {
			script.add(waitMessage(id, waitOtherID))
		}

		mock := newWaitMock(script)
		mock.historyHasMore = true
		signal := make(chan struct{}, 1)

		wait := waiter{
			client: mock, peer: mock.peer, filter: &NewMessageFilter{From: &mock.peer}, signal: signal,
			timeout: 300 * time.Millisecond, poll: time.Hour, minGap: time.Millisecond,
		}

		go func() {
			for _, last := range []int{160, 220} {
				<-script.reads

				for id := last - 59; id <= last; id++ {
					script.add(waitMessage(id, waitOtherID))
				}

				signal <- struct{}{}
			}
		}()

		result, err := wait.run(context.Background(), 100, time.Time{})
		if err != nil || !result.TimedOut || result.Truncated {
			t.Fatalf("result = %+v, err = %v; want a timeout, not a truncation", result, err)
		}

		if result.LastMessageID != 220 {
			t.Errorf("lastMessageId = %d, want 220: the next wait must not start below what this one read", result.LastMessageID)
		}
	})
}

// Deleting the newest messages leaves the page below the baseline.
func TestWaiter_TimeoutNeverReportsBelowTheBaseline(t *testing.T) {
	script := &historyScript{}
	script.add(waitMessage(5, waitFriendID))

	mock := newWaitMock(script)
	wait := waiter{
		client: mock, peer: mock.peer, filter: &NewMessageFilter{}, signal: make(chan struct{}),
		timeout: 20 * time.Millisecond, poll: time.Hour, minGap: time.Millisecond,
	}

	result, err := wait.run(context.Background(), 10, time.Time{})
	if err != nil || !result.TimedOut || result.LastMessageID != 10 {
		t.Errorf("result = %+v, err = %v; want a timeout at 10", result, err)
	}
}

// The history leaves service messages out by default, so the advice to page
// it must say how to see the ones the wait is for.
func TestMessagesWait_TruncationAdviceFindsWhatTheWaitIsFor(t *testing.T) {
	mock := newWaitMock(&historyScript{})
	mock.newestPage = &telegram.NewestPage{Oldest: 52, Newest: 151, HasMore: true}

	for name, tt := range map[string]struct {
		actions []string
		want    string
	}{
		"ordinary messages": {want: "message history with offsetId 52.\n"},
		"service events":    {actions: []string{telegram.ServiceMemberJoined}, want: `message history with offsetId 52 and type "service".`},
	} {
		_, result, err := NewMessagesWaitHandler(mock, newFakeListener())(context.Background(), nil,
			MessagesWaitParams{Peer: "@friend", AfterMessageID: 1, TimeoutSeconds: 1, ServiceActions: tt.actions})
		if err != nil || !result.Truncated {
			t.Fatalf("%s: result = %+v, err = %v; want truncated", name, result, err)
		}

		if !strings.Contains(result.Output, tt.want) {
			t.Errorf("%s: output = %q, want %q in it", name, result.Output, tt.want)
		}
	}
}

// The default baseline is read once and serves as the first look, so the
// first wait read keeps minGap from it instead of repeating it at once.
func TestWaiter_BaselineReadIsTheFirstLook(t *testing.T) {
	var (
		mu    sync.Mutex
		reads []time.Time
	)

	mock := newWaitMock(&historyScript{})
	mock.getHistoryFn = func(telegram.InputPeer, telegram.HistoryOpts) ([]telegram.Message, int, error) {
		mu.Lock()
		defer mu.Unlock()

		reads = append(reads, time.Now())

		return []telegram.Message{waitMessage(10, waitFriendID)}, 1, nil
	}

	signal := make(chan struct{}, 1)
	signal <- struct{}{}

	wait := waiter{
		client: mock, peer: mock.peer, filter: &NewMessageFilter{}, signal: signal,
		timeout: 500 * time.Millisecond, poll: time.Hour, minGap: 200 * time.Millisecond,
	}

	after, lastRead, err := wait.baseline(context.Background(), 0)
	if err != nil {
		t.Fatalf("baseline: %v", err)
	}

	result, err := wait.run(context.Background(), after, lastRead)
	if err != nil || !result.TimedOut || result.LastMessageID != 10 {
		t.Fatalf("result = %+v, err = %v; want a timeout at baseline 10", result, err)
	}

	mu.Lock()
	defer mu.Unlock()

	if len(reads) < 2 {
		t.Fatalf("reads = %d, want the baseline and the read the signal asked for", len(reads))
	}

	if gap := reads[1].Sub(reads[0]); gap < wait.minGap {
		t.Errorf("the first two reads were %v apart, want at least %v", gap, wait.minGap)
	}
}

// The deadline lands while a read is held back by minGap: the wait still
// makes its last read, and a message that arrived in time is returned.
func TestWaiter_DeadlineDuringPauseMakesALastRead(t *testing.T) {
	script := &historyScript{reads: make(chan struct{}, 4)}
	script.add(waitMessage(10, waitFriendID))

	mock := newWaitMock(script)
	signal := make(chan struct{}, 1)

	wait := waiter{
		client: mock, peer: mock.peer, filter: &NewMessageFilter{}, signal: signal,
		timeout: 200 * time.Millisecond, poll: time.Hour, minGap: 5 * time.Second,
	}

	go func() {
		<-script.reads

		script.add(waitMessage(11, waitFriendID))
		signal <- struct{}{}
	}()

	started := time.Now()

	result, err := wait.run(context.Background(), 10, time.Time{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result.TimedOut || result.Count != 1 || result.Messages[0].ID != 11 {
		t.Fatalf("result = %+v, want message 11 from the last read, not a timeout", result)
	}

	if elapsed := time.Since(started); elapsed >= wait.minGap {
		t.Errorf("returned after %v: the deadline did not cut the %v pause short", elapsed, wait.minGap)
	}
}

func TestWaiter_CancellationDuringPause(t *testing.T) {
	script := &historyScript{reads: make(chan struct{}, 4)}
	script.add(waitMessage(10, waitFriendID))

	mock := newWaitMock(script)
	signal := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())

	defer cancel()

	wait := waiter{
		client: mock, peer: mock.peer, filter: &NewMessageFilter{}, signal: signal,
		timeout: time.Minute, poll: time.Hour, minGap: 5 * time.Second,
	}

	go func() {
		<-script.reads

		signal <- struct{}{}

		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	started := time.Now()

	_, err := wait.run(ctx, 10, time.Time{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}

	if elapsed := time.Since(started); elapsed >= wait.minGap {
		t.Errorf("returned after %v: cancellation did not cut the %v pause short", elapsed, wait.minGap)
	}
}

// forwardFrom answers GetPageAfter from script, a page at a time.
func forwardFrom(script *historyScript) func(int) telegram.PageAfter {
	return func(after int) telegram.PageAfter {
		msgs, _, _ := script.read(telegram.InputPeer{}, telegram.HistoryOpts{})

		above := slices.IndexFunc(msgs, func(msg telegram.Message) bool { return msg.ID <= after })
		msgs = msgs[max(0, above-telegram.PageAfterLimit) : above+1]

		return telegram.PageAfter{
			Messages: msgs, Newest: msgs[0].ID, Oldest: msgs[len(msgs)-1].ID, HasMore: above >= telegram.PageAfterLimit,
		}
	}
}

func TestMessagesWait_HasMoreReadsOnFromLastMessageID(t *testing.T) {
	const page = telegram.PageAfterLimit

	script := &historyScript{}
	for id := 1; id <= page+6; id++ {
		script.add(waitMessage(id, waitFriendID))
	}

	mock := newWaitMock(script)
	mock.pageAfterFn = forwardFrom(script)
	handler := NewMessagesWaitHandler(mock, newFakeListener())

	_, result, err := handler(context.Background(), nil, MessagesWaitParams{Peer: "@friend", AfterMessageID: 1})
	if err != nil || !result.HasMore || result.Truncated || result.Count != page || result.LastMessageID != page+1 {
		t.Fatalf("hasMore %v, truncated %v, %d messages up to %d, err = %v; want the first %d and hasMore",
			result.HasMore, result.Truncated, result.Count, result.LastMessageID, err, page)
	}

	if !strings.HasPrefix(result.Output, moreFollow+"\n") {
		t.Errorf("output does not open with how to read on: %.100q", result.Output)
	}

	_, result, err = handler(context.Background(), nil,
		MessagesWaitParams{Peer: "@friend", AfterMessageID: result.LastMessageID})
	if err != nil || result.HasMore || result.Count != 5 || result.LastMessageID != page+6 {
		t.Errorf("hasMore %v, %d messages up to %d, err = %v; want the last 5",
			result.HasMore, result.Count, result.LastMessageID, err)
	}
}

// The awaited reply is behind two pages the filter rejects. Nothing signals
// the wait, so only reading on finds it.
func TestWaiter_ReadsPastRejectedPages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const reply = 2*telegram.PageAfterLimit + 2

		script := &historyScript{}
		for id := 1; id < reply; id++ {
			script.add(waitMessage(id, waitOtherID))
		}

		script.add(waitMessage(reply, waitFriendID))

		mock := newWaitMock(script)
		mock.pageAfterFn = forwardFrom(script)
		wait := waiter{
			client: mock, peer: mock.peer, filter: &NewMessageFilter{From: &mock.peer}, signal: make(chan struct{}),
			timeout: time.Minute, poll: time.Hour, minGap: waitMinReadGap,
		}

		started := time.Now()

		result, err := wait.run(context.Background(), 1, time.Time{})
		if err != nil || result.TimedOut || result.Count != 1 || result.LastMessageID != reply {
			t.Fatalf("result = %+v, err = %v; want message %d", result, err, reply)
		}

		if elapsed := time.Since(started); elapsed != 2*waitMinReadGap {
			t.Errorf("three pages took %v, want one gap of %v between each two", elapsed, waitMinReadGap)
		}
	})
}

// A backlog too long for the timeout must not read as "nothing came", also
// when each read outlasts the gap between two.
func TestWaiter_TimeoutInsideABacklogSaysSo(t *testing.T) {
	for name, readTime := range map[string]time.Duration{"quick reads": 0, "slow reads": 2 * waitMinReadGap} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				defer time.Sleep(readTime) // the bubble must outlive a read the wait gave up on

				script := &historyScript{}
				for id := 1; id <= 10*telegram.PageAfterLimit; id++ {
					script.add(waitMessage(id, waitOtherID))
				}

				mock := newWaitMock(script)
				forward := forwardFrom(script)
				mock.pageAfterFn = func(after int) telegram.PageAfter {
					time.Sleep(readTime)

					return forward(after)
				}

				wait := waiter{
					client: mock, peer: mock.peer, filter: &NewMessageFilter{From: &mock.peer}, signal: make(chan struct{}),
					timeout: 11 * time.Second, poll: time.Hour, minGap: waitMinReadGap,
				}

				started := time.Now()

				result, err := wait.run(context.Background(), 1, time.Time{})
				if err != nil || !result.TimedOut || !result.HasMore || result.Truncated {
					t.Fatalf("result = %+v, err = %v; want a timeout with more to read", result, err)
				}

				if pages := (result.LastMessageID - 1) / telegram.PageAfterLimit; pages < 2 || !strings.HasSuffix(result.Output, moreFollow) {
					t.Errorf("read %d pages, output = %q; want at least 2 and how to read on", pages, result.Output)
				}

				if elapsed := time.Since(started); elapsed > wait.timeout+waitLastLookGrace {
					t.Errorf("a %v wait took %v", wait.timeout, elapsed)
				}
			})
		})
	}
}

// A page can be exactly full with nothing left, and a gap in the IDs looks like
// a skipped message, so the output must not state either as a fact.
func TestMessagesWait_OutputDoesNotClaimWhatItCannotKnow(t *testing.T) {
	const page = telegram.PageAfterLimit

	full := &historyScript{}
	for id := 1; id <= page+1; id++ {
		full.add(waitMessage(id, waitFriendID))
	}

	exactlyFull := newWaitMock(full)
	exactlyFull.pageAfterFn = forwardFrom(full)

	gapped := newWaitMock(&historyScript{})
	gapped.newestPage = &telegram.NewestPage{Oldest: 52, Newest: 151, HasMore: true}

	for name, tt := range map[string]struct {
		mock *mockClient
		want string
	}{
		"exactly one page of messages":  {mock: exactlyFull, want: "More messages may follow"},
		"gap in the IDs below the page": {mock: gapped, want: "may have arrived; older ones may not have been read"},
	} {
		_, result, err := NewMessagesWaitHandler(tt.mock, newFakeListener())(context.Background(), nil,
			MessagesWaitParams{Peer: "@friend", AfterMessageID: 1, TimeoutSeconds: 1})
		if err != nil || !strings.Contains(result.Output, tt.want) {
			t.Errorf("%s: err = %v, output = %.120q; want %q in it", name, err, result.Output, tt.want)
		}
	}
}

// slowClient delays one of the calls a wait makes and gives the call up when the
// context ends, or linger later, as an RPC does on a connection gone silent.
type slowClient struct {
	*mockClient

	call   string
	delay  time.Duration
	linger time.Duration
}

func (slow slowClient) ResolvePeer(ctx context.Context, ref string) (telegram.InputPeer, error) {
	err := slow.stall(ctx, "ResolvePeer")
	if err != nil {
		return telegram.InputPeer{}, err
	}

	return slow.mockClient.ResolvePeer(ctx, ref)
}

func (slow slowClient) GetSelf(ctx context.Context) (*telegram.User, error) {
	err := slow.stall(ctx, "GetSelf")
	if err != nil {
		return nil, err
	}

	return slow.mockClient.GetSelf(ctx)
}

func (slow slowClient) GetNewestPage(
	ctx context.Context, peer telegram.InputPeer, topicID int,
) (telegram.NewestPage, error) {
	err := slow.stall(ctx, "GetNewestPage")
	if err != nil {
		return telegram.NewestPage{}, err
	}

	return slow.mockClient.GetNewestPage(ctx, peer, topicID)
}

func (slow slowClient) GetPageAfter(
	ctx context.Context, peer telegram.InputPeer, topicID, after int,
) (telegram.PageAfter, error) {
	err := slow.stall(ctx, "GetPageAfter")
	if err != nil {
		return telegram.PageAfter{}, err
	}

	return slow.mockClient.GetPageAfter(ctx, peer, topicID, after)
}

func (slow slowClient) stall(ctx context.Context, call string) error {
	if call != slow.call {
		return nil
	}

	_, bounded := ctx.Deadline()
	if bounded {
		return errors.New("the request carries a deadline")
	}

	select {
	case <-ctx.Done():
		time.Sleep(slow.linger)

		return errors.Wrap(ctx.Err(), call)
	case <-time.After(slow.delay):
		return nil
	}
}

func TestMessagesWait_TimeoutCoversTheSetup(t *testing.T) {
	const timeout = 20 * time.Second

	for name, setup := range map[string]struct {
		call  string
		delay time.Duration
		after int
	}{
		"slow resolution":           {call: "ResolvePeer", delay: time.Minute},
		"slow resolution, baseline": {call: "ResolvePeer", delay: time.Minute, after: 7},
		"slow own ID":               {call: "GetSelf", delay: time.Minute},
		"slow baseline read":        {call: "GetNewestPage", delay: time.Minute},
		"setup within the timeout":  {call: "ResolvePeer", delay: 15 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := slowClient{
					mockClient: newWaitMock(&historyScript{}), call: setup.call, delay: setup.delay, linger: time.Minute,
				}

				defer time.Sleep(client.linger) // the bubble must outlive a request the wait gave up on

				started := time.Now()

				result, got, err := NewMessagesWaitHandler(client, newFakeListener())(context.Background(), nil,
					MessagesWaitParams{Peer: "@friend", AfterMessageID: setup.after, TimeoutSeconds: 20})
				if err != nil || result != nil {
					t.Fatalf("result = %+v, err = %v; want a timeout, not an error", result, err)
				}

				if !got.TimedOut || got.Count != 0 || got.LastMessageID != setup.after {
					t.Errorf("got %+v, want timedOut at %d", got, setup.after)
				}

				if unread := setup.delay > timeout && setup.after != 0; got.HasMore != unread {
					t.Errorf("hasMore = %v, want %v: only a known position can be read on from", got.HasMore, unread)
				}

				startsAnew := strings.Contains(got.Output, "No position was read, so a next call without afterMessageId starts from the newest message")
				if timedOutInSetup := setup.delay > timeout; startsAnew != (timedOutInSetup && setup.after == 0) {
					t.Errorf("output = %q; it must say where a next call starts exactly when no position is known", got.Output)
				}

				if waited := time.Since(started); waited != timeout {
					t.Errorf("the call took %v, want %v", waited, timeout)
				}
			})
		})
	}
}

func TestMessagesWait_TimeoutCoversALook(t *testing.T) {
	for name, tt := range map[string]struct {
		after int
		want  string
	}{
		"position given": {after: 7, want: moreFollow},
		"empty chat":     {want: "a next call without afterMessageId starts from the newest message"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := slowClient{
					mockClient: newWaitMock(&historyScript{}), call: "GetPageAfter", delay: time.Hour, linger: time.Minute,
				}

				defer time.Sleep(client.linger)

				started := time.Now()

				_, got, err := NewMessagesWaitHandler(client, newFakeListener())(t.Context(), nil,
					MessagesWaitParams{Peer: "@friend", AfterMessageID: tt.after, TimeoutSeconds: 20})
				if err != nil || !got.TimedOut || got.HasMore != (tt.after != 0) || got.LastMessageID != tt.after {
					t.Fatalf("got %+v, err = %v; want a timeout at %d, with hasMore only where a position can be read on from", got, err, tt.after)
				}

				if !strings.Contains(got.Output, "cut off") || !strings.Contains(got.Output, tt.want) {
					t.Errorf("output = %q, want the cut-off read and %q in it", got.Output, tt.want)
				}

				if waited := time.Since(started); waited != 20*time.Second+waitLastLookGrace {
					t.Errorf("the call took %v, want the timeout and %v", waited, waitLastLookGrace)
				}
			})
		})
	}
}

// The look owed at the timeout starts when the time is already up.
func TestMessagesWait_LastLookGetsTheGrace(t *testing.T) {
	for name, tt := range map[string]struct {
		delay time.Duration
		found bool
	}{
		"within the grace": {delay: waitLastLookGrace / 2, found: true},
		"past the grace":   {delay: 2 * waitLastLookGrace},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				script := &historyScript{}
				script.add(waitMessage(10, waitFriendID))

				client := slowClient{mockClient: newWaitMock(script), call: "GetPageAfter", delay: tt.delay}
				signal := make(chan struct{}, 1)

				wait := waiter{
					client: client, peer: client.peer, filter: &NewMessageFilter{}, signal: signal,
					timeout: time.Second, poll: time.Hour, minGap: time.Minute,
				}

				script.add(waitMessage(11, waitFriendID))
				signal <- struct{}{}

				result, err := wait.run(t.Context(), 10, time.Now())
				if err != nil || result.TimedOut == tt.found || (result.Count == 1) != tt.found {
					t.Errorf("result = %+v, err = %v; want found = %v", result, err, tt.found)
				}
			})
		})
	}
}

func TestMessagesWait_CallerCancellationDuringALookIsNotATimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := slowClient{mockClient: newWaitMock(&historyScript{}), call: "GetPageAfter", delay: time.Hour}
		ctx, cancel := context.WithCancel(t.Context())

		defer time.AfterFunc(5*time.Second, cancel).Stop()

		_, _, err := NewMessagesWaitHandler(client, newFakeListener())(ctx, nil,
			MessagesWaitParams{Peer: "@friend", AfterMessageID: 7, TimeoutSeconds: 20})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	})
}

// progressAt is a progress notification and when the client got it, counted
// from the start of the call.
type progressAt struct {
	after  time.Duration
	params mcp.ProgressNotificationParams
}

// waitSession calls tg_messages_wait through a real session, since what a
// client sees of a wait in progress exists only on the wire.
type waitSession struct {
	*mcp.ClientSession

	mu       sync.Mutex
	started  time.Time
	progress []progressAt
}

func newWaitSession(
	t *testing.T, client telegram.Client, listener MessageListener, sending ...mcp.Middleware,
) *waitSession {
	t.Helper()

	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	server.AddSendingMiddleware(sending...)
	mcp.AddTool(server, MessagesWaitTool(), NewMessagesWaitHandler(client, listener))

	session := &waitSession{started: time.Now()}
	clientSide, serverSide := mcp.NewInMemoryTransports()

	_, err := server.Connect(t.Context(), serverSide, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}

	session.ClientSession, err = mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
			session.mu.Lock()
			defer session.mu.Unlock()

			session.progress = append(session.progress, progressAt{time.Since(session.started), *req.Params})
		},
	}).Connect(t.Context(), clientSide, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}

	return session
}

func (session *waitSession) wait(ctx context.Context, token any, seconds int) (*mcp.CallToolResult, error) {
	params := &mcp.CallToolParams{
		Name:      "tg_messages_wait",
		Arguments: map[string]any{"peer": "@friend", "afterMessageId": 10, "timeoutSeconds": seconds},
	}
	if token != nil {
		params.SetProgressToken(token)
	}

	result, err := session.CallTool(ctx, params)

	return result, errors.Wrap(err, "call tg_messages_wait")
}

// reported closes the session and returns when each notification came, having
// left time for a late one to show up.
func (session *waitSession) reported(t *testing.T) []time.Duration {
	t.Helper()

	time.Sleep(3 * waitProgressInterval)
	synctest.Wait()

	err := session.Close()
	if err != nil {
		t.Errorf("close: %v", err)
	}

	session.mu.Lock()
	defer session.mu.Unlock()

	times := make([]time.Duration, len(session.progress))
	for idx, sent := range session.progress {
		times[idx] = sent.after
	}

	return times
}

func TestMessagesWait_ReportsProgressWhileTheChatIsIdle(t *testing.T) {
	const seconds = 50

	tests := map[string]struct {
		token  any
		client telegram.Client
		want   []time.Duration
	}{
		"token":    {token: "tok", client: newWaitMock(&historyScript{}), want: []time.Duration{waitProgressInterval, 2 * waitProgressInterval}},
		"no token": {client: newWaitMock(&historyScript{})},
		"token, setup hangs": {
			token:  "tok",
			client: slowClient{mockClient: newWaitMock(&historyScript{}), call: "ResolvePeer", delay: time.Hour},
			want:   []time.Duration{waitProgressInterval, 2 * waitProgressInterval},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				session := newWaitSession(t, tt.client, newFakeListener())

				result, err := session.wait(t.Context(), tt.token, seconds)
				if err != nil || result.IsError {
					t.Fatalf("result = %+v, err = %v; want a timeout", result, err)
				}

				if took := time.Since(session.started); took != seconds*time.Second {
					t.Errorf("the call took %v, want its timeout of %ds", took, seconds)
				}

				if got := session.reported(t); !slices.Equal(got, tt.want) {
					t.Fatalf("progress came at %v, want %v", got, tt.want)
				}

				for idx, sent := range session.progress {
					if sent.params.ProgressToken != tt.token || sent.params.Message == "" ||
						sent.params.Progress != tt.want[idx].Seconds() {
						t.Errorf("notification %d = %+v, want token %v, a message and the seconds waited", idx, sent.params, tt.token)
					}
				}
			})
		})
	}
}

func TestMessagesWait_ArrivalEndsAWaitThatReportsProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const arrival = waitProgressInterval + 5*time.Second

		script := &historyScript{}
		listener := newFakeListener()
		session := newWaitSession(t, newWaitMock(script), listener)

		time.AfterFunc(arrival, func() {
			script.add(waitMessage(11, waitFriendID))
			listener.signal <- struct{}{}
		})

		result, err := session.wait(t.Context(), "tok", maxWaitTimeout)
		if err != nil || result.IsError {
			t.Fatalf("result = %+v, err = %v; want the message", result, err)
		}

		if took := time.Since(session.started); took != arrival {
			t.Errorf("the call took %v, want it to end with the arrival at %v", took, arrival)
		}

		if got := session.reported(t); !slices.Equal(got, []time.Duration{waitProgressInterval}) {
			t.Errorf("progress came at %v, want only %v", got, waitProgressInterval)
		}
	})
}

func TestMessagesWait_CancellationStopsProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		session := newWaitSession(t, newWaitMock(&historyScript{}), newFakeListener())
		ctx, cancel := context.WithTimeout(t.Context(), waitProgressInterval+5*time.Second)

		defer cancel()

		_, err := session.wait(ctx, "tok", maxWaitTimeout)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want the caller's deadline", err)
		}

		if got := session.reported(t); !slices.Equal(got, []time.Duration{waitProgressInterval}) {
			t.Errorf("progress came at %v, want only %v", got, waitProgressInterval)
		}
	})
}

// The context here outlives the call, unlike the one a session gives it, so
// only the wait itself can stop the reporting. synctest fails on a goroutine
// left behind.
func TestMessagesWait_ReportingEndsWithTheCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, result, err := NewMessagesWaitHandler(newWaitMock(&historyScript{}), newFakeListener())(
			context.Background(), requestWithToken("tok"), MessagesWaitParams{Peer: "@friend", TimeoutSeconds: 50})
		if err != nil || !result.TimedOut {
			t.Errorf("result = %+v, err = %v; want a timeout", result, err)
		}
	})
}

// The wait times out while a notification is still being sent.
func TestMessagesWait_NoProgressFollowsTheAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const sendingTakes = 5 * time.Second

		var sent atomic.Bool

		slowly := func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				if method != "notifications/progress" {
					return next(ctx, method, req)
				}

				time.Sleep(sendingTakes)
				defer sent.Store(true)

				return next(ctx, method, req)
			}
		}

		session := newWaitSession(t, newWaitMock(&historyScript{}), newFakeListener(), slowly)

		_, err := session.wait(t.Context(), "tok", int(waitProgressInterval.Seconds())+1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if !sent.Load() {
			t.Error("the answer came while a progress notification was still being sent")
		}

		session.reported(t)
	})
}
