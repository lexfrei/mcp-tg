package tools

import (
	"context"
	"slices"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tgerr"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

var (
	testPostChannel     = telegram.InputPeer{Type: telegram.PeerChannel, ID: 100, AccessHash: 1}
	testDiscussionGroup = telegram.InputPeer{Type: telegram.PeerChannel, ID: 200, AccessHash: 2}
)

// chatMessagesClient answers GetMessages from the messages of the chat asked,
// and only with the chat's own access hash, as the server does.
type chatMessagesClient struct {
	mockClient

	chats map[telegram.InputPeer][]telegram.Message
}

func (c *chatMessagesClient) GetMessages(
	_ context.Context, peer telegram.InputPeer, ids []int,
) ([]telegram.Message, error) {
	c.getMessagesCalls++

	msgs, ok := c.chats[peer]
	if !ok {
		return nil, tgerr.New(400, "CHANNEL_INVALID")
	}

	return slices.DeleteFunc(slices.Clone(msgs), func(msg telegram.Message) bool {
		return !slices.Contains(ids, msg.ID)
	}), nil
}

func withoutHash(peer telegram.InputPeer) telegram.InputPeer {
	return telegram.InputPeer{Type: peer.Type, ID: peer.ID}
}

func messageIn(chat telegram.InputPeer, id int, text string, replyTo int) telegram.Message {
	msg := telegram.Message{ID: id, PeerID: withoutHash(chat), Text: text}
	if replyTo != 0 {
		msg.ReplyTo = replyToInfo(replyTo)
	}

	return msg
}

func commentThreadClient(comments ...telegram.Message) *chatMessagesClient {
	return &chatMessagesClient{
		mockClient: mockClient{
			messages: comments,
			resolvePeerFn: func(identifier string) (telegram.InputPeer, error) {
				if identifier == FormatPeer(testDiscussionGroup) {
					return testDiscussionGroup, nil
				}

				return testPostChannel, nil
			},
		},
		chats: map[telegram.InputPeer][]telegram.Message{
			testPostChannel:     {messageIn(testPostChannel, 183, "an unrelated post", 0)},
			testDiscussionGroup: {messageIn(testDiscussionGroup, 183, "the parent comment", 0)},
		},
	}
}

func listCommentsWithParents(t *testing.T, client telegram.Client) []MessageItem {
	t.Helper()

	topic, resolve := 54, true

	_, res, err := NewMessagesListHandler(client)(t.Context(), nil, MessagesListParams{
		Peer: "@channel", TopicID: &topic, ResolveReplies: &resolve,
	})
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	return res.Messages
}

// Comments read through a channel post live in the discussion group, where
// the parent's ID names another message than it does in the channel.
func TestResolveReplyParents_CommentParentComesFromTheDiscussionGroup(t *testing.T) {
	client := commentThreadClient(messageIn(testDiscussionGroup, 190, "a comment", 183))

	parent := listCommentsWithParents(t, client)[0].ReplyToMessage
	if parent == nil || parent.Text != "the parent comment" {
		t.Errorf("replyToMessage = %+v, want the discussion group's message", parent)
	}
}

// For a thread the account has not joined the reply names the discussion
// group itself, which is the comment's own chat and not another one.
func TestResolveReplyParents_CommentNamingItsOwnChatIsNotCrossChat(t *testing.T) {
	comment := messageIn(testDiscussionGroup, 190, "a comment", 183)
	chat := withoutHash(testDiscussionGroup)
	comment.ReplyTo.FromPeerID = &chat

	parent := listCommentsWithParents(t, commentThreadClient(comment))[0].ReplyToMessage
	if parent == nil || parent.Text != "the parent comment" {
		t.Errorf("replyToMessage = %+v, want the discussion group's message", parent)
	}
}

func TestResolveReplyParents_BatchMessageOfAnotherChatIsNotTheParent(t *testing.T) {
	client := commentThreadClient(
		messageIn(testPostChannel, 183, "an unrelated post", 0),
		messageIn(testDiscussionGroup, 190, "a comment", 183),
	)

	parent := listCommentsWithParents(t, client)[1].ReplyToMessage
	if parent == nil || parent.Text != "the parent comment" {
		t.Errorf("replyToMessage = %+v, want the discussion group's message", parent)
	}
}

// A discussion group that cannot be addressed leaves the parent out; asking
// the channel instead would answer with an unrelated post.
func TestResolveReplyParents_UnaddressableChatLeavesTheParentOut(t *testing.T) {
	for name, resolved := range map[string]struct {
		peer telegram.InputPeer
		err  error
	}{
		"refused":           {err: errors.New("not on the list")},
		"no access hash":    {peer: withoutHash(testDiscussionGroup)},
		"told to slow down": {err: tgerr.New(420, "FLOOD_WAIT_30")},
	} {
		client := commentThreadClient(messageIn(testDiscussionGroup, 190, "a comment", 183))
		client.resolvePeerFn = func(identifier string) (telegram.InputPeer, error) {
			if identifier == FormatPeer(testDiscussionGroup) {
				return resolved.peer, resolved.err
			}

			return testPostChannel, nil
		}

		if parent := listCommentsWithParents(t, client)[0].ReplyToMessage; parent != nil {
			t.Errorf("%s: replyToMessage = %+v, want none", name, parent)
		}
	}
}
