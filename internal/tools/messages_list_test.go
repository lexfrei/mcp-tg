package tools

import (
	"context"
	"slices"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

func TestMessagesListHandler_RejectsLimitAboveCap(t *testing.T) {
	mock := &mockClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 1}}
	handler := NewMessagesListHandler(mock)

	over := maxMessagesListLimit + 1

	_, _, err := handler(context.Background(), nil, MessagesListParams{Peer: "@x", Limit: &over})
	if err == nil {
		t.Fatal("expected an error for a limit above the cap")
	}

	if !errors.Is(err, ErrLimitTooLarge) {
		t.Errorf("error = %v, want ErrLimitTooLarge", err)
	}

	if mock.getHistoryCalls != 0 {
		t.Errorf("getHistoryCalls = %d, want 0 (rejected before any RPC)", mock.getHistoryCalls)
	}
}

// The non-type path must surface the wrapper paginator's hasMore, not
// derive it from len-vs-limit: when the scan cap stops the walk with a
// short batch, len < limit would wrongly report "no more" and strand a
// caller. Here the pager signals more despite returning a single message.
func TestMessagesListHandler_HasMoreReflectsPagerSignal(t *testing.T) {
	limit := 100
	mock := &mockClient{
		peer:           telegram.InputPeer{Type: telegram.PeerUser, ID: 1},
		total:          5000,
		historyHasMore: true,
		messages:       []telegram.Message{{ID: 5, Type: "text", Text: "hi", Date: 1000}},
	}

	_, res, err := NewMessagesListHandler(mock)(context.Background(), nil, MessagesListParams{Peer: "@x", Limit: &limit})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !res.HasMore {
		t.Errorf("HasMore = false, want true (pager signalled more despite a short batch of %d)", res.Count)
	}

	// And the inverse: a false pager signal yields HasMore false even
	// when the batch happened to fill the requested limit.
	mockDone := &mockClient{
		peer:           telegram.InputPeer{Type: telegram.PeerUser, ID: 1},
		total:          1,
		historyHasMore: false,
		messages:       []telegram.Message{{ID: 5, Type: "text", Text: "hi", Date: 1000}},
	}

	_, resDone, err := NewMessagesListHandler(mockDone)(context.Background(), nil, MessagesListParams{Peer: "@x", Limit: &limit})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resDone.HasMore {
		t.Error("HasMore = true, want false (pager signalled no more)")
	}
}

func TestMessagesListHandler_RejectsNegativeLimit(t *testing.T) {
	mock := &mockClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 1}}
	handler := NewMessagesListHandler(mock)

	neg := -1

	_, _, err := handler(context.Background(), nil, MessagesListParams{Peer: "@x", Limit: &neg})
	if err == nil {
		t.Fatal("expected an error for a negative limit")
	}

	if !errors.Is(err, ErrNegativeLimit) {
		t.Errorf("error = %v, want ErrNegativeLimit", err)
	}

	if mock.getHistoryCalls != 0 {
		t.Errorf("getHistoryCalls = %d, want 0 (rejected before any RPC)", mock.getHistoryCalls)
	}
}

func TestMessagesListHandler_AllowsLimitAtCap(t *testing.T) {
	mock := &mockClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 1}}
	handler := NewMessagesListHandler(mock)

	atCap := maxMessagesListLimit

	_, _, err := handler(context.Background(), nil, MessagesListParams{Peer: "@x", Limit: &atCap})
	if err != nil {
		t.Fatalf("unexpected error at the cap: %v", err)
	}
}

func TestMessagesListHandler_ThreadsDateRangeIntoHistoryOpts(t *testing.T) {
	mock := &mockClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 1}}
	handler := NewMessagesListHandler(mock)

	from := 1000
	to := 2000

	_, _, err := handler(context.Background(), nil, MessagesListParams{Peer: "@x", FromDate: &from, ToDate: &to})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(mock.getHistoryOpts) == 0 {
		t.Fatal("expected a GetHistory call")
	}

	opts := mock.getHistoryOpts[0]
	if opts.OffsetDate != to {
		t.Errorf("OffsetDate = %d, want %d (toDate anchors the newest message)", opts.OffsetDate, to)
	}

	if opts.MinDate != from {
		t.Errorf("MinDate = %d, want %d (fromDate is the client-side floor)", opts.MinDate, from)
	}
}

