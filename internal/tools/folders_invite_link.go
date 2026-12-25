package tools

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// FolderLinkItem is an invite link of a chat folder.
type FolderLinkItem struct {
	Link  string   `json:"link"`
	Title string   `json:"title,omitempty"`
	Peers []string `json:"peers,omitempty" jsonschema:"Bot-API IDs of the chats the link shares"`
}

func folderLinkToItem(link *telegram.FolderLink) FolderLinkItem {
	return FolderLinkItem{Link: link.Link, Title: link.Title, Peers: formatPeers(link.Peers)}
}

func formatFolderLink(link *telegram.FolderLink) string {
	name := ""
	if link.Title != "" {
		name = fmt.Sprintf(" %q", link.Title)
	}

	return fmt.Sprintf("%s%s, %d chat(s)", link.Link, name, len(link.Peers))
}

// FoldersInviteLinkCreateParams defines the parameters for the tg_folders_invite_link_create tool.
type FoldersInviteLinkCreateParams struct {
	FolderID int      `json:"folderId"        jsonschema:"ID of the folder to share"`
	Peers    []string `json:"peers"           jsonschema:"Channels and supergroups to share: @usernames or numeric IDs"`
	Title    string   `json:"title,omitempty" jsonschema:"Name of the link"`
}

// FoldersInviteLinkResult is the output of the tools that return one folder link.
type FoldersInviteLinkResult struct {
	FolderLinkItem

	FolderID int    `json:"folderId"`
	Output   string `json:"output"`
}

// resolveChats resolves refs, keeping one of each chat named twice.
func resolveChats(ctx context.Context, client telegram.Client, refs []string) ([]telegram.InputPeer, error) {
	peers, err := resolveUserPeers(ctx, client, refs)

	return distinctPeers(peers), err
}

func distinctPeers(peers []telegram.InputPeer) []telegram.InputPeer {
	var distinct []telegram.InputPeer

	for _, peer := range peers {
		if !slices.ContainsFunc(distinct, func(kept telegram.InputPeer) bool {
			return kept.Type == peer.Type && kept.ID == peer.ID
		}) {
			distinct = append(distinct, peer)
		}
	}

	return distinct
}

// NewFoldersInviteLinkCreateHandler creates a handler for the tg_folders_invite_link_create tool.
func NewFoldersInviteLinkCreateHandler(
	client telegram.Client,
) mcp.ToolHandlerFor[FoldersInviteLinkCreateParams, FoldersInviteLinkResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params FoldersInviteLinkCreateParams,
	) (*mcp.CallToolResult, FoldersInviteLinkResult, error) {
		failed := &mcp.CallToolResult{IsError: true}

		if params.FolderID == 0 {
			return failed, FoldersInviteLinkResult{}, validationErr(ErrFolderIDRequired)
		}

		if len(params.Peers) == 0 {
			return failed, FoldersInviteLinkResult{}, validationErr(ErrPeersRequired)
		}

		peers, err := resolveChats(ctx, client, params.Peers)
		if err != nil {
			return failed, FoldersInviteLinkResult{}, telegramErr("failed to resolve peers", err)
		}

		link, err := client.CreateFolderLink(ctx, params.FolderID, params.Title, peers)
		if err != nil {
			return failed, FoldersInviteLinkResult{}, telegramErr("failed to create the folder link", err)
		}

		return nil, FoldersInviteLinkResult{
			FolderLinkItem: folderLinkToItem(link),
			FolderID:       params.FolderID,
			Output:         fmt.Sprintf("Created a link to folder %d: %s", params.FolderID, formatFolderLink(link)),
		}, nil
	}
}

// FoldersInviteLinkCreateTool returns the MCP tool definition for tg_folders_invite_link_create.
func FoldersInviteLinkCreateTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_folders_invite_link_create",
		Description: "Create an invite link that shares chats of a Telegram folder. Whoever holds the link can see " +
			"and join those chats, private ones included. The folder becomes a shared one. " +
			"Basic groups and private chats cannot be shared",
		Annotations: writeAnnotations(),
	}
}

// FoldersInviteLinkListParams defines the parameters for the tg_folders_invite_link_list tool.
type FoldersInviteLinkListParams struct {
	FolderID int `json:"folderId" jsonschema:"ID of the folder"`
}

// FoldersInviteLinkListResult is the output of the tg_folders_invite_link_list tool.
type FoldersInviteLinkListResult struct {
	Count  int              `json:"count"`
	Links  []FolderLinkItem `json:"links"`
	Output string           `json:"output"`
}

// NewFoldersInviteLinkListHandler creates a handler for the tg_folders_invite_link_list tool.
func NewFoldersInviteLinkListHandler(
	client telegram.Client,
) mcp.ToolHandlerFor[FoldersInviteLinkListParams, FoldersInviteLinkListResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params FoldersInviteLinkListParams,
	) (*mcp.CallToolResult, FoldersInviteLinkListResult, error) {
		if params.FolderID == 0 {
			return &mcp.CallToolResult{IsError: true}, FoldersInviteLinkListResult{}, validationErr(ErrFolderIDRequired)
		}

		links, err := client.ListFolderLinks(ctx, params.FolderID)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, FoldersInviteLinkListResult{},
				telegramErr("failed to list the folder links", err)
		}

		var buf strings.Builder

		fmt.Fprintf(&buf, "Folder %d has %d link(s)", params.FolderID, len(links))

		items := make([]FolderLinkItem, len(links))
		for idx := range links {
			items[idx] = folderLinkToItem(&links[idx])

			buf.WriteString("\n" + formatFolderLink(&links[idx]))
		}

		return nil, FoldersInviteLinkListResult{Count: len(links), Links: items, Output: buf.String()}, nil
	}
}

