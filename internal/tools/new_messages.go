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

// NewMessagePage is one read of what follows a baseline: the messages that
// pass the filter, oldest first, and the IDs the page spans, service messages
// included. HasMore says that more may follow above Newest. Truncated says that
// some between the baseline and Oldest may have been skipped.
type NewMessagePage struct {
	Fresh              []telegram.Message
	HasMore, Truncated bool
	Oldest, Newest     int
}

// NewMessages reads one page of what GetPageAfter finds after a message. A non-zero
// topicID reads one forum topic or reply thread instead of the whole chat.
func NewMessages(
	ctx context.Context, client telegram.Client, peer telegram.InputPeer, topicID, after int, filter *NewMessageFilter,
) (NewMessagePage, error) {
	read, err := client.GetPageAfter(ctx, peer, topicID, after)
	if err != nil {
		return NewMessagePage{}, errors.Wrap(err, "reading new messages")
	}

	page := NewMessagePage{
		Fresh:     make([]telegram.Message, 0, len(read.Messages)),
		HasMore:   read.HasMore,
		Truncated: read.Truncated,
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
