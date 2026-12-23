package tools

import (
	"context"
	"slices"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/internal/telegram"
)

// NewMessageFilter decides which new messages count.
type NewMessageFilter struct {
	From       *telegram.InputPeer // only this sender; nil = anyone
	IncludeOwn bool
	SelfID     int64 // the account's own user ID, read only without IncludeOwn
}

func (filter *NewMessageFilter) admits(msg *telegram.Message) bool {
	if filter.From != nil && (msg.FromID != filter.From.ID || msg.FromType != filter.From.Type) {
		return false
	}

	ownMessage := msg.FromType == telegram.PeerUser && msg.FromID == filter.SelfID

	return filter.IncludeOwn || !ownMessage
}

// NewestMessageID is the baseline for NewMessages: the newest visible
// message of the same one-page read. A one-message read would
// not do: service messages (a join, a pin, a call record) are dropped from
// the history, so a chat whose newest message is one would read as empty,
// the baseline would be 0, and the first read after it would hand back up to
// 100 OLD messages as new. When the whole page is service messages, 0 is
// safe: the read never pages, so a visible message can only enter that
// window by being newer than the page.
//
// A non-zero topicID reads one forum topic or reply thread instead of the
// whole chat.
func NewestMessageID(
	ctx context.Context, client telegram.Client, peer telegram.InputPeer, topicID int,
) (int, error) {
	msgs, _, err := readNewestPage(ctx, client, peer, topicID)
	if err != nil {
		return 0, err
	}

	newest := 0
	for idx := range msgs {
		newest = max(newest, msgs[idx].ID)
	}

	return newest, nil
}

// NewMessagePage is one read of a chat's newest messages: the ones above the
// baseline that pass the filter, oldest first, whether newer-than-baseline
// messages may lie beyond the page, and the page's oldest and newest IDs.
type NewMessagePage struct {
	Fresh          []telegram.Message
	Truncated      bool
	Oldest, Newest int
}

// NewMessages reads one page of up to 100 messages. When more than that
// arrived since after, the page holds only the newest and the rest are
// reported as truncated. A non-zero topicID reads one forum topic or reply
// thread instead of the whole chat.
func NewMessages(
	ctx context.Context, client telegram.Client, peer telegram.InputPeer, topicID, after int, filter *NewMessageFilter,
) (NewMessagePage, error) {
	msgs, hasMore, err := readNewestPage(ctx, client, peer, topicID)
	if err != nil {
		return NewMessagePage{}, err
	}

	page := NewMessagePage{Fresh: make([]telegram.Message, 0, len(msgs))}

	for idx := range msgs {
		if page.Oldest == 0 || msgs[idx].ID < page.Oldest {
			page.Oldest = msgs[idx].ID
		}

		page.Newest = max(page.Newest, msgs[idx].ID)

		if msgs[idx].ID > after && filter.admits(&msgs[idx]) {
			page.Fresh = append(page.Fresh, msgs[idx])
		}
	}

	// The page was full and even its oldest message is new: what arrived
	// between after and that one was not read.
	page.Truncated = hasMore && page.Oldest > after+1

	slices.SortFunc(page.Fresh, func(left, right telegram.Message) int { return left.ID - right.ID })

	return page, nil
}

func readNewestPage(
	ctx context.Context, client telegram.Client, peer telegram.InputPeer, topicID int,
) ([]telegram.Message, bool, error) {
	opts := telegram.HistoryOpts{Limit: telegram.DefaultLimit, SinglePage: true}

	if topicID != 0 {
		msgs, _, hasMore, err := client.GetTopicMessages(ctx, peer, topicID, opts)

		return msgs, hasMore, errors.Wrap(err, "reading the thread")
	}

	msgs, _, hasMore, err := client.GetHistory(ctx, peer, opts)

	return msgs, hasMore, errors.Wrap(err, "reading history")
}
