package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// DialogsListParams defines the parameters for the tg_dialogs_list tool.
type DialogsListParams struct {
	Limit      *int   `json:"limit,omitempty"      jsonschema:"Maximum number of dialogs to return (default 100, at most 1000)"`
	OffsetDate *int   `json:"offsetDate,omitempty" jsonschema:"Pagination cursor: nextOffsetDate from the previous page (Unix timestamp)"`
	OffsetID   *int   `json:"offsetId,omitempty"   jsonschema:"Pagination cursor: nextOffsetId from the previous page"`
	OffsetPeer string `json:"offsetPeer,omitempty" jsonschema:"Pagination cursor: nextOffsetPeer from the previous page"`
	Archived   *bool  `json:"archived,omitempty"   jsonschema:"List the archived chats instead of the main list; repeat it on every page"`
}

// DialogsListResult is the output of the tg_dialogs_list tool. The nextOffset
// fields are the cursor of the next page; the ones it does not need are left
// out.
type DialogsListResult struct {
	Count          int          `json:"count"`
	HasMore        bool         `json:"hasMore"`
	NextOffsetDate int          `json:"nextOffsetDate,omitempty"`
	NextOffsetID   int          `json:"nextOffsetId,omitempty"`
	NextOffsetPeer string       `json:"nextOffsetPeer,omitempty"`
	Dialogs        []DialogItem `json:"dialogs"`
	Output         string       `json:"output"`
}

// NewDialogsListHandler creates a handler for the tg_dialogs_list tool.
func NewDialogsListHandler(client telegram.Client) mcp.ToolHandlerFor[DialogsListParams, DialogsListResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params DialogsListParams,
	) (*mcp.CallToolResult, DialogsListResult, error) {
		page, err := listDialogs(ctx, client, &params)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, DialogsListResult{}, err
		}

		items := make([]DialogItem, len(page.Dialogs))

		var buf strings.Builder

		for idx, dlg := range page.Dialogs {
			items[idx] = dialogToItem(&dlg)
			fmt.Fprintf(&buf, "%s\n", formatDialog(&dlg))
		}

		result := DialogsListResult{
			Count:   len(items),
			HasMore: page.HasMore,
			Dialogs: items,
			Output:  buf.String(),
		}
		result.NextOffsetDate, result.NextOffsetID, result.NextOffsetPeer = nextDialogCursor(page.Next)

		return nil, result, nil
	}
}

// listDialogs validates params and reads the page of dialogs they ask for.
func listDialogs(
	ctx context.Context, client telegram.Client, params *DialogsListParams,
) (telegram.DialogResult, error) {
	err := validateDialogsParams(params)
	if err != nil {
		return telegram.DialogResult{}, validationErr(err)
	}

	offsetPeer, err := resolveOffsetPeer(ctx, client, params.OffsetPeer)
	if err != nil {
		return telegram.DialogResult{}, err
	}

	page, err := GetDialogs(ctx, client, telegram.DialogOpts{
		Limit:      deref(params.Limit),
		OffsetDate: deref(params.OffsetDate),
		OffsetID:   deref(params.OffsetID),
		OffsetPeer: offsetPeer,
		Archived:   deref(params.Archived),
	})
	if err != nil {
		return telegram.DialogResult{}, telegramErr("failed to list dialogs", err)
	}

	return page, nil
}

// nextDialogCursor spells next the way the offset parameters take it back.
//
//nolint:gocritic // unnamedResult: nonamedreturns forbids naming them.
func nextDialogCursor(next *telegram.DialogOpts) (int, int, string) {
	if next == nil {
		return 0, 0, ""
	}

	if next.OffsetPeer == nil {
		return next.OffsetDate, 0, ""
	}

	return next.OffsetDate, next.OffsetID, FormatPeer(*next.OffsetPeer)
}

// validateDialogsParams runs the checks that need no request. A cursor is all
// three fields, offsetPeer alone (a place among the pinned chats) or
// offsetDate alone.
func validateDialogsParams(params *DialogsListParams) error {
	err := validateDialogsLimit(deref(params.Limit))
	if err != nil {
		return err
	}

	if deref(params.OffsetDate) < 0 {
		return ErrNegativeDate
	}

	if deref(params.OffsetID) < 0 {
		return ErrNegativeOffset
	}

	if (deref(params.OffsetID) != 0) != (deref(params.OffsetDate) != 0 && params.OffsetPeer != "") {
		return ErrPartialDialogCursor
	}

	return nil
}

// maxDialogsLimit caps the limit of the tools that page the dialog list. The
// wrapper pages past the server's 100, so the cap bounds the round-trips one
// call makes, the same way maxMessagesListLimit does.
const maxDialogsLimit = 1000

// validateDialogsLimit rejects a negative limit and one above the cap.
func validateDialogsLimit(limit int) error {
	err := validateLimit(limit)
	if err != nil {
		return err
	}

	if limit > maxDialogsLimit {
		return ErrLimitTooLarge
	}

	return nil
}

// DialogsListTool returns the MCP tool definition for tg_dialogs_list.
func DialogsListTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_dialogs_list",
		Description: "List the dialogs (chats, groups, channels) of the main Telegram chat list; " +
			"archived ones are listed only with archived: true. " +
			"To get the next page, copy every nextOffsetDate/nextOffsetId/nextOffsetPeer field the result carries " +
			"into offsetDate/offsetId/offsetPeer verbatim and leave out the ones it lacks. " +
			"offsetDate alone also works, but can skip or repeat dialogs whose last message falls in that same second. " +
			"Pinned dialogs come first whatever their date, and a page with an offsetDate leaves them out. " +
			"hasMore without any cursor field means no dialog on the page can mark the place; a larger limit may reach one that can.",
		Annotations: readOnlyAnnotations(),
	}
}
