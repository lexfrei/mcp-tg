package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ContactsListBlockedParams defines parameters for tg_contacts_list_blocked.
type ContactsListBlockedParams struct {
	Limit  *int `json:"limit,omitempty"  jsonschema:"Maximum results (default 100)"`
	Offset *int `json:"offset,omitempty" jsonschema:"nextOffset from the previous page"`
}

// ContactsListBlockedResult is the output of tg_contacts_list_blocked.
type ContactsListBlockedResult struct {
	Count      int        `json:"count"`
	HasMore    bool       `json:"hasMore"`
	NextOffset int        `json:"nextOffset,omitempty"`
	Users      []UserItem `json:"users"`
	Output     string     `json:"output"`
}

// NewContactsListBlockedHandler creates a handler for tg_contacts_list_blocked.
func NewContactsListBlockedHandler(
	client telegram.Client,
) mcp.ToolHandlerFor[ContactsListBlockedParams, ContactsListBlockedResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params ContactsListBlockedParams,
	) (*mcp.CallToolResult, ContactsListBlockedResult, error) {
		limit := deref(params.Limit)

		limitErr := validateLimit(limit)
		if limitErr != nil {
			return &mcp.CallToolResult{IsError: true},
				ContactsListBlockedResult{},
				validationErr(limitErr)
		}

		offset := deref(params.Offset)
		if offset < 0 {
			return &mcp.CallToolResult{IsError: true},
				ContactsListBlockedResult{},
				validationErr(ErrNegativeOffset)
		}

		page, err := client.GetBlockedContacts(ctx, offset, limit)
		if err != nil {
			return &mcp.CallToolResult{IsError: true},
				ContactsListBlockedResult{},
				telegramErr("failed to get blocked contacts", err)
		}

		users := page.Users

		var buf strings.Builder

		for idx := range users {
			fmt.Fprintf(&buf, "%s\n", formatUserName(&users[idx]))
		}

		result := ContactsListBlockedResult{
			Count:   len(users),
			HasMore: page.HasMore,
			Users:   usersToItems(users),
			Output:  buf.String(),
		}
		if page.HasMore {
			result.NextOffset = page.NextOffset
		}

		return nil, result, nil
	}
}

// ContactsListBlockedTool returns the tool definition.
func ContactsListBlockedTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_contacts_list_blocked",
		Description: "List blocked Telegram users. While hasMore is true, pass nextOffset back as offset " +
			"to get the next page",
		Annotations: readOnlyAnnotations(),
	}
}
