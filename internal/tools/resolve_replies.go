package tools

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/gotd/td/tgerr"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

// getMessagesMaxIDs is the per-call id ceiling Telegram DOCUMENTS for
// messages.getMessages and channels.getMessages: "passing up to 200 IDs
// from the range that needs filling, re-invoking the method until the
// desired range is fetched" (core.telegram.org/api/updates). The method
// pages themselves state no limit, so that guidance is the only place
// Telegram names a number for these two methods.
//
// TDLib corroborates it independently and more strongly: it splits both
// methods' id lists at `MAX_SLICE_SIZE = 200`, annotated `// server-side
// limit`, on its general read path rather than only when recovering gaps
// — which is what rules out reading the quote above as advice narrow to
// gap-filling. Nothing found argues for a lower ceiling: Telethon chunks
// at 100, but that is its history-pagination constant reused, where 100
// is genuinely getHistory's page size, and it claims nothing about
// getMessages.
//
// Not observed here, though — confirming it firsthand would need a chat
// yielding more than 200 distinct out-of-batch parents in one call,
// reachable in principle (see below) but not producible on demand. Treat
// it as an upper bound to respect rather than a measured one: chunking
// smaller is always safe, larger is not.
//
// The unchunked send it replaces was reachable: tg_messages_list takes a
// limit of up to 1000, so one call can collect more than 200 distinct
// out-of-batch parents. Past that, an over-long request is rejected whole,
// fetchMissingParents swallows the error, and EVERY out-of-batch parent
// loses its replyToMessage while in-batch ones keep theirs — a partial,
// plausible-looking result rather than an error. That failure follows from
// the documented cap; it was never witnessed, for the same reason the cap
// itself was not. Chunking is what makes "every reply whose parent is
// reachable" true in the docs.
//
// The tests express the mock's cap in terms of this constant, so they pin
// the chunking, not the number: were the real ceiling lower, they would
// stay green while the silent failure returned. That is why the sourcing
// above is spelled out rather than left as a bare 200.
//
// A second ceiling governs the same wrapper method and disagrees:
// maxIDsPerRequest (helpers.go) rejects a user-supplied `ids` list above
// 100 in tg_messages_get. The two are not in conflict — that one is a
// blanket input guard applied to delete/forward/get in one sweep, one
// round number for three unrelated RPCs and no citation, so it is not
// evidence that this method's limit is 100. It is also why tg_messages_get
// can never reach the cap here, which the docs' round-trip argument rests
// on. Change one and check the other; a reader who finds only one of them
// will not know the other exists.
const getMessagesMaxIDs = 200

// replyParentTextLimit caps parent-message text copied into
// ReplyToMessage. Kept short to avoid bloating output when callers
// only need reply context.
const replyParentTextLimit = 200

// messageKey names a message. Message IDs are numbered per chat, so one alone
// can name a different message in every chat.
type messageKey struct {
	chatType telegram.PeerType
	chatID   int64
	id       int
}

func newMessageKey(chat telegram.InputPeer, id int) messageKey {
	return messageKey{chatType: chat.Type, chatID: chat.ID, id: id}
}

// resolveReplyParents fills MessageItem.ReplyToMessage for every item
// whose parent is reachable. A parent is looked up in the chat its reply
// lives in, which is not always peer: the comments under a channel post are
// read through the channel and live in its discussion group.
//
// Parents already present in msgs cost no request; the ones missing from it
// are fetched in batched GetMessages calls of at most getMessagesMaxIDs ids
// each. Parents from another peer (cross-chat reply) are skipped. Errors are
// swallowed — the resolver is best-effort, and a failed chunk costs only its
// own parents.
func resolveReplyParents(
	ctx context.Context,
	client telegram.Client,
	peer telegram.InputPeer,
	items []MessageItem,
	msgs []telegram.Message,
) {
	if len(items) == 0 {
		return
	}

	inBatch := indexMessages(msgs)
	missing := collectMissingParents(items, inBatch)
	fetched := fetchMissingParents(ctx, client, peer, missing)

	attachReplyParents(items, msgs, inBatch, fetched)
}

func indexMessages(msgs []telegram.Message) map[messageKey]*telegram.Message {
	index := make(map[messageKey]*telegram.Message, len(msgs))
	for idx := range msgs {
		index[newMessageKey(msgs[idx].PeerID, msgs[idx].ID)] = &msgs[idx]
	}

	return index
}

