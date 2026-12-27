package main

import (
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lexfrei/mcp-tg/v2/internal/tools"
)

// serverInstructions describes the server as policy leaves it. It is built
// from the policy rather than from the registered tools because mcp.NewServer
// copies the instructions before any tool is registered.
func serverInstructions(policy *tools.ToolPolicy) string {
	var text strings.Builder

	text.WriteString("MCP server for Telegram Client API (MTProto, user account, not bot). " +
		"All tools accepting 'peer' support: @username, bare username, https://t.me/username, ")

	// The allowlist refuses every invite link whose hash it does not list.
	if !policy.PeerScoped() {
		text.WriteString("t.me/+invite_hash, ")
	}

	text.WriteString("or numeric bot-API style ID (positive=user, negative=chat, -100xxx=channel). " +
		"Prefer @username over numeric IDs. " +
		"Tools with 'limit' accept pagination: use offsetId from previous results, and when a result carries " +
		"nextOffset* fields, copy each one into the offset* parameter of the same name verbatim")

	if policy.Admits(tools.MessagesSearchGlobalTool()) {
		text.WriteString("; tg_messages_search_global pages through a compound cursor — copy the result's " +
			"nextRate/nextOffsetId/nextOffsetPeer back as offsetRate/offsetId/offsetPeer verbatim")
	}

	text.WriteString(". ")

	if slices.ContainsFunc(textTools(), policy.Admits) {
		text.WriteString("Text tools require parseMode ('plain', 'commonmark', 'markdownv2' or 'html'). " +
			"The last two are the Bot API's own and refuse malformed text, naming the place. In commonmark a custom emoji is " +
			"![\U0001F916](tg://emoji?id=<document id>), with exactly one emoji between the brackets and never inside a link text. ")

		if policy.Admits(tools.FormattingHelpTool()) {
			text.WriteString("tg_formatting_help has the marks, the escaping and the refusals of each mode. ")
		}
	}

	if slices.ContainsFunc(sentTextTools(), policy.Admits) {
		text.WriteString("Text tools that send or edit a message report entitiesParsed, " +
			"the formatting-entity count of the text sent (auto-detected links and hashtags excluded) — " +
			"0 after a commonmark send whose text CONTAINED formatting means the markdown did not parse, " +
			"unless that formatting was custom emoji, a <mailto:...> autolink or a link to an address Telegram does not take: " +
			"Telegram can drop these without an error. ")
	}

	text.WriteString("Read-only tools leave the account unchanged")

	if policy.Admits(tools.InlineQueryTool()) {
		text.WriteString(", but tg_inline_query sends its query text to the bot it names")
	}

	text.WriteString(". Write/destructive tools modify Telegram state.")

	return text.String()
}

// textTools are the tools that take parseMode.
func textTools() []*mcp.Tool {
	return append(sentTextTools(), tools.DraftsSetTool())
}

// sentTextTools are the text tools whose result carries entitiesParsed.
// Telegram answers a saved draft with a bool, so there is nothing to count.
func sentTextTools() []*mcp.Tool {
	return []*mcp.Tool{
		tools.MessagesSendTool(), tools.MessagesEditTool(), tools.MessagesSendFileTool(), tools.MediaSendAlbumTool(),
		tools.ChecklistsCreateTool(), tools.ChecklistsAddTasksTool(), tools.ChecklistsEditTool(),
	}
}