// FoldersInviteLinkListTool returns the MCP tool definition for tg_folders_invite_link_list.
func FoldersInviteLinkListTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "tg_folders_invite_link_list",
		Description: "List the invite links this account created for a Telegram folder",
		Annotations: readOnlyAnnotations(),
	}
}

// FoldersInviteLinkEditParams defines the parameters for the tg_folders_invite_link_edit tool.
type FoldersInviteLinkEditParams struct {
	FolderID int      `json:"folderId"        jsonschema:"ID of the folder the link belongs to"`
	Link     string   `json:"link"            jsonschema:"Folder link: t.me/addlist/<slug>, or the slug"`
	Title    *string  `json:"title,omitempty" jsonschema:"New name of the link. Omit to keep the current one"`
	Peers    []string `json:"peers,omitempty" jsonschema:"Full list of chats to share, replacing the current one. Omit to keep it"`
}

func (params *FoldersInviteLinkEditParams) validate() error {
	switch {
	case params.FolderID == 0:
		return ErrFolderIDRequired
	case params.Link == "":
		return ErrLinkRequired
	case params.Title == nil && params.Peers == nil:
		return ErrFolderLinkNothingToEdit
	case params.Peers != nil && len(params.Peers) == 0:
		return ErrPeersRequired
	default:
		return nil
	}
}

// NewFoldersInviteLinkEditHandler creates a handler for the tg_folders_invite_link_edit tool.
func NewFoldersInviteLinkEditHandler(
	client telegram.Client,
) mcp.ToolHandlerFor[FoldersInviteLinkEditParams, FoldersInviteLinkResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params FoldersInviteLinkEditParams,
	) (*mcp.CallToolResult, FoldersInviteLinkResult, error) {
		failed := &mcp.CallToolResult{IsError: true}

		err := params.validate()
		if err != nil {
			return failed, FoldersInviteLinkResult{}, validationErr(err)
		}

		// nil peers keeps the link's chats.
		var peers []telegram.InputPeer

		if params.Peers != nil {
			peers, err = resolveChats(ctx, client, params.Peers)
			if err != nil {
				return failed, FoldersInviteLinkResult{}, telegramErr("failed to resolve peers", err)
			}
		}

		link, err := client.EditFolderLink(ctx, params.FolderID, params.Link, params.Title, peers)
		if err != nil {
			return failed, FoldersInviteLinkResult{}, telegramErr("failed to edit the folder link", err)
		}

		return nil, FoldersInviteLinkResult{
			FolderLinkItem: folderLinkToItem(link),
			FolderID:       params.FolderID,
			Output:         fmt.Sprintf("Link to folder %d is now: %s", params.FolderID, formatFolderLink(link)),
		}, nil
	}
}

// FoldersInviteLinkEditTool returns the MCP tool definition for tg_folders_invite_link_edit.
func FoldersInviteLinkEditTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_folders_invite_link_edit",
		Description: "Change the name of a Telegram folder's invite link, the chats it shares, or both. " +
			"The link itself stays the same, and whoever holds it can see and join the new chats",
		Annotations: idempotentAnnotations(),
	}
}

// FoldersInviteLinkRevokeParams defines the parameters for the tg_folders_invite_link_revoke tool.
type FoldersInviteLinkRevokeParams struct {
	FolderID int    `json:"folderId" jsonschema:"ID of the folder the link belongs to"`
	Link     string `json:"link"     jsonschema:"Folder link: t.me/addlist/<slug>, or the slug"`
}

// FoldersInviteLinkRevokeResult is the output of the tg_folders_invite_link_revoke tool.
type FoldersInviteLinkRevokeResult struct {
	FolderID int    `json:"folderId"`
	Link     string `json:"link"`
	Output   string `json:"output"`
}

// NewFoldersInviteLinkRevokeHandler creates a handler for the tg_folders_invite_link_revoke tool.
func NewFoldersInviteLinkRevokeHandler(
	client telegram.Client,
) mcp.ToolHandlerFor[FoldersInviteLinkRevokeParams, FoldersInviteLinkRevokeResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params FoldersInviteLinkRevokeParams,
	) (*mcp.CallToolResult, FoldersInviteLinkRevokeResult, error) {
		failed := &mcp.CallToolResult{IsError: true}

		if params.FolderID == 0 {
			return failed, FoldersInviteLinkRevokeResult{}, validationErr(ErrFolderIDRequired)
		}

		if params.Link == "" {
			return failed, FoldersInviteLinkRevokeResult{}, validationErr(ErrLinkRequired)
		}

		// The client saw the link in the folder's list before revoking it, so
		// this code means it has gone since, not that it never existed.
		err := client.RevokeFolderLink(ctx, params.FolderID, params.Link)
		if err != nil && !alreadyDone(err, "INVITE_SLUG_EXPIRED") {
			return failed, FoldersInviteLinkRevokeResult{}, telegramErr("failed to revoke the folder link", err)
		}

		return nil, FoldersInviteLinkRevokeResult{
			FolderID: params.FolderID,
			Link:     params.Link,
			Output:   fmt.Sprintf("Link %s to folder %d is revoked", params.Link, params.FolderID),
		}, nil
	}
}

// FoldersInviteLinkRevokeTool returns the MCP tool definition for tg_folders_invite_link_revoke.
func FoldersInviteLinkRevokeTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_folders_invite_link_revoke",
		Description: "Revoke an invite link of a Telegram folder, so nobody new can join through it. " +
			"A link the folder does not list, an already revoked one included, is an error",
		Annotations: idempotentAnnotations(),
	}
}