// parentKeyOf names the message item answers. It reports false when item
// answers nothing or its parent is in another chat.
func parentKeyOf(item *MessageItem) (messageKey, bool) {
	reply := item.ReplyTo
	if reply == nil || reply.MessageID == 0 || isCrossChatReply(reply, item.PeerID) {
		return messageKey{}, false
	}

	return newMessageKey(item.PeerID, reply.MessageID), true
}

// collectMissingParents returns the IDs of the parents not in the batch, by
// the chat they are in.
func collectMissingParents(
	items []MessageItem, inBatch map[messageKey]*telegram.Message,
) map[telegram.InputPeer][]int {
	seen := make(map[messageKey]bool)
	missing := make(map[telegram.InputPeer][]int)

	for idx := range items {
		key, ok := parentKeyOf(&items[idx])
		if !ok || seen[key] || inBatch[key] != nil {
			continue
		}

		seen[key] = true
		chat := telegram.InputPeer{Type: key.chatType, ID: key.chatID}
		missing[chat] = append(missing[chat], key.id)
	}

	return missing
}

// isCrossChatReply reports whether reply points to another peer than
// the chat the reply itself is in. AccessHash is ignored because it is not
// carried on the MTProto PeerClass inside MessageReplyHeader — identity is
// Type+ID only.
func isCrossChatReply(reply *telegram.ReplyToInfo, peer telegram.InputPeer) bool {
	if reply.FromPeerID == nil {
		return false
	}

	other := *reply.FromPeerID

	return other.Type != peer.Type || other.ID != peer.ID
}

// fetchMissingParents fetches the missing parents of every chat. A chat that
// cannot be addressed costs only its own parents.
func fetchMissingParents(
	ctx context.Context,
	client telegram.Client,
	peer telegram.InputPeer,
	missing map[telegram.InputPeer][]int,
) map[messageKey]*telegram.Message {
	fetched := make(map[messageKey]*telegram.Message)

	chats := slices.SortedFunc(maps.Keys(missing), func(left, right telegram.InputPeer) int {
		return cmp.Or(cmp.Compare(left.Type, right.Type), cmp.Compare(left.ID, right.ID))
	})

	for _, chat := range chats {
		address, err := addressChat(ctx, client, peer, chat)
		if err == nil {
			err = fetchParents(ctx, client, address, missing[chat], fetched)
		}

		if _, isFlood := tgerr.AsFloodWait(err); isFlood {
			break
		}
	}

	return fetched
}

// addressChat returns chat with the access hash a request needs: a message
// names its chat without one.
func addressChat(
	ctx context.Context, client telegram.Client, peer, chat telegram.InputPeer,
) (telegram.InputPeer, error) {
	if chat.Type == peer.Type && chat.ID == peer.ID {
		return peer, nil
	}

	return client.ResolvePeer(ctx, FormatPeer(chat)) //nolint:wrapcheck // classified by the caller, never surfaced.
}

// fetchParents adds the messages ids name in chat to fetched, in chunks of at
// most getMessagesMaxIDs, since Telegram rejects a longer id list outright.
// A failed chunk costs only its own parents rather than the whole batch:
// the resolver is best-effort either way, and a partial enrichment beats
// discarding parents that were fetched successfully. The error is non-nil
// only when it stopped the remaining chunks.
func fetchParents(
	ctx context.Context,
	client telegram.MessageClient,
	chat telegram.InputPeer,
	ids []int,
	fetched map[messageKey]*telegram.Message,
) error {
	for chunk := range slices.Chunk(ids, getMessagesMaxIDs) {
		// Chunking multiplies the cost of a dead context: without this
		// check a cancelled call would pay for every remaining chunk
		// before returning what it already has.
		if ctx.Err() != nil {
			return ctx.Err() //nolint:wrapcheck // never surfaced.
		}

		parents, err := client.GetMessages(ctx, chat, chunk)
		if err != nil {
			// FLOOD_WAIT is singled out on COST, not category. Plenty of
			// errors here are equally certain to repeat on every later
			// chunk (CHANNEL_INVALID, AUTH_KEY_UNREGISTERED) and still
			// continue — they fail fast, so at most five wasted chunks at
			// tg_messages_list's top limit. A throttle is the one that
			// gets expensive: newFloodWaitMiddleware sleeps a
			// server-chosen delay through each of its retries before
			// passing the raw error up, so continuing pays that per chunk
			// to collect nothing. ctx.Err() above cannot catch it —
			// FLOOD_WAIT never cancels the context, and no caller here
			// sets a deadline. Chunking is what made the multiplication
			// possible, so it carries the bound.
			if _, isFlood := tgerr.AsFloodWait(err); isFlood {
				return err //nolint:wrapcheck // classified by the caller, never surfaced.
			}

			// Anything else costs only its own parents.
			continue
		}

		for idx := range parents {
			fetched[newMessageKey(chat, parents[idx].ID)] = &parents[idx]
		}
	}

	return nil
}

