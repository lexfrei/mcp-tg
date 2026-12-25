package telegram

import (
	"bytes"
	"context"
	"log/slog"
	"math"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// sliceRequest is what getHistory and getReplies have in common.
type sliceRequest struct {
	msgID, offsetID, addOffset, limit int
}

// sliceServer answers a history or thread read from ids, newest first, the way
// Telegram documents offset_id and add_offset. The flags are the ways it might
// answer otherwise.
type sliceServer struct {
	ids             []int
	ignoreAddOffset bool
	ignoreOffsets   bool
	fillsThePage    bool // a window reaching past the newest message is moved down, not cut
	missed          int  // messages that arrived between placing the window and reading it, negative for deleted ones
	err             error
	requests        []sliceRequest
}

func (srv *sliceServer) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	var req sliceRequest

	switch in := input.(type) {
	case *tg.MessagesGetHistoryRequest:
		req = sliceRequest{offsetID: in.OffsetID, addOffset: in.AddOffset, limit: in.Limit}
	case *tg.MessagesGetRepliesRequest:
		req = sliceRequest{msgID: in.MsgID, offsetID: in.OffsetID, addOffset: in.AddOffset, limit: in.Limit}
	default:
		return errUnexpectedRequest
	}

	srv.requests = append(srv.requests, req)

	if srv.err != nil {
		return srv.err
	}

	resp := &tg.MessagesMessagesSlice{Count: len(srv.ids)}
	for _, id := range srv.window(req) {
		resp.Messages = append(resp.Messages, &tg.Message{ID: id, PeerID: &tg.PeerUser{UserID: 1}, Date: 1000})
	}

	return encodeResp(resp, output)
}

func (srv *sliceServer) window(req sliceRequest) []int {
	start := 0

	if req.offsetID != 0 && !srv.ignoreOffsets {
		for start < len(srv.ids) && srv.ids[start] >= req.offsetID {
			start++
		}

		if !srv.ignoreAddOffset {
			start += req.addOffset - srv.missed
		}
	}

	end := start + req.limit
	if start < 0 && srv.fillsThePage {
		end = req.limit
	}

	return srv.ids[max(start, 0):min(max(end, 0), len(srv.ids))]
}

// idRange lists the IDs from newest down to oldest.
func idRange(newest, oldest int) []int {
	ids := make([]int, 0, newest-oldest+1)
	for id := newest; id >= oldest; id-- {
		ids = append(ids, id)
	}

	return ids
}

func readPageAfter(t *testing.T, srv *sliceServer, topicID, after int) (PageAfter, string) {
	t.Helper()

	var logs bytes.Buffer

	wrapper := &Wrapper{api: tg.NewClient(srv), cache: NewPeerCache()}
	wrapper.LogTo(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))

	page, err := wrapper.GetPageAfter(context.Background(), InputPeer{Type: PeerUser, ID: 1, AccessHash: 2}, topicID, after)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	return page, logs.String()
}

func TestGetPageAfter_ReadsForwardInOneRequest(t *testing.T) {
	gapped := append(idRange(600, 501), 10, 9)

	tests := map[string]struct {
		ids            []int
		after          int
		oldest, newest int
		hasMore        bool
	}{
		"backlog of several pages":     {ids: idRange(400, 1), after: 100, oldest: 100, newest: 199, hasMore: true},
		"position was deleted":         {ids: append(idRange(400, 101), 90, 89), after: 100, oldest: 90, newest: 199, hasMore: true},
		"gap in the IDs":               {ids: gapped, after: 10, oldest: 10, newest: 599, hasMore: true},
		"rest of the backlog":          {ids: gapped, after: 599, oldest: 599, newest: 600},
		"nothing new":                  {ids: idRange(400, 1), after: 400, oldest: 400, newest: 400},
		"newest messages were deleted": {ids: idRange(400, 1), after: 450, oldest: 400, newest: 400},
		"empty chat":                   {after: 10},
	}

	for name, tt := range tests {
		for _, topicID := range []int{0, 42} {
			srv := &sliceServer{ids: tt.ids}
			page, logs := readPageAfter(t, srv, topicID, tt.after)

			if page.Oldest != tt.oldest || page.Newest != tt.newest || page.HasMore != tt.hasMore || page.Truncated {
				t.Errorf("%s, topic %d: page = %d..%d, more %v, truncated %v; want %d..%d, more %v", name, topicID,
					page.Oldest, page.Newest, page.HasMore, page.Truncated, tt.oldest, tt.newest, tt.hasMore)
			}

			want := sliceRequest{msgID: topicID, offsetID: tt.after + 1, addOffset: -PageAfterLimit, limit: maxHistoryPage}
			if len(srv.requests) != 1 || srv.requests[0] != want {
				t.Errorf("%s, topic %d: requests = %+v, want only %+v", name, topicID, srv.requests, want)
			}

			if logs != "" {
				t.Errorf("%s, topic %d: logged a fallback: %s", name, topicID, logs)
			}
		}
	}
}

