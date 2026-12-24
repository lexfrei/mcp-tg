package tools

import (
	"context"
	"slices"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

// NewMessageFilter decides which new messages count.
type NewMessageFilter struct {
	From       *telegram.InputPeer // only this sender; nil = anyone
	IncludeOwn bool
	SelfID     int64 // the account's own user ID, read only without IncludeOwn

	// ServiceActions selects service messages by action. Empty = ordinary messages only.
	ServiceActions []string
}

func (filter *NewMessageFilter) admits(msg *telegram.Message) bool {
	if !filter.admitsKind(msg.Service) {
		return false
	}

	if filter.From != nil && (msg.FromID != filter.From.ID || msg.FromType != filter.From.Type) {
		return false
	}

	// The sender alone misses a message sent under a channel identity.
	ownMessage := msg.Out || msg.FromType == telegram.PeerUser && msg.FromID == filter.SelfID

	return filter.IncludeOwn || !ownMessage
}

func (filter *NewMessageFilter) admitsKind(service *telegram.ServiceAction) bool {
	if service == nil {
		return len(filter.ServiceActions) == 0
	}

	return slices.Contains(filter.ServiceActions, service.Action)
}

// NewestMessageID is the baseline for NewMessages: the chat's newest message,
// of any kind. A non-zero topicID reads one forum topic or reply thread
// instead of the whole chat.
func NewestMessageID(
	ctx context.Context, client telegram.Client, peer telegram.InputPeer, topicID int,
) (int, error) {
	page, err := client.GetNewestPage(ctx, peer, topicID)

	return page.Newest, errors.Wrap(err, "reading the newest messages")
}

// NewMessagePage is one read of a chat's newest messages: the ones above the
// baseline that pass the filter, oldest first, whether newer-than-baseline
// messages may lie beyond the page, and the IDs the page spans, service
// messages included.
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
	read, err := client.GetNewestPage(ctx, peer, topicID)
	if err != nil {
		return NewMessagePage{}, errors.Wrap(err, "reading the newest messages")
	}

	page := NewMessagePage{
		Fresh: make([]telegram.Message, 0, len(read.Messages)),
		// The page was full and even its oldest message is new: what arrived
		// between after and that one was not read.
		Truncated: read.HasMore && read.Oldest > after+1,
		Oldest:    read.Oldest,
		Newest:    read.Newest,
	}

	for idx := range read.Messages {
		if read.Messages[idx].ID > after && filter.admits(&read.Messages[idx]) {
			page.Fresh = append(page.Fresh, read.Messages[idx])
		}
	}

	slices.SortFunc(page.Fresh, func(left, right telegram.Message) int { return left.ID - right.ID })

	return page, nil
}
