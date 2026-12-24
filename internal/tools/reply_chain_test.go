package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

var chainPeer = telegram.InputPeer{Type: telegram.PeerChannel, ID: 1}

// chainMock serves messages 1 to newest, each answering the one before it.
// Message 1 answers nothing.
func chainMock(newest int, edit func(msg *telegram.Message)) *mockClient {
	return &mockClient{
		peer: chainPeer,
		getMessagesFn: func(ids []int) []telegram.Message {
			msg := telegram.Message{ID: ids[0], PeerID: chainPeer, Type: telegram.MessageTypeText}
			if msg.ID > 1 {
				msg.ReplyTo = &telegram.ReplyToInfo{MessageID: msg.ID - 1}
			}

			if edit != nil {
				edit(&msg)
			}

			if msg.ID == 0 || msg.ID > newest {
				return nil
			}

			return []telegram.Message{msg}
		},
	}
}

func readChain(t *testing.T, mock *mockClient, from, limit int) MessagesListResult {
	t.Helper()

	_, res, err := NewMessagesListHandler(mock)(context.Background(), nil, MessagesListParams{
		Peer: "@x", ReplyChain: &from, Limit: &limit,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	return res
}

func itemIDs(items []MessageItem) []int {
	ids := make([]int, 0, len(items))
	for idx := range items {
		ids = append(ids, items[idx].ID)
	}

	return ids
}

func TestReplyChain_EndsWhereNoParentCanBeRead(t *testing.T) {
	here := chainPeer
	elsewhere := telegram.InputPeer{Type: telegram.PeerChannel, ID: 77}

	for name, tc := range map[string]struct {
		edit func(msg *telegram.Message)
		want []int
	}{
		"first message": {want: []int{5, 4, 3, 2, 1}},
		"deleted parent": {want: []int{5, 4, 3}, edit: func(msg *telegram.Message) {
			if msg.ID == 2 {
				msg.ID = 0
			}
		}},
		"reply into another chat": {want: []int{5, 4, 3}, edit: func(msg *telegram.Message) {
			if msg.ID == 3 {
				msg.ReplyTo.FromPeerID = &elsewhere
			}
		}},
		"header naming this chat": {want: []int{5, 4, 3, 2, 1}, edit: func(msg *telegram.Message) {
			if msg.ReplyTo != nil {
				msg.ReplyTo.FromPeerID = &here
			}
		}},
		"service parent": {want: []int{5, 4, 3, 2, 1}, edit: func(msg *telegram.Message) {
			if msg.ID == 3 {
				msg.Type = telegram.MessageTypeService
			}
		}},
	} {
		res := readChain(t, chainMock(5, tc.edit), 5, 0)

		if got := itemIDs(res.Messages); !slices.Equal(got, tc.want) {
			t.Errorf("%s: chain = %v, want %v", name, got, tc.want)
		}

		if res.HasMore || res.NextOffsetID != 0 {
			t.Errorf("%s: hasMore = %v, nextOffsetId = %d, want an ended chain", name, res.HasMore, res.NextOffsetID)
		}

		if res.Count != len(tc.want) || res.Total != len(tc.want) || res.Output == "" || len(res.Messages) != res.Count {
			t.Errorf("%s: count = %d, total = %d, output %q", name, res.Count, res.Total, res.Output)
		}
	}
}

func TestReplyChain_DepthLimit(t *testing.T) {
	for name, tc := range map[string]struct {
		limit, newest, want int
		more                bool
	}{
		"default":            {newest: 90, want: 20, more: true},
		"lower limit":        {limit: 3, newest: 90, want: 3, more: true},
		"above the default":  {limit: 30, newest: 90, want: 30, more: true},
		"above the cap":      {limit: 1000, newest: 90, want: 50, more: true},
		"ends at the limit":  {limit: 5, newest: 5, want: 5},
		"shorter than limit": {limit: 9, newest: 5, want: 5},
	} {
		calls := 0
		mock := chainMock(tc.newest, func(*telegram.Message) { calls++ })

		res := readChain(t, mock, tc.newest, tc.limit)
		if res.Count != tc.want || calls != tc.want || res.HasMore != tc.more {
			t.Errorf("%s: %d messages in %d requests, hasMore = %v; want %d and %v",
				name, res.Count, calls, res.HasMore, tc.want, tc.more)
		}
	}
}

// Every parent but the last one's is in the chain already, so resolving them
// must not ask for them again.
func TestReplyChain_ResolvesParentsFromTheChain(t *testing.T) {
	from, yes, calls := 3, true, 0
	mock := chainMock(3, func(msg *telegram.Message) {
		calls++
		msg.Text = "body"
		msg.FromID = 42
	})

	_, res, err := NewMessagesListHandler(mock)(context.Background(), nil, MessagesListParams{
		Peer: "@x", ReplyChain: &from, ResolveReplies: &yes,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if calls != 3 || res.Messages[0].ReplyToMessage == nil || res.Messages[1].ReplyToMessage == nil {
		t.Errorf("%d requests, messages = %+v, want 3 requests and both parents attached", calls, res.Messages)
	}

	if len(res.Participants) != 1 {
		t.Errorf("participants = %+v, want the one sender", res.Participants)
	}
}

func TestReplyChain_AskedForMessageMissing(t *testing.T) {
	from := 9

	res, _, err := NewMessagesListHandler(chainMock(5, nil))(context.Background(), nil, MessagesListParams{
		Peer: "@x", ReplyChain: &from,
	})
	if !errors.Is(err, ErrMessageNotFound) || !res.IsError {
		t.Errorf("error = %v, want ErrMessageNotFound", err)
	}
}

func TestReplyChain_ErrorMidWalkFailsTheCall(t *testing.T) {
	refused := errors.New("refused")
	from := 5
	mock := chainMock(5, nil)
	mock.getMessagesErrFn = func(ids []int) error {
		if ids[0] == 3 {
			return refused
		}

		return nil
	}

	_, res, err := NewMessagesListHandler(mock)(context.Background(), nil, MessagesListParams{Peer: "@x", ReplyChain: &from})
	if !errors.Is(err, refused) || res.Count != 0 {
		t.Errorf("error = %v, count = %d, want the refusal and no partial chain", err, res.Count)
	}
}

func TestReplyChain_RejectsHistoryParameters(t *testing.T) {
	from, value, negative, yes := 5, 7, -1, true

	for name, tc := range map[string]struct {
		params MessagesListParams
		want   error
	}{
		"topicId":     {MessagesListParams{TopicID: &value}, ErrReplyChainCombined},
		"offsetId":    {MessagesListParams{OffsetID: &value}, ErrReplyChainCombined},
		"fromDate":    {MessagesListParams{FromDate: &value}, ErrReplyChainCombined},
		"toDate":      {MessagesListParams{ToDate: &value}, ErrReplyChainCombined},
		"type":        {MessagesListParams{Type: "photo"}, ErrReplyChainCombined},
		"onlyReplies": {MessagesListParams{OnlyReplies: &yes}, ErrReplyChainCombined},
		"repliesTo":   {MessagesListParams{RepliesTo: &value}, ErrReplyChainCombined},
		"negative":    {MessagesListParams{ReplyChain: &negative}, ErrNegativeReplyTarget},
	} {
		tc.params.Peer = "@x"
		if tc.params.ReplyChain == nil {
			tc.params.ReplyChain = &from
		}

		_, _, err := NewMessagesListHandler(chainMock(5, nil))(context.Background(), nil, tc.params)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: error = %v, want %v", name, err, tc.want)
		}
	}
}

// A client that sends every parameter with its default must still get a chain.
func TestReplyChain_AcceptsDefaultsSpelledOut(t *testing.T) {
	from, zero, no := 5, 0, false

	_, res, err := NewMessagesListHandler(chainMock(5, nil))(context.Background(), nil, MessagesListParams{
		Peer: "@x", ReplyChain: &from, TopicID: &zero, OffsetID: &zero, FromDate: &zero, ToDate: &zero,
		OnlyReplies: &no, RepliesTo: &zero, IncludeService: &no,
	})
	if err != nil || res.Count != 5 {
		t.Errorf("error = %v, count = %d, want the whole chain", err, res.Count)
	}
}

func TestReplyChain_SchemaStatesTheDepth(t *testing.T) {
	schema, err := json.Marshal(MessagesListTool().InputSchema)
	if err != nil {
		t.Fatalf("marshal the input schema: %v", err)
	}

	want := fmt.Sprintf("limit: default %d, max %d", defaultReplyChainDepth, maxReplyChainDepth)
	if !strings.Contains(string(schema), want) {
		t.Errorf("the input schema does not state %q", want)
	}
}