func TestGetPageAfter_WalksTheBacklogWithoutGaps(t *testing.T) {
	srv := &sliceServer{ids: append(idRange(1000, 700), idRange(450, 1)...)}

	var got []int

	after := 100

	for {
		page, _ := readPageAfter(t, srv, 0, after)

		for idx := len(page.Messages) - 1; idx >= 0; idx-- {
			if page.Messages[idx].ID > after {
				got = append(got, page.Messages[idx].ID)
			}
		}

		after = page.Newest

		if !page.HasMore {
			break
		}
	}

	if len(got) != 651 || got[0] != 101 || got[349] != 450 || got[350] != 700 || got[650] != 1000 {
		t.Errorf("walked %d messages, want 101..450 and 700..1000 once each", len(got))
	}
}

// Every answer that does not show it starts right above the position is
// replaced by the newest page, which reports what it may have missed.
func TestGetPageAfter_FallsBackToTheNewestPage(t *testing.T) {
	tests := map[string]struct {
		srv       sliceServer
		after     int
		newest    int
		truncated bool
		reason    string
	}{
		"add_offset ignored": {
			srv: sliceServer{ids: idRange(400, 1), ignoreAddOffset: true}, after: 100, newest: 400, truncated: true, reason: reasonNothingAbove,
		},
		"both offsets ignored": {
			srv: sliceServer{ids: idRange(400, 1), ignoreOffsets: true}, after: 100, newest: 400, truncated: true, reason: reasonNoAnchor,
		},
		"window moved up by new arrivals": {
			srv: sliceServer{ids: idRange(400, 1), missed: 5}, after: 350, newest: 400, reason: reasonNoAnchor,
		},
		"quiet chat with a filled page": {
			srv: sliceServer{ids: idRange(400, 1), fillsThePage: true}, after: 400, newest: 400, reason: reasonNothingAbove,
		},
		"nothing left at or below the position": {
			srv: sliceServer{ids: idRange(120, 101)}, after: 100, newest: 120, reason: reasonNoAnchor,
		},
		"no position":            {srv: sliceServer{ids: idRange(20, 1)}, newest: 20, reason: reasonNoPosition},
		"position past int32":    {srv: sliceServer{ids: idRange(20, 1)}, after: math.MaxInt32, newest: 20, reason: reasonNoPosition},
		"negative position":      {srv: sliceServer{ids: idRange(20, 1)}, after: -5, newest: 20, reason: reasonNoPosition},
		"no position, long chat": {srv: sliceServer{ids: idRange(400, 1)}, newest: 400, truncated: true, reason: reasonNoPosition},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			page, logs := readPageAfter(t, &tt.srv, 0, tt.after)

			if page.Newest != tt.newest || page.Truncated != tt.truncated || page.HasMore {
				t.Errorf("page = %d..%d, truncated %v, more %v; want newest %d, truncated %v",
					page.Oldest, page.Newest, page.Truncated, page.HasMore, tt.newest, tt.truncated)
			}

			last := tt.srv.requests[len(tt.srv.requests)-1]
			if last != (sliceRequest{limit: maxHistoryPage}) {
				t.Errorf("last request = %+v, want the newest page", last)
			}

			if strings.Count(logs, "\n") != 1 || !strings.Contains(logs, "level=DEBUG") || !strings.Contains(logs, tt.reason) {
				t.Errorf("logs = %q, want one DEBUG line with %q", logs, tt.reason)
			}
		})
	}
}

// A page that reaches the newest message and is filled up with older ones
// still shows what is new. It looks like one shifted by deletions, which leaves
// new messages above it, so it cannot say that nothing follows.
func TestGetPageAfter_AcceptsAFilledPageWithNewMessages(t *testing.T) {
	srv := &sliceServer{ids: idRange(400, 1), fillsThePage: true}

	page, _ := readPageAfter(t, srv, 0, 390)
	if page.Newest != 400 || !page.HasMore || page.Truncated || len(srv.requests) != 1 {
		t.Errorf("page up to %d, more %v, truncated %v in %d requests; want 400 in one, maybe more",
			page.Newest, page.HasMore, page.Truncated, len(srv.requests))
	}
}

func TestGetPageAfter_PageShiftedByDeletionsHasMore(t *testing.T) {
	srv := &sliceServer{ids: idRange(400, 1), missed: -5}

	page, _ := readPageAfter(t, srv, 0, 100)
	if page.Newest != 194 || !page.HasMore || page.Truncated || len(srv.requests) != 1 {
		t.Errorf("page up to %d, more %v, truncated %v in %d requests; want 194 in one, more to read",
			page.Newest, page.HasMore, page.Truncated, len(srv.requests))
	}
}

func TestGetPageAfter_ReturnsTheErrorWithoutASecondRead(t *testing.T) {
	srv := &sliceServer{err: tgerr.New(420, "FLOOD_WAIT_90")}
	wrapper := &Wrapper{api: tg.NewClient(srv), cache: NewPeerCache()}

	_, err := wrapper.GetPageAfter(context.Background(), InputPeer{Type: PeerUser, ID: 1, AccessHash: 2}, 0, 10)
	if !errors.Is(err, srv.err) || len(srv.requests) != 1 {
		t.Errorf("err = %v after %d requests, want the flood wait after one", err, len(srv.requests))
	}
}
