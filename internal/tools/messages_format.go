package tools

import "github.com/lexfrei/mcp-tg/v2/internal/telegram"

// Output shapes for the message-reading tools. "full" (the default when
// the caller omits format) returns both the structured messages and the
// human-readable output; "json" drops the output; "text" drops the
// structured messages.
const (
	formatFull = "full"
	formatJSON = "json"
	formatText = "text"
)

// formatEnum locks a read tool's format schema property to the three
// output shapes, so the protocol rejects anything else before a handler
// runs. Mirrors parseModeEnum.
func formatEnum() []any {
	return []any{formatFull, formatJSON, formatText}
}

// messagesForFormat returns the structured messages unless the caller
// asked for the text-only shape. The result structs tag Messages
// omitempty, so a nil return disappears from the JSON entirely.
func messagesForFormat(format string, msgs []MessageItem) []MessageItem {
	if format == formatText {
		return nil
	}

	return msgs
}

// outputForFormat returns the human-readable output unless the caller
// asked for the json-only shape. The result structs tag Output
// omitempty, so an empty return disappears from the JSON entirely.
func outputForFormat(format, output string) string {
	if format == formatJSON {
		return ""
	}

	return output
}

// addTextMarkdown fills in TextMarkdown when the caller asked for it and the
// messages will be returned. items are msgs in the same order.
func addTextMarkdown(include *bool, format string, items []MessageItem, msgs []telegram.Message) {
	if !deref(include) || format == formatText {
		return
	}

	for idx := range msgs {
		if !msgs[idx].HasOtherFormatting {
			items[idx].TextMarkdown, _ = telegram.RenderMarkdown(msgs[idx].Text, msgs[idx].Entities)
		}
	}
}

// shouldResolveReplies reports whether reply-parent enrichment is worth
// its extra GetMessages round-trip: the caller asked for it AND the
// structured messages it enriches will actually be returned. In text
// format the messages are dropped, so the enrichment would be wasted.
func shouldResolveReplies(resolve *bool, format string) bool {
	return deref(resolve) && format != formatText
}
