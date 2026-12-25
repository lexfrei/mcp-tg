package tools

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// FolderLinkChatItem is a chat a folder link shares.
type FolderLinkChatItem struct {
	Peer       string `json:"peer"`
	Name       string `json:"name,omitempty"`
	Username   string `json:"username,omitempty"`
	Accessible bool   `json:"accessible"         jsonschema:"False when Telegram reports the chat closed to you or does not describe it"`
}

func folderLinkChatsToItems(chats []telegram.FolderLinkChat) []FolderLinkChatItem {
	items := make([]FolderLinkChatItem, len(chats))
	for idx, chat := range chats {
		items[idx] = FolderLinkChatItem{
			Peer: FormatPeer(chat.Peer), Name: chat.Title, Username: chat.Username, Accessible: chat.Accessible,
		}
	}

	return items
}

// FoldersInviteCheckParams defines the parameters for the tg_folders_invite_check tool.
type FoldersInviteCheckParams struct {
	Link string `json:"link" jsonschema:"Folder link: t.me/addlist/<slug>, or the slug"`
}

// FoldersInviteCheckResult is the output of the tg_folders_invite_check tool.
type FoldersInviteCheckResult struct {
	Title    string               `json:"title,omitempty"`
	FolderID int                  `json:"folderId,omitempty" jsonschema:"ID of the folder when the account already has it"`
	Missing  []FolderLinkChatItem `json:"missing"            jsonschema:"Chats not taken from the link yet; for a new folder, all of them"`
	Already  []FolderLinkChatItem `json:"already"            jsonschema:"Chats already taken from the link"`
	Output   string               `json:"output"`
}

// NewFoldersInviteCheckHandler creates a handler for the tg_folders_invite_check tool.
func NewFoldersInviteCheckHandler(
	client telegram.Client,
) mcp.ToolHandlerFor[FoldersInviteCheckParams, FoldersInviteCheckResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params FoldersInviteCheckParams,
	) (*mcp.CallToolResult, FoldersInviteCheckResult, error) {
		if params.Link == "" {
			return &mcp.CallToolResult{IsError: true}, FoldersInviteCheckResult{}, validationErr(ErrLinkRequired)
		}

		invite, err := client.CheckFolderLink(ctx, params.Link)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, FoldersInviteCheckResult{},
				telegramErr("failed to check the folder link", err)
		}

		return nil, FoldersInviteCheckResult{
			Title:    invite.Title,
			FolderID: invite.FolderID,
			Missing:  folderLinkChatsToItems(invite.Missing),
			Already:  folderLinkChatsToItems(invite.Already),
			Output:   formatFolderInvite(invite),
		}, nil
	}
}

func formatFolderInvite(invite *telegram.FolderInvite) string {
	var buf strings.Builder

	if invite.FolderID == 0 {
		fmt.Fprintf(&buf, "Folder %q, not joined", invite.Title)
	} else {
		fmt.Fprintf(&buf, "Already joined as folder %d", invite.FolderID)
	}

	writeFolderLinkChats(&buf, "not taken from the link yet", invite.Missing)
	writeFolderLinkChats(&buf, "already taken from the link", invite.Already)

	return buf.String()
}

func writeFolderLinkChats(buf *strings.Builder, heading string, chats []telegram.FolderLinkChat) {
	if len(chats) == 0 {
		return
	}

	fmt.Fprintf(buf, "\n%s:", heading)

	for _, chat := range chats {
		buf.WriteString("\n- " + formatPeerRef(chat.Title, chat.Username, chat.Peer))

		if !chat.Accessible {
			buf.WriteString(", closed to this account or not described by Telegram")
		}
	}
}

// FoldersInviteCheckTool returns the MCP tool definition for tg_folders_invite_check.
func FoldersInviteCheckTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "tg_folders_invite_check",
		Description: "Preview the chats behind a Telegram folder link without joining anything",
		Annotations: readOnlyAnnotations(),
	}
}

// FoldersJoinInviteParams defines the parameters for the tg_folders_join_invite tool.
type FoldersJoinInviteParams struct {
	Link  string   `json:"link"  jsonschema:"Folder link: t.me/addlist/<slug>, or the slug"`
	Peers []string `json:"peers" jsonschema:"Chats to join, each one the link shares: @usernames or numeric IDs"`
}

// FoldersJoinInviteResult is the output of the tg_folders_join_invite tool.
type FoldersJoinInviteResult struct {
	FolderID int      `json:"folderId,omitempty" jsonschema:"Omitted when Telegram did not name the folder"`
	Joined   []string `json:"joined"             jsonschema:"Chats this call asked Telegram to join"`
	Output   string   `json:"output"`
}

// NewFoldersJoinInviteHandler creates a handler for the tg_folders_join_invite tool.
func NewFoldersJoinInviteHandler(
	client telegram.Client,
) mcp.ToolHandlerFor[FoldersJoinInviteParams, FoldersJoinInviteResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params FoldersJoinInviteParams,
	) (*mcp.CallToolResult, FoldersJoinInviteResult, error) {
		failed := &mcp.CallToolResult{IsError: true}

		if params.Link == "" {
			return failed, FoldersJoinInviteResult{}, validationErr(ErrLinkRequired)
		}

		if len(params.Peers) == 0 {
			return failed, FoldersJoinInviteResult{}, validationErr(ErrPeersRequired)
		}

		invite, err := client.CheckFolderLink(ctx, params.Link)
		if err != nil {
			return failed, FoldersJoinInviteResult{}, telegramErr("failed to check the folder link", err)
		}

		peers, err := chatsToJoin(ctx, client, invite, params.Peers)
		if err != nil {
			return failed, FoldersJoinInviteResult{}, err
		}

		if len(peers) == 0 {
			return nil, FoldersJoinInviteResult{
				FolderID: invite.FolderID,
				Joined:   []string{},
				Output:   fmt.Sprintf("Every chat named was already taken from this link, as folder %d", invite.FolderID),
			}, nil
		}

		folderID, err := client.JoinFolderLink(ctx, params.Link, peers)
		if err != nil {
			return failed, FoldersJoinInviteResult{}, telegramErr("failed to join the folder link", err)
		}

		return nil, joinedFolder(ctx, client, params.Link, cmp.Or(invite.FolderID, folderID), peers), nil
	}
}