func attachReplyParents(
	items []MessageItem,
	msgs []telegram.Message,
	inBatch map[messageKey]*telegram.Message,
	fetched map[messageKey]*telegram.Message,
) {
	refByID := buildSenderLookup(msgs, fetched)

	for idx := range items {
		key, ok := parentKeyOf(&items[idx])
		if !ok {
			continue
		}

		parent := inBatch[key]
		if parent == nil {
			parent = fetched[key]
		}

		if parent == nil {
			continue
		}

		items[idx].ReplyToMessage = buildReplyToMessage(parent, items[idx].ReplyTo.TaskID, refByID)
	}
}

func buildReplyToMessage(parent *telegram.Message, taskID int, refByID map[senderKey]senderRef) *ReplyToMessage {
	name, username := parent.FromName, parent.FromUsername

	if parent.FromID != 0 {
		ref := refByID[senderKey{Type: parent.FromType, ID: parent.FromID}]
		if name == "" {
			name = ref.name
		}

		if username == "" {
			username = ref.username
		}
	}

	resolved := &ReplyToMessage{
		FromName:     name,
		FromUsername: username,
		Text:         TruncateText(parent.Text, replyParentTextLimit),
	}

	if parent.Checklist != nil {
		resolved.Checklist = parent.Checklist.Title

		for _, task := range parent.Checklist.Tasks {
			if task.ID == taskID {
				resolved.Task = TruncateText(task.Text, replyParentTextLimit)
			}
		}
	}

	if parent.Service != nil {
		resolved.Service = serviceText(parent.Service)
	}

	return resolved
}

type senderKey struct {
	Type telegram.PeerType
	ID   int64
}

type senderRef struct {
	name     string
	username string
}

// buildSenderLookup combines FromID→{name, username} from the primary
// batch and from any parents fetched by the resolver. Without fetched
// entries, a parent whose own fields are empty but whose FromID appears
// in the fetched payload would miss its display name.
//
// FromID==0 entries are excluded: zero means "no identifiable sender"
// (channel posts without signature, anonymous admins), and bucketing
// them together would cross-attribute names between unrelated senders.
//
// The key is keyed on {FromType, FromID} rather than bare FromID — same
// reason participantsFromMessages does: a user with ID 500 and a channel
// posting under its own identity with ID 500 must not stomp each other.
func buildSenderLookup(msgs []telegram.Message, fetched map[messageKey]*telegram.Message) map[senderKey]senderRef {
	lookup := make(map[senderKey]senderRef, len(msgs)+len(fetched))

	// last-wins-among-non-empty: a later non-empty value overrides an
	// earlier one (mirrors how the previous buildNameLookup gated on
	// `FromName != ""` and then assigned). This way a renamed user
	// reflects the most recent display name seen in the batch instead
	// of being frozen to whichever message landed first in iteration
	// order.
	mergeRef := func(peerType telegram.PeerType, peerID int64, name, username string) {
		if peerID == 0 {
			return
		}

		key := senderKey{Type: peerType, ID: peerID}
		ref := lookup[key]

		if name != "" {
			ref.name = name
		}

		if username != "" {
			ref.username = username
		}

		lookup[key] = ref
	}

	for idx := range msgs {
		mergeRef(msgs[idx].FromType, msgs[idx].FromID, msgs[idx].FromName, msgs[idx].FromUsername)
	}

	// Iterate fetched in deterministic key order so two parents
	// sharing the same {FromType, FromID} but disagreeing on
	// FromName/FromUsername always tie-break the same way across runs
	// (Go map iteration order is randomized).
	keys := slices.SortedFunc(maps.Keys(fetched), func(left, right messageKey) int {
		return cmp.Or(
			cmp.Compare(left.chatType, right.chatType),
			cmp.Compare(left.chatID, right.chatID),
			cmp.Compare(left.id, right.id),
		)
	})

	for _, key := range keys {
		parent := fetched[key]
		mergeRef(parent.FromType, parent.FromID, parent.FromName, parent.FromUsername)
	}

	return lookup
}