func TestMessagesListHandler_RejectsInvertedDateRange(t *testing.T) {
	mock := &mockClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 1}}
	handler := NewMessagesListHandler(mock)

	from := 2000
	to := 1000

	_, _, err := handler(context.Background(), nil, MessagesListParams{Peer: "@x", FromDate: &from, ToDate: &to})
	if err == nil {
		t.Fatal("expected an error for fromDate > toDate")
	}

	if !errors.Is(err, ErrInvalidDateRange) {
		t.Errorf("error = %v, want ErrInvalidDateRange", err)
	}

	if mock.getHistoryCalls != 0 {
		t.Errorf("getHistoryCalls = %d, want 0 (rejected before any RPC)", mock.getHistoryCalls)
	}
}

func TestMessagesListHandler_RejectsNegativeDate(t *testing.T) {
	mock := &mockClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 1}}
	handler := NewMessagesListHandler(mock)

	from := -1

	_, _, err := handler(context.Background(), nil, MessagesListParams{Peer: "@x", FromDate: &from})
	if err == nil {
		t.Fatal("expected an error for a negative date")
	}

	if !errors.Is(err, ErrNegativeDate) {
		t.Errorf("error = %v, want ErrNegativeDate", err)
	}
}

// The type-filter path applies toDate only to its first RPC (offset_date
// anchors the first page) while the fromDate floor rides every page.
func TestMessagesListHandler_TypeFilterThreadsDateRange(t *testing.T) {
	from := 500
	to := 3000
	mock := &mockClient{
		peer:     telegram.InputPeer{Type: telegram.PeerUser, ID: 1},
		total:    1,
		messages: []telegram.Message{{ID: 5, Type: "text", Text: "hi", Date: 1000}},
	}
	handler := NewMessagesListHandler(mock)

	_, _, err := handler(context.Background(), nil, MessagesListParams{
		Peer: "@x", Type: "text", FromDate: &from, ToDate: &to,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	first := mock.getHistoryOpts[0]
	if first.OffsetDate != to {
		t.Errorf("first-page OffsetDate = %d, want %d", first.OffsetDate, to)
	}

	if first.MinDate != from {
		t.Errorf("first-page MinDate = %d, want %d", first.MinDate, from)
	}
}

// Across multiple type-filter pages, offset_date must anchor only the
// first RPC; later pages advance by offset_id and carry no offset_date,
// while the fromDate floor rides every page.
func TestMessagesListHandler_TypeFilterOffsetDateFirstPageOnly(t *testing.T) {
	from := 500
	to := 3000
	mock := &mockClient{
		historyHasMore: true,
		getHistoryFn: func(_ telegram.InputPeer, opts telegram.HistoryOpts) ([]telegram.Message, int, error) {
			switch opts.OffsetID {
			case 0:
				return typeFilterPage(1000, telegram.DefaultLimit, "photo"), 104, nil
			case 901:
				return []telegram.Message{
					{ID: 900, Date: 998, Type: "voice"},
					{ID: 899, Date: 997, Type: "voice"},
				}, 104, nil
			default:
				return nil, 104, nil
			}
		},
	}
	handler := NewMessagesListHandler(mock)

	limit := 2

	_, _, err := handler(context.Background(), nil, MessagesListParams{
		Peer: "@x", Type: "voice", Limit: &limit, FromDate: &from, ToDate: &to,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(mock.getHistoryOpts) < 2 {
		t.Fatalf("expected at least two GetHistory calls, got %d", len(mock.getHistoryOpts))
	}

	if got := mock.getHistoryOpts[0].OffsetDate; got != to {
		t.Errorf("first-page OffsetDate = %d, want %d", got, to)
	}

	if got := mock.getHistoryOpts[1].OffsetDate; got != 0 {
		t.Errorf("second-page OffsetDate = %d, want 0 (offset_date anchors the first page only)", got)
	}

	if got := mock.getHistoryOpts[1].MinDate; got != from {
		t.Errorf("second-page MinDate = %d, want %d (fromDate floor rides every page)", got, from)
	}
}

// A match left unreturned in the last page is still an older match, so
// hasMore must say so although the history itself has ended.
func TestMessagesListHandler_TypeFilterHasMoreCountsLeftoverMatches(t *testing.T) {
	for name, tc := range map[string]struct {
		photos int
		want   bool
	}{
		"matches left":     {photos: 11, want: true},
		"no matches left":  {photos: 10},
		"limit not filled": {photos: 9},
	} {
		limit := 10
		mock := &mockClient{messages: append(typeFilterPage(1000, tc.photos, "photo"), telegram.Message{ID: 900, Type: "voice"})}

		_, res, err := NewMessagesListHandler(mock)(context.Background(), nil, MessagesListParams{
			Peer: "@x", Type: "photo", Limit: &limit,
		})
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", name, err)
		}

		if res.HasMore != tc.want {
			t.Errorf("%s: HasMore = %v, want %v", name, res.HasMore, tc.want)
		}

		if want := min(tc.photos, limit); res.Count != want {
			t.Errorf("%s: Count = %d, want %d", name, res.Count, want)
		}
	}
}

func TestMessagesListHandler_TypeFilterStopsAtTheScanCap(t *testing.T) {
	mock := &mockClient{
		historyHasMore: true,
		getHistoryFn: func(_ telegram.InputPeer, opts telegram.HistoryOpts) ([]telegram.Message, int, error) {
			start := 100000
			if opts.OffsetID != 0 {
				start = opts.OffsetID - 1
			}

			return typeFilterPage(start, telegram.DefaultLimit, "voice"), 90000, nil
		},
	}

	_, res, err := NewMessagesListHandler(mock)(context.Background(), nil, MessagesListParams{Peer: "@x", Type: "photo"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if want := maxFilterScan / telegram.DefaultLimit; mock.getHistoryCalls != want {
		t.Errorf("GetHistory calls = %d, want %d", mock.getHistoryCalls, want)
	}

	if res.Count != 0 || !res.HasMore {
		t.Errorf("Count = %d, HasMore = %v, want 0 and true", res.Count, res.HasMore)
	}
}

// A short page of nothing but service messages must not end the scan while
// the pager reports older history: the filter reads them to keep its cursor
// moving, and drops them itself.
func TestMessagesListHandler_TypeFilterWalksPastServiceMessages(t *testing.T) {
	mock := &mockClient{historyHasMore: true}
	mock.getHistoryFn = func(_ telegram.InputPeer, opts telegram.HistoryOpts) ([]telegram.Message, int, error) {
		if opts.OffsetID == 971 {
			mock.historyHasMore = false

			return []telegram.Message{{ID: 900, Type: "photo"}}, 31, nil
		}

		if !opts.IncludeService {
			return nil, 31, nil
		}

		return typeFilterPage(1000, 30, telegram.MessageTypeService), 31, nil
	}

	_, res, err := NewMessagesListHandler(mock)(context.Background(), nil, MessagesListParams{Peer: "@x", Type: "photo"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(res.Messages) != 1 || res.Messages[0].ID != 900 || res.HasMore {
		t.Errorf("messages = %+v, hasMore = %v, want only photo 900 and no more", res.Messages, res.HasMore)
	}
}

// The type-filter path drives its own outer pagination loop, so each RPC
// it issues must be bounded to a single server page — otherwise it would
// double-page against GetHistory's internal pager.
func TestMessagesListHandler_TypeFilterBoundsPerRPCToOnePage(t *testing.T) {
	mock := &mockClient{
		peer:     telegram.InputPeer{Type: telegram.PeerUser, ID: 1},
		total:    5,
		messages: []telegram.Message{{ID: 5, Type: "text", Text: "hi", Date: 1000}},
	}
	handler := NewMessagesListHandler(mock)

	limit := 250

	_, _, err := handler(context.Background(), nil, MessagesListParams{Peer: "@x", Type: "text", Limit: &limit})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(mock.getHistoryOpts) == 0 {
		t.Fatal("expected at least one GetHistory call")
	}

	if got := mock.getHistoryOpts[0].Limit; got != telegram.DefaultLimit {
		t.Errorf("per-RPC Limit = %d, want %d (one server page)", got, telegram.DefaultLimit)
	}
}

// A negative topicId must fail, not fall through to the history of the
// whole chat.
func TestMessagesListHandler_RejectsANegativeTopic(t *testing.T) {
	mock := &mockClient{
		peer: telegram.InputPeer{Type: telegram.PeerChannel, ID: 10, AccessHash: 1},
	}

	topic := -3

	_, _, err := NewMessagesListHandler(mock)(context.Background(), nil,
		MessagesListParams{Peer: "@team", TopicID: &topic})
	if !errors.Is(err, ErrNegativeTopicID) || !errors.Is(err, ErrValidation) {
		t.Errorf("err = %v, want ErrNegativeTopicID as a validation error", err)
	}

	if mock.getHistoryCalls != 0 {
		t.Errorf("getHistoryCalls = %d, want 0 (rejected before any RPC)", mock.getHistoryCalls)
	}
}

// A positive topicId is a thread root, not only a forum topic:
// messages.getReplies also reads the comments under a broadcast channel
// post and a thread in a group without forums. So a chat that is not a
// forum must still reach GetTopicMessages, with no forum check on the way.
func TestMessagesListHandler_ThreadInANonForumChannel(t *testing.T) {
	mock := &mockClient{
		peer:     telegram.InputPeer{Type: telegram.PeerChannel, ID: 10, AccessHash: 1},
		group:    &telegram.GroupInfo{IsForum: false},
		messages: []telegram.Message{{ID: 43}},
		total:    1,
	}

	topic := 42

	_, res, err := NewMessagesListHandler(mock)(context.Background(), nil,
		MessagesListParams{Peer: "@news", TopicID: &topic})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if mock.lastTopicID != 42 || res.Count != 1 {
		t.Errorf("lastTopicID = %d, Count = %d; want the thread of 42 read", mock.lastTopicID, res.Count)
	}

	if mock.groupInfoCalls != 0 {
		t.Errorf("groupInfoCalls = %d, want 0 (no forum check on a read)", mock.groupInfoCalls)
	}
}

// chatHistory serves pages of a chat numbered newest down to 1 the way the
// wrapper does, so a test can page through it with real cursors. Service
// messages use up a page's slots even when they are left out of it.
func chatHistory(mock *mockClient, newest int, build func(id int) telegram.Message) {
	mock.getHistoryFn = func(_ telegram.InputPeer, opts telegram.HistoryOpts) ([]telegram.Message, int, error) {
		start := newest
		if opts.OffsetID != 0 {
			start = opts.OffsetID - 1
		}

		limit := opts.Limit
		if limit == 0 {
			limit = telegram.DefaultLimit
		}

		oldest := max(start-limit+1, 1)
		mock.historyHasMore = oldest > 1

		var msgs []telegram.Message

		for id := start; id >= oldest; id-- {
			msg := build(id)
			msg.ID = id

			if msg.Type != telegram.MessageTypeService || opts.IncludeService {
				msgs = append(msgs, msg)
			}
		}

		return msgs, newest, nil
	}
}

// listAllPages follows nextOffsetId until hasMore is false.
func listAllPages(t *testing.T, mock *mockClient, params MessagesListParams) ([]int, int) {
	t.Helper()

	var ids []int

	for call := 1; call <= 20; call++ {
		_, res, err := NewMessagesListHandler(mock)(context.Background(), nil, params)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		for idx := range res.Messages {
			ids = append(ids, res.Messages[idx].ID)
		}

		if !res.HasMore {
			if res.NextOffsetID != 0 {
				t.Errorf("nextOffsetId = %d on the last page, want none", res.NextOffsetID)
			}

			return ids, call
		}

		params.OffsetID = &res.NextOffsetID
	}

	t.Fatal("nextOffsetId never reached the end of the history")

	return nil, 0
}

func TestMessagesListHandler_NextOffsetIDWalksTheWholeHistory(t *testing.T) {
	mock := &mockClient{}
	chatHistory(mock, 25, func(int) telegram.Message { return telegram.Message{Type: "text"} })

	limit := 10

	ids, calls := listAllPages(t, mock, MessagesListParams{Peer: "@x", Limit: &limit})
	if len(ids) != 25 || ids[0] != 25 || ids[24] != 1 || calls != 3 {
		t.Errorf("walk returned %v in %d calls, want 25 down to 1 in 3", ids, calls)
	}
}

// Matches packed closer than the limit, and a stretch longer than the scan
// cap without any, both have to be passed without a loss or a repeat.
func TestMessagesListHandler_NextOffsetIDWalksEveryMatch(t *testing.T) {
	mock := &mockClient{}
	chatHistory(mock, 12000, func(id int) telegram.Message {
		if id > 11990 || id == 40 {
			return telegram.Message{Type: "photo"}
		}

		return telegram.Message{Type: "text"}
	})

	limit := 4

	ids, _ := listAllPages(t, mock, MessagesListParams{Peer: "@x", Type: "photo", Limit: &limit})

	want := []int{12000, 11999, 11998, 11997, 11996, 11995, 11994, 11993, 11992, 11991, 40}
	if !slices.Equal(ids, want) {
		t.Errorf("walk returned %v, want %v", ids, want)
	}
}

func TestMessagesListHandler_OnlyReplies(t *testing.T) {
	yes := true
	elsewhere := telegram.InputPeer{Type: telegram.PeerChannel, ID: 77}
	build := func(id int) telegram.Message {
		switch id {
		case 9:
			return telegram.Message{Type: "text", ReplyTo: &telegram.ReplyToInfo{MessageID: 8}}
		case 7:
			return telegram.Message{Type: "photo", ReplyTo: &telegram.ReplyToInfo{MessageID: 700, FromPeerID: &elsewhere}}
		case 5:
			return telegram.Message{Type: telegram.MessageTypeService, ReplyTo: &telegram.ReplyToInfo{MessageID: 4}}
		case 3:
			return telegram.Message{Type: telegram.MessageTypeService}
		default:
			return telegram.Message{Type: "text", TopicID: 2}
		}
	}

	for name, tc := range map[string]struct {
		params MessagesListParams
		want   []int
	}{
		"alone":               {params: MessagesListParams{OnlyReplies: &yes}, want: []int{9, 7}},
		"with a type":         {params: MessagesListParams{OnlyReplies: &yes, Type: "photo"}, want: []int{7}},
		"with service":        {params: MessagesListParams{OnlyReplies: &yes, IncludeService: &yes}, want: []int{9, 7, 5}},
		"with type service":   {params: MessagesListParams{OnlyReplies: &yes, Type: "service"}, want: []int{5}},
		"type without filter": {params: MessagesListParams{Type: "service"}, want: []int{5, 3}},
	} {
		mock := &mockClient{}
		chatHistory(mock, 10, build)

		tc.params.Peer = "@x"

		if ids, _ := listAllPages(t, mock, tc.params); !slices.Equal(ids, tc.want) {
			t.Errorf("%s: messages = %v, want %v", name, ids, tc.want)
		}
	}
}

func TestMessagesListHandler_OnlyRepliesReadsTheThread(t *testing.T) {
	yes := true
	topic := 7
	mock := &mockClient{messages: []telegram.Message{
		{ID: 9, ReplyTo: &telegram.ReplyToInfo{MessageID: 8}},
		{ID: 8},
	}}

	_, res, err := NewMessagesListHandler(mock)(context.Background(), nil, MessagesListParams{
		Peer: "@x", TopicID: &topic, OnlyReplies: &yes,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if mock.lastTopicID != topic || len(res.Messages) != 1 || res.Messages[0].ID != 9 {
		t.Errorf("topic = %d, messages = %+v, want topic 7 and only message 9", mock.lastTopicID, res.Messages)
	}
}

func TestMessagesListHandler_RepliesTo(t *testing.T) {
	here := telegram.InputPeer{Type: telegram.PeerChannel, ID: 1}
	elsewhere := telegram.InputPeer{Type: telegram.PeerChannel, ID: 77}
	target := 501

	mock := &mockClient{}
	chatHistory(mock, 1000, func(id int) telegram.Message {
		msg := telegram.Message{Type: "text", PeerID: here}

		switch id {
		case 990:
			msg.ReplyTo = &telegram.ReplyToInfo{MessageID: target}
		case 980:
			msg.ReplyTo = &telegram.ReplyToInfo{MessageID: target, FromPeerID: &elsewhere}
		case 970:
			msg.ReplyTo = &telegram.ReplyToInfo{MessageID: 990}
		case 502:
			msg.ReplyTo = &telegram.ReplyToInfo{MessageID: target, FromPeerID: &here}
		}

		return msg
	})

	ids, calls := listAllPages(t, mock, MessagesListParams{Peer: "@x", RepliesTo: &target})
	if want := []int{990, 502}; !slices.Equal(ids, want) || calls != 1 {
		t.Errorf("messages = %v in %d calls, want %v in 1", ids, calls, want)
	}

	// Pages of 100 from 1000 down: the target is the last message of the fifth.
	if mock.getHistoryCalls != 5 {
		t.Errorf("GetHistory calls = %d, want 5: nothing older than the target can reply to it", mock.getHistoryCalls)
	}
}

func TestMessagesListHandler_RejectsANegativeReplyTarget(t *testing.T) {
	target := -1
	mock := &mockClient{}

	_, _, err := NewMessagesListHandler(mock)(context.Background(), nil, MessagesListParams{Peer: "@x", RepliesTo: &target})
	if !errors.Is(err, ErrNegativeReplyTarget) {
		t.Errorf("error = %v, want ErrNegativeReplyTarget", err)
	}

	if mock.getHistoryCalls != 0 {
		t.Errorf("GetHistory was called %d times for a refused request", mock.getHistoryCalls)
	}
}
