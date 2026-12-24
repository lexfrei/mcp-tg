package tools

import (
	"context"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

// Each level of a reply chain costs one request, since a parent is known only
// once its reply has been read. Hence a default and a cap of its own, well
// below those of a history page.
const (
	defaultReplyChainDepth = 20
	maxReplyChainDepth     = 50
)

// validateReplyChain rejects parameters that select messages from the history:
// a chain is not a history page, and ignoring them would answer a question the
// caller did not ask.
func validateReplyChain(params *MessagesListParams) error {
	if deref(params.ReplyChain) == 0 {
		return nil
	}

	if params.filtersHistory() {
		return ErrReplyChainCombined
	}

	for _, value := range []*int{params.TopicID, params.OffsetID, params.FromDate, params.ToDate} {
		if deref(value) != 0 {
			return ErrReplyChainCombined
		}
	}

	return nil
}

func replyChainDepth(limit int) int {
	if limit == 0 {
		return defaultReplyChainDepth
	}

	return min(limit, maxReplyChainDepth)
}

// fetchReplyChain reads the message named by replyChain, then the one it
// answers, and so on up. The chain ends at a message that answers nothing, at a
// parent that is gone, and at a reply into another chat. An error fails the
// call: a chain cut short by one would look like a chain that ended.
func fetchReplyChain(
	ctx context.Context, client telegram.Client,
	peer telegram.InputPeer, params *MessagesListParams,
) (MessagesListResult, []telegram.Message, error) {
	var chain []telegram.Message

	depth := replyChainDepth(deref(params.Limit))
	nextID := deref(params.ReplyChain)

	for nextID != 0 && len(chain) < depth {
		msgs, err := client.GetMessages(ctx, peer, []int{nextID})
		if err != nil {
			return MessagesListResult{}, nil, telegramErr("failed to get the reply chain", err)
		}

		if len(msgs) == 0 {
			nextID = 0

			break
		}

		chain = append(chain, msgs[0])
		nextID = parentInChat(&msgs[0], peer)
	}

	if len(chain) == 0 {
		return MessagesListResult{}, nil, validationErr(ErrMessageNotFound)
	}

	return MessagesListResult{
		Count:        len(chain),
		Total:        len(chain),
		HasMore:      nextID != 0,
		Participants: participantsFromMessages(chain),
		Messages:     messagesToItems(chain),
		Output:       formatMessages(chain),
	}, chain, nil
}

// parentInChat returns the ID of the message msg answers, or 0 when it answers
// nothing or the parent is in another chat.
func parentInChat(msg *telegram.Message, peer telegram.InputPeer) int {
	if msg.ReplyTo == nil || isCrossChatReply(msg.ReplyTo, peer) {
		return 0
	}

	return msg.ReplyTo.MessageID
}
