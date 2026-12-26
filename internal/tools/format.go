package tools

import (
	"fmt"
	"strings"
	"time"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

// unknownValue is the catch-all label used when a renderer is handed a
// nil pointer or otherwise cannot produce a meaningful display string.
// Three distinct semantics share the same literal — keep them as
// separate constants so a future grep against either matches the right
// call sites without collateral hits.
const (
	unknownValue     = "unknown" // generic fallback for nil receivers
	unknownTimestamp = "unknown" // formatTimestamp(0) — absent or unset Date
	unknownPeerType  = "unknown" // PeerType outside the three known kinds
	peerUser         = "user"
	peerChannel      = "channel"
	peerGroup        = "group"
	actionPinned     = "Pinned"
	actionUnpinned   = "Unpinned"
)

// formatTimestamp converts a Unix timestamp to a human-readable string.
func formatTimestamp(unix int) string {
	if unix == 0 {
		return unknownTimestamp
	}

	return time.Unix(int64(unix), 0).UTC().Format(time.RFC3339)
}

// formatMessage renders a single message as a multi-line block. Layout:
//
//	[<id>] <ISO-timestamp>
//	from: <Name [@username]>
//	forwarded from: <Name [hidden]> at <ts>           (when Forward.From is a user OR privacy-hidden)
//	forwarded from channel: <Title [@username]> #<post> by "<author>" at <ts>
//	reply to: <parentId>                              (parent in the message's own chat)
//	reply to: <parentId> task <id>                    (one task of a checklist)
//	reply to: <parentId> in <Name [@username]>        (parent in another chat)
//	quote: «<QuoteText>»
//	type: <message type>
//	service: <what happened>                          (service messages)
//	checklist: <title>                                (checklists, with a line per task)
//	others can: add tasks, mark tasks
//	task <id> [x] by <Name [@username]> at <ts>: <text>
//	task <id> [ ]: <text>
//	text:
//	<msg.Text>
//
// Lines are emitted only when their underlying field is populated. The
// caller (formatMessages, formatContextMessages, etc.) is responsible
// for placing the literal '---' block separator between adjacent
// blocks; formatMessage returns the block without trailing whitespace.
func formatMessage(msg *telegram.Message) string {
	if msg == nil {
		return unknownValue
	}

	var buf strings.Builder

	fmt.Fprintf(&buf, "[%d] %s\n", msg.ID, formatTimestamp(msg.Date))
	writeSenderLine(&buf, msg)
	writeForwardLine(&buf, msg.Forward)
	writeReplyLines(&buf, msg)

	fmt.Fprintf(&buf, "type: %s\n", messageTypeOrText(msg.Type))

	if msg.Service != nil {
		fmt.Fprintf(&buf, "service: %s\n", serviceText(msg.Service))
	}

	writeChecklistLines(&buf, msg.Checklist)

	if msg.Text != "" {
		buf.WriteString("text:\n")
		buf.WriteString(msg.Text)
	}

	return strings.TrimRight(buf.String(), "\n")
}

func messageTypeOrText(messageType string) string {
	if messageType == "" {
		return telegram.MessageTypeText
	}

	return messageType
}

func writeSenderLine(buf *strings.Builder, msg *telegram.Message) {
	ref := formatPeerRef(msg.FromName, msg.FromUsername, telegram.InputPeer{
		Type: msg.FromType,
		ID:   msg.FromID,
	})

	if ref == peerRefHidden {
		return
	}

	fmt.Fprintf(buf, "from: %s\n", ref)
}

func writeForwardLine(buf *strings.Builder, fwd *telegram.ForwardInfo) {
	if fwd == nil {
		return
	}

	ref := forwardSourceRef(fwd)

	// Channel-shaped if we know the source is a channel OR if we have
	// a ChannelPost number (anonymous channel posts can arrive with
	// From == nil but ChannelPost != 0; dropping that to the generic
	// user-forward branch would lose the post number entirely).
	if isChannelForward(fwd) {
		writeChannelForwardLine(buf, fwd, ref)

		return
	}

	if fwd.Date != 0 {
		fmt.Fprintf(buf, "forwarded from: %s at %s\n", ref, formatTimestamp(fwd.Date))

		return
	}

	fmt.Fprintf(buf, "forwarded from: %s\n", ref)
}

// isChannelForward picks the channel-shaped output line for any forward
// that carries a non-zero ChannelPost — even when From is nil (the
// anonymous channel-post case where the source identity is stripped
// but the post number survives) or, in well-formed MTProto, never set
// to a user with a ChannelPost. The ChannelPost number is the
// actionable bit for reconstructing a deep-link back to the original;
// preserving it is worth more than re-deriving the peer kind from
// From when the two could in theory disagree.
func isChannelForward(fwd *telegram.ForwardInfo) bool {
	if fwd.From != nil && fwd.From.Peer.Type == telegram.PeerChannel {
		return true
	}

	return fwd.ChannelPost != 0
}

func writeChannelForwardLine(buf *strings.Builder, fwd *telegram.ForwardInfo, ref string) {
	buf.WriteString("forwarded from channel: ")
	buf.WriteString(ref)

	if fwd.ChannelPost != 0 {
		fmt.Fprintf(buf, " #%d", fwd.ChannelPost)
	}

	if fwd.PostAuthor != "" {
		fmt.Fprintf(buf, " by %q", fwd.PostAuthor)
	}

	if fwd.Date != 0 {
		fmt.Fprintf(buf, " at %s", formatTimestamp(fwd.Date))
	}

	buf.WriteString("\n")
}

func forwardSourceRef(fwd *telegram.ForwardInfo) string {
	if fwd.From != nil {
		return formatPeerRef(fwd.From.Name, fwd.From.Username, fwd.From.Peer)
	}

	return formatPeerRef(fwd.FromName, "", telegram.InputPeer{})
}

func writeReplyLines(buf *strings.Builder, msg *telegram.Message) {
	reply := msg.ReplyTo
	if reply == nil || reply.MessageID == 0 {
		return
	}

	fmt.Fprintf(buf, "reply to: %d", reply.MessageID)

	if reply.TaskID != 0 {
		fmt.Fprintf(buf, " task %d", reply.TaskID)
	}

	if isCrossChatReply(reply, msg.PeerID) {
		fmt.Fprintf(buf, " in %s", formatPeerRef(reply.FromName, reply.FromUsername, *reply.FromPeerID))
	}

	buf.WriteString("\n")

	if reply.QuoteText != "" {
		fmt.Fprintf(buf, "quote: «%s»\n", collapseLineBreaks(reply.QuoteText))
	}
}

// collapseLineBreaks replaces embedded LF, CR, and CRLF in a single
// string with a space, so multi-line content can be rendered on one
// key:value line of the multi-line output format without masquerading
// as a top-level metadata key or text body. CRLF is replaced first so
// no stray '\r' remains after a Windows-origin paste. The original
// string is unaffected — full multi-line content stays available in
// the JSON field that backs the rendered line.
func collapseLineBreaks(s string) string {
	return strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
}

// blockSeparator delimits message blocks in the multi-line output. The
// '---' line is unambiguous: empty lines INSIDE a body (Telegram chats
// routinely contain paragraph breaks) can no longer be mistaken for the
// boundary between two messages. A reader (human or LLM) parses on the
// literal separator instead of guessing.
const blockSeparator = "\n---\n"

// FormatMessageList renders a slice of domain messages in the same
// multi-line block format the tool surface uses. Exported so other
// packages (resources) can produce identical output without
// duplicating the layout rules.
func FormatMessageList(msgs []telegram.Message) string {
	return formatMessages(msgs)
}

// formatMessages joins message blocks separated by a '---' line so a
// message body containing its own blank lines stays unambiguous.
func formatMessages(msgs []telegram.Message) string {
	if len(msgs) == 0 {
		return ""
	}

	blocks := make([]string, 0, len(msgs))
	for idx := range msgs {
		blocks = append(blocks, formatMessage(&msgs[idx]))
	}

	return strings.Join(blocks, blockSeparator) + "\n"
}

// formatDialog returns a single-line summary of a dialog. The peer
// identifier follows the same shape as formatPeerRef ("Title [@user]"
// / "Title [user:N]" / "Title [channel:-100N]" / "Title [group:-N]" /
// "Title [hidden]") so a consumer can pattern-match dialogs and
// messages uniformly. Unread count is appended as a trailing suffix.
func formatDialog(dlg *telegram.Dialog) string {
	if dlg == nil {
		return unknownValue
	}

	ref := formatPeerRef(dlg.Title, dlg.Username, dlg.Peer)

	unread := ""
	if dlg.UnreadCount > 0 {
		unread = fmt.Sprintf(" (%d unread)", dlg.UnreadCount)
	}

	return ref + unread
}

// formatInviteLinks renders an invite-link listing. Total is the server's count
// across all pages, so it can exceed the number of rows shown.
func formatInviteLinks(links []telegram.InviteLink, total int) string {
	// A page can come back empty while the server still counts links: every row
	// was the linkless constructor. Saying "none" there would claim more than
	// the reply supports, and a heading colon would introduce a list that never
	// arrives.
	if len(links) == 0 {
		if total == 0 {
			return "No invite links found"
		}

		return fmt.Sprintf("0 of %d invite link(s), none of which carries a link", total)
	}

	var out strings.Builder

	fmt.Fprintf(&out, "%d of %d invite link(s):\n", len(links), total)

	for idx := range links {
		out.WriteString(inviteLinkLine(&links[idx]))
		out.WriteString("\n")
	}

	return strings.TrimRight(out.String(), "\n")
}

func inviteLinkLine(link *telegram.InviteLink) string {
	var facts []string

	if link.Title != "" {
		facts = append(facts, fmt.Sprintf("%q", link.Title))
	}

	if link.Permanent {
		facts = append(facts, "permanent")
	}

	if link.Revoked {
		facts = append(facts, "revoked")
	}

	if link.UsageLimit > 0 {
		facts = append(facts, fmt.Sprintf("%d/%d used", link.Usage, link.UsageLimit))
	} else {
		facts = append(facts, fmt.Sprintf("%d used", link.Usage))
	}

	if link.ExpireDate > 0 {
		facts = append(facts, "expires "+formatTimestamp(link.ExpireDate))
	}

	if link.RequestNeeded {
		facts = append(facts, fmt.Sprintf("approval required, %d pending", link.Requested))
	}

	return link.Link + " — " + strings.Join(facts, ", ")
}
