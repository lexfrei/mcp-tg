package telegram

import (
	"context"
	"log/slog"
	"math"
)

// PageAfterLimit is how many messages above the position one forward read can
// return. The last slot of the server page goes to the message at or below the
// position, which shows that the page starts there.
const PageAfterLimit = maxHistoryPage - 1

// Why a forward read was not used.
const (
	reasonNoPosition   = "no usable position to read from"
	reasonNoAnchor     = "nothing at or below the position on the page"
	reasonNothingAbove = "only older messages on the page"
)

// GetPageAfter reads the messages right above after, in a chat or, when
// topicID is not 0, in one forum topic or reply thread.
//
// It relies on the negative add_offset of https://core.telegram.org/api/offsets.
// A page is consecutive but can come back shifted when messages are added or
// deleted during the request, so one with messages that do not show where it
// starts is dropped for the newest page.
func (w *Wrapper) GetPageAfter(ctx context.Context, peer InputPeer, topicID, after int) (PageAfter, error) {
	reason := reasonNoPosition

	if after > 0 && after < math.MaxInt32 {
		data, err := chatOrThreadPages(w.api, peer, topicID, -PageAfterLimit)(ctx, after+1, 0, maxHistoryPage)
		if err != nil {
			return PageAfter{}, err
		}

		above := countAbove(data.IDs, after)

		reason = forwardPageDoubt(above, len(data.IDs)-above)
		if reason == "" {
			return PageAfter{
				Messages: data.Messages, Oldest: data.NextOffset, Newest: data.Newest, HasMore: len(data.IDs) >= maxHistoryPage,
			}, nil
		}
	}

	if w.logger != nil {
		w.logger.DebugContext(ctx, "forward history read not used, reading the newest page",
			slog.String("reason", reason), slog.Int64("peer_id", peer.ID), slog.Int("topic_id", topicID), slog.Int("after", after))
	}

	newest, err := w.GetNewestPage(ctx, peer, topicID)

	return PageAfter{
		Messages: newest.Messages, Oldest: newest.Oldest, Newest: newest.Newest,
		// IDs can have gaps, so this can be set with nothing skipped.
		Truncated: newest.HasMore && newest.Oldest > after+1,
	}, err
}

func countAbove(ids []int, after int) int {
	above := 0

	for _, id := range ids {
		if id > after {
			above++
		}
	}

	return above
}

// forwardPageDoubt says why a page cannot be used, or returns "" when it can.
// An empty page is taken as nothing new so far. A concurrent deletion can empty
// one too, and that skips nothing, since the position stays where it is.
func forwardPageDoubt(above, atOrBelow int) string {
	switch {
	case above > 0 && atOrBelow == 0:
		return reasonNoAnchor
	case above == 0 && atOrBelow > 1:
		// What a server that ignored add_offset would send, new messages or not.
		return reasonNothingAbove
	default:
		return ""
	}
}