// chatsToJoin resolves refs and keeps those not taken from the link yet. A
// chat the link does not share, or one closed to this account, fails the call
// before anything is joined.
func chatsToJoin(
	ctx context.Context, client telegram.Client, invite *telegram.FolderInvite, refs []string,
) ([]telegram.InputPeer, error) {
	var peers []telegram.InputPeer

	for _, ref := range refs {
		peer, err := client.ResolvePeer(ctx, ref)
		if err != nil {
			return nil, telegramErr("failed to resolve "+ref, err)
		}

		same := func(chat telegram.FolderLinkChat) bool {
			return chat.Peer.Type == peer.Type && chat.Peer.ID == peer.ID
		}

		if slices.ContainsFunc(invite.Already, same) {
			continue
		}

		idx := slices.IndexFunc(invite.Missing, same)
		if idx < 0 {
			return nil, validationErr(errors.Wrapf(ErrChatNotInFolderLink, "%q", ref))
		}

		if !invite.Missing[idx].Accessible {
			return nil, validationErr(errors.Wrapf(ErrFolderLinkChatClosed, "%q", ref))
		}

		peers = append(peers, peer)
	}

	return distinctPeers(peers), nil
}

// joinedFolder reports a join. When the reply did not name the folder, the
// link is read again for it; the join stands whether or not that works.
func joinedFolder(
	ctx context.Context, client telegram.Client, link string, folderID int, peers []telegram.InputPeer,
) FoldersJoinInviteResult {
	if folderID == 0 {
		invite, err := client.CheckFolderLink(ctx, link)
		if err == nil {
			folderID = invite.FolderID
		}
	}

	result := FoldersJoinInviteResult{FolderID: folderID, Joined: formatPeers(peers)}

	// A chat whose admins approve members may still be waiting for them.
	result.Output = fmt.Sprintf("Telegram accepted the request to join %d chat(s) of the folder link", len(peers))

	if folderID == 0 {
		result.Output += "; it did not name the folder"
	} else {
		result.Output += fmt.Sprintf(", as folder %d", folderID)
	}

	return result
}

// FoldersJoinInviteTool returns the MCP tool definition for tg_folders_join_invite.
func FoldersJoinInviteTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_folders_join_invite",
		Description: "Join chosen chats behind a Telegram folder link and add the folder to the account, or add " +
			"chats to it when the account already has it. Nothing is joined if any of the chats is not in the link",
		Annotations: idempotentAnnotations(),
	}
}

// FoldersLeaveParams defines the parameters for the tg_folders_leave tool.
type FoldersLeaveParams struct {
	FolderID   int      `json:"folderId"             jsonschema:"ID of the shared folder"`
	LeavePeers []string `json:"leavePeers,omitempty" jsonschema:"Chats of the folder to leave as well. Omit to stay in all of them"`
}

// FoldersLeaveResult is the output of the tg_folders_leave tool.
type FoldersLeaveResult struct {
	FolderID int    `json:"folderId"`
	Output   string `json:"output"`
}

// NewFoldersLeaveHandler creates a handler for the tg_folders_leave tool.
func NewFoldersLeaveHandler(client telegram.Client) mcp.ToolHandlerFor[FoldersLeaveParams, FoldersLeaveResult] {
	return func(
		ctx context.Context,
		_ *mcp.CallToolRequest,
		params FoldersLeaveParams,
	) (*mcp.CallToolResult, FoldersLeaveResult, error) {
		if params.FolderID == 0 {
			return &mcp.CallToolResult{IsError: true}, FoldersLeaveResult{}, validationErr(ErrFolderIDRequired)
		}

		peers, err := resolveChats(ctx, client, params.LeavePeers)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, FoldersLeaveResult{},
				telegramErr("failed to resolve peers", err)
		}

		output := fmt.Sprintf("Shared folder %d is deleted", params.FolderID)

		err = client.LeaveFolder(ctx, params.FolderID, peers)

		// The client saw the folder before leaving it, so this code means the
		// folder has gone since.
		switch {
		case alreadyDone(err, "FILTER_ID_INVALID"):
			if len(peers) > 0 {
				output += "; Telegram did not say whether the chats in leavePeers were left, so check them"
			}
		case err != nil:
			return &mcp.CallToolResult{IsError: true}, FoldersLeaveResult{},
				telegramErr("failed to leave the folder", err)
		case len(peers) > 0:
			output += fmt.Sprintf(", and %d of its chats left", len(peers))
		}

		return nil, FoldersLeaveResult{FolderID: params.FolderID, Output: output}, nil
	}
}

// FoldersLeaveTool returns the MCP tool definition for tg_folders_leave.
func FoldersLeaveTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_folders_leave",
		Description: "Delete a shared Telegram folder from the account. Its chats stay unless leavePeers names " +
			"them; those are left too",
		Annotations: destructiveAnnotations(),
	}
}
