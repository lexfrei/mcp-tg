package tools

import (
	"context"
	"fmt"

	"github.com/cockroachdb/errors"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TELEGRAM_TOOLS, TELEGRAM_DISABLED_TOOLS and read-only mode can remove one
// tool and keep another that points at it. So no text names a tool itself:
// the mentions below are added for the companions the policy admits.

// Mention returns format filled with the companion's name, or "" when the
// policy leaves that tool out.
func (registry *Registry) Mention(companion func() *mcp.Tool, format string) string {
	tool := companion()
	if !registry.policy.Admits(tool) {
		return ""
	}

	return fmt.Sprintf(format, tool.Name)
}

// Formats that more than one mention uses.
const (
	inParentheses = " (%s)"
	seeAlso       = ", see %s"
	rulesOfModes  = "%s has the rules of each mode"
	doesThat      = "%s does that"
	listsDialogs  = "%s lists the dialogs"
	listsThem     = "%s lists them"
	readsTasks    = ". %s returns the tasks with their IDs"
)

// definitionHint extends a tool's description, or the description of one
// input property when property is set.
type definitionHint struct {
	tool      func() *mcp.Tool
	property  string
	companion func() *mcp.Tool
	format    string
}

func definitionHints() []definitionHint {
	return []definitionHint{
		{ChatsGetSendAsTool, "", ChatsSetSendAsTool, " %s sets that default."},
		{ChatsSearchPublicTool, "", DialogsSearchTool, ". %s wraps the same search but returns the raw dialogs"},
		{ChatsSearchPublicTool, "", ContactsSearchTool, ". %s wraps the same search but returns only contacts"},
		{ChecklistsEditTool, "", MessagesGetTool, readsTasks},
		{ChecklistsMarkTool, "", MessagesGetTool, readsTasks},
		{ContactsSearchTool, "", ChatsSearchPublicTool, ". %s covers other users, public chats and channels"},
		{DialogsSearchTool, "", ChatsSearchPublicTool, inParentheses},
		{FoldersDeleteTool, "", FoldersLeaveTool, "; %s is for a shared one"},
		{FoldersEditTool, "", FoldersListTool, ". %s returns that list"},
		{FoldersJoinInviteTool, "", FoldersInviteCheckTool, ". %s lists what the link shares"},
		{FoldersReorderTool, "folderIds", FoldersListTool, inParentheses},
		{GroupsInviteLinkCreateTool, "", GroupsInviteLinkGetTool, ", which %s reads"},
		{InlineQueryTool, "", InlineSendTool, ", using %s"},
		{InlineSendTool, "", InlineQueryTool, ". %s produces the results"},
		{InlineSendTool, "queryId", InlineQueryTool, " (from %s)"},
		{MessagesGetButtonsTool, "", MessagesPressButtonTool, ". %s presses one"},
		{MessagesPressButtonTool, "row", MessagesGetButtonsTool, seeAlso},
		{MessagesPressButtonTool, "column", MessagesGetButtonsTool, seeAlso},
		{MessagesWaitTool, "", MessagesListTool, ". %s reads the history"},
		{PollsVoteTool, "options", PollsGetTool, ". %s lists the options"},
		{PrivacySetTool, "key", PrivacyGetTool, ", as in %s"},
		{StickersSendTool, "", StickersGetSetTool, " %s reads it."},
		{StickersSendTool, "stickerFileId", StickersGetSetTool, inParentheses},
	}
}

// addDefinitionHints writes the mentions into tool before it is registered.
// Every sendAs property gets the identity listing and every parseMode one the
// formatting rules. A hint from the table panics on a property the tool lacks,
// like inputSchemaWithEnum.
func addDefinitionHints[In any](registry *Registry, tool *mcp.Tool) {
	schema, ok := tool.InputSchema.(*jsonschema.Schema)
	if !ok {
		var err error

		schema, err = jsonschema.For[In](nil)
		if err != nil {
			panic(err)
		}
	}

	hints := []definitionHint{
		{nil, "sendAs", ChatsGetSendAsTool, ". %s lists the identities"},
		{nil, "parseMode", FormattingHelpTool, ". %s has the rules of each mode"},
	}

	for _, hint := range definitionHints() {
		if hint.tool().Name == tool.Name {
			hints = append(hints, hint)
		}
	}

	for _, hint := range hints {
		if hint.property == "" {
			tool.Description += registry.Mention(hint.companion, hint.format)

			continue
		}

		property := schema.Properties[hint.property]

		switch {
		case property != nil:
			property.Description += registry.Mention(hint.companion, hint.format)
			tool.InputSchema = schema
		case hint.tool != nil: // hints without a tool are offered to every tool
			panic("addDefinitionHints: " + tool.Name + " has no property " + hint.property)
		}
	}
}

// errorHint names the tool that helps with one failure.
type errorHint struct {
	failure   error
	companion func() *mcp.Tool
	format    string
}

func errorHints() []errorHint {
	return []errorHint{
		{telegram.ErrStickerNotCached, StickersGetSetTool, doesThat},
		{ErrInvalidStickerFileID, StickersGetSetTool, "%s prints it"},
		{ErrQueryIDRequired, InlineQueryTool, "%s returns it"},
		{telegram.ErrChecklistTaskUnknown, MessagesGetTool, "%s returns the tasks with their IDs"},
		{telegram.ErrNoPrimaryInviteLink, GroupsInviteLinkCreateTool, doesThat},
		{telegram.ErrInviteLinkIsJoinRequestOnly, GroupsInviteLinkCreateTool, doesThat},
		{telegram.ErrViewTooLarge, MediaDownloadTool, doesThat},
		{telegram.ErrNoChatInReply, DialogsListTool, listsDialogs},
		{telegram.ErrFolderLinkBasicGroup, GroupsUpgradeTool, doesThat},
		{telegram.ErrFolderLinkNotFound, FoldersInviteLinkListTool, listsThem},
		{telegram.ErrFolderLinkNotRevoked, FoldersInviteLinkListTool, listsThem},
		{telegram.ErrFolderNotShared, FoldersDeleteTool, doesThat},
		{ErrChatNotInFolderLink, FoldersInviteCheckTool, "%s lists the chats it does"},
		{ErrFromUnresolved, DialogsListTool, listsDialogs},
		{ErrPrivacyExceptionUnresolved, PrivacyGetTool, "%s reads the setting"},
		{ErrChannelWithUsers, GroupsMembersAddTool, "%s adds them"},
		{ErrSendAsUnresolved, ChatsGetSendAsTool, listsThem},
		{errSendAsRejected, ChatsGetSendAsTool, listsThem},
		{errMarkupRefused, FormattingHelpTool, rulesOfModes},
		{ErrPlainLooksLikeMarkdown, FormattingHelpTool, rulesOfModes},
	}
}

func (registry *Registry) hintError(err error) error {
	for _, hint := range errorHints() {
		if !errors.Is(err, hint.failure) {
			continue
		}

		if text := registry.Mention(hint.companion, hint.format); text != "" {
			return errors.Errorf("%w; %s", err, text)
		}
	}

	return err
}

// hintedResult is a result whose output can point at another tool.
type hintedResult interface {
	addCompanionHint(registry *Registry)
}

func hinted[In, Out any](registry *Registry, next mcp.ToolHandlerFor[In, Out]) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, req *mcp.CallToolRequest, input In) (*mcp.CallToolResult, Out, error) {
		result, out, err := next(ctx, req, input)
		if err != nil {
			return result, out, registry.hintError(err)
		}

		if hintable, ok := any(&out).(hintedResult); ok {
			hintable.addCompanionHint(registry)
		}

		return result, out, nil
	}
}
