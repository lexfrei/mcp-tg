package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// GroupsListParams defines the parameters for the tg_groups_list tool.
type GroupsListParams struct {
	Limit      *int   `json:"limit,omitempty"      jsonschema:"Maximum number of dialogs to look for groups in (default 100, at most 1000)"`
	OffsetDate *int   `json:"offsetDate,omitempty" jsonschema:"Pagination cursor: nextOffsetDate from the previous page (Unix timestamp)"`
	OffsetID   *int   `json:"offsetId,omitempty"   jsonschema:"Pagination cursor: nextOffsetId from the previous page"`
	OffsetPeer string `json:"offsetPeer,omitempty" jsonschema:"Pagination cursor: nextOffsetPeer from the previous page"`
	Archived   *bool  `json:"archived,omitempty"   jsonschema:"List the archived groups instead of the main list; repeat it on every page"`
}

// GroupsListResult is the output of the tg_groups_list tool. The nextOffset
// fields are the cursor of the dialog list the groups are picked from.
type GroupsListResult struct {
	Count          int          `json:"count"`
	HasMore        bool         `json:"hasMore"`
	NextOffsetDate int          `json:"nextOffsetDate,omitempty"`
	NextOffsetID   int          `json:"nextOffsetId,omitempty"`
	NextOffsetPeer string       `json:"nextOffsetPeer,omitempty"`
	Groups         []DialogItem `json:"groups"`
	Output         string       `json:"output"`
}

// NewGroupsListHandler creates a handler for the tg_groups_list tool.
func NewGroupsListHandler(client telegram.Client) mcp.ToolHandlerFor[GroupsListParams, GroupsListResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params GroupsListParams,
	) (*mcp.CallToolResult, GroupsListResult, error) {
		listing := DialogsListParams(params)

		page, err := listDialogs(ctx, client, &listing)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, GroupsListResult{}, err
		}

		dialogs := page.Dialogs

		var (
			buf    strings.Builder
			groups []DialogItem
		)

		for idx := range dialogs {
			if !dialogs[idx].IsGroup {
				continue
			}

			fmt.Fprintf(&buf, "%s\n", formatDialog(&dialogs[idx]))

			groups = append(groups, dialogToItem(&dialogs[idx]))
		}

		result := GroupsListResult{
			Count: len(groups),
			// hasMore comes from the dialog listing, not the filtered groups
			// count: a full dialog page may have more groups beyond it, and
			// under TELEGRAM_ALLOWED_PEERS a short page can also mean the
			// source continues or the scan cap was reached.
			HasMore: page.HasMore,
			Groups:  groups,
			Output:  buf.String(),
		}
		result.NextOffsetDate, result.NextOffsetID, result.NextOffsetPeer = nextDialogCursor(page.Next)

		return nil, result, nil
	}
}

// GroupsListTool returns the MCP tool definition for tg_groups_list.
func GroupsListTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_groups_list",
		Description: "List Telegram groups from the main dialog list; archived ones are listed only with archived: true. " +
			"limit counts the dialogs read, not the groups found, " +
			"so a page can hold few groups or none while hasMore is true. " +
			"To get the next page, copy every nextOffsetDate/nextOffsetId/nextOffsetPeer field the result carries " +
			"into offsetDate/offsetId/offsetPeer verbatim and leave out the ones it lacks. " +
			"hasMore without any cursor field means no dialog on the page can mark the place; a larger limit may reach one that can.",
		Annotations: readOnlyAnnotations(),
	}
}
