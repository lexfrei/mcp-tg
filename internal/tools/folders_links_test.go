package tools

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tgerr"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

var folderLinkPeers = map[string]telegram.InputPeer{
	"@news":          {Type: telegram.PeerChannel, ID: 10, AccessHash: 100},
	"-1000000000010": {Type: telegram.PeerChannel, ID: 10, AccessHash: 100},
	"@work":          {Type: telegram.PeerChannel, ID: 11, AccessHash: 110},
	"@closed":        {Type: telegram.PeerChannel, ID: 12},
	"@stranger":      {Type: telegram.PeerChannel, ID: 13, AccessHash: 130},
	"-10":            {Type: telegram.PeerChat, ID: 10},
}

func folderLinkClient() *mockClient {
	return &mockClient{resolvePeerFn: func(ref string) (telegram.InputPeer, error) {
		peer, ok := folderLinkPeers[ref]
		if !ok {
			return telegram.InputPeer{}, errors.Newf("no peer %s", ref)
		}

		return peer, nil
	}}
}

// The link's chats: @news and @work open, @closed not.
func folderLinkOffer() *telegram.FolderInvite {
	return &telegram.FolderInvite{Title: "Team", Missing: []telegram.FolderLinkChat{
		{Peer: folderLinkPeers["@news"], Title: "News", Username: "news", Accessible: true},
		{Peer: folderLinkPeers["@work"], Title: "Work", Accessible: true},
		{Peer: folderLinkPeers["@closed"], Title: "Closed"},
	}}
}

func TestFoldersInviteLinkCreate_SharesTheNamedChats(t *testing.T) {
	mock := folderLinkClient()

	_, out, err := NewFoldersInviteLinkCreateHandler(mock)(context.Background(), nil,
		FoldersInviteLinkCreateParams{FolderID: 5, Title: "Team", Peers: []string{"@news"}})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if !slices.Equal(mock.folderLinkWrites, []string{`create 5 "Team"`}) || len(mock.folderLinkPeers) != 1 {
		t.Errorf("writes = %q with %d chat(s), want one create with one", mock.folderLinkWrites, len(mock.folderLinkPeers))
	}

	if out.Link != "https://t.me/addlist/abc" || out.FolderID != 5 || !slices.Equal(out.Peers, []string{"-1000000000010"}) {
		t.Errorf("result = %+v, want the link, the folder and the chat's bot-API ID", out)
	}
}

func TestFoldersInviteLinkEdit_PassesOnlyWhatWasGiven(t *testing.T) {
	empty := ""

	for name, tc := range map[string]struct {
		params FoldersInviteLinkEditParams
		write  string
		peers  bool
	}{
		"chats":      {FoldersInviteLinkEditParams{Peers: []string{"@news"}}, "edit 5 abc kept", true},
		"clear name": {FoldersInviteLinkEditParams{Title: &empty}, `edit 5 abc ""`, false},
	} {
		mock := folderLinkClient()
		tc.params.FolderID, tc.params.Link = 5, "abc"

		_, _, err := NewFoldersInviteLinkEditHandler(mock)(context.Background(), nil, tc.params)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if !slices.Equal(mock.folderLinkWrites, []string{tc.write}) || (mock.folderLinkPeers != nil) != tc.peers {
			t.Errorf("%s: writes = %q, chats = %+v", name, mock.folderLinkWrites, mock.folderLinkPeers)
		}
	}
}

func TestFoldersInviteLinkList_ListsEveryLink(t *testing.T) {
	mock := &mockClient{folderLinks: []telegram.FolderLink{
		{Link: "https://t.me/addlist/abc", Title: "Team", Peers: []telegram.InputPeer{folderLinkPeers["@news"]}},
		{Link: "https://t.me/addlist/def"},
	}}

	_, out, err := NewFoldersInviteLinkListHandler(mock)(context.Background(), nil, FoldersInviteLinkListParams{FolderID: 5})
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	want := "Folder 5 has 2 link(s)\nhttps://t.me/addlist/abc \"Team\", 1 chat(s)\nhttps://t.me/addlist/def, 0 chat(s)"
	if out.Count != 2 || len(out.Links) != 2 || out.Output != want {
		t.Errorf("result = %+v, want both links as %q", out, want)
	}
}

func TestFolderLinkTools_RejectMissingArguments(t *testing.T) {
	mock := folderLinkClient()
	ctx := context.Background()

	_, _, createNoFolder := NewFoldersInviteLinkCreateHandler(mock)(ctx, nil,
		FoldersInviteLinkCreateParams{Peers: []string{"@news"}})
	_, _, createNoPeers := NewFoldersInviteLinkCreateHandler(mock)(ctx, nil, FoldersInviteLinkCreateParams{FolderID: 5})
	_, _, listNoFolder := NewFoldersInviteLinkListHandler(mock)(ctx, nil, FoldersInviteLinkListParams{})
	_, _, editNoFolder := NewFoldersInviteLinkEditHandler(mock)(ctx, nil, FoldersInviteLinkEditParams{Link: "abc"})
	_, _, editNoLink := NewFoldersInviteLinkEditHandler(mock)(ctx, nil, FoldersInviteLinkEditParams{FolderID: 5})
	_, _, editNothing := NewFoldersInviteLinkEditHandler(mock)(ctx, nil, FoldersInviteLinkEditParams{FolderID: 5, Link: "abc"})
	_, _, editEmpty := NewFoldersInviteLinkEditHandler(mock)(ctx, nil,
		FoldersInviteLinkEditParams{FolderID: 5, Link: "abc", Peers: []string{}})
	_, _, revokeNoFolder := NewFoldersInviteLinkRevokeHandler(mock)(ctx, nil, FoldersInviteLinkRevokeParams{Link: "abc"})
	_, _, revokeNoLink := NewFoldersInviteLinkRevokeHandler(mock)(ctx, nil, FoldersInviteLinkRevokeParams{FolderID: 5})
	_, _, checkNoLink := NewFoldersInviteCheckHandler(mock)(ctx, nil, FoldersInviteCheckParams{})
	_, _, joinNoLink := NewFoldersJoinInviteHandler(mock)(ctx, nil, FoldersJoinInviteParams{Peers: []string{"@news"}})
	_, _, joinNoPeers := NewFoldersJoinInviteHandler(mock)(ctx, nil, FoldersJoinInviteParams{Link: "abc"})
	_, _, leaveNoFolder := NewFoldersLeaveHandler(mock)(ctx, nil, FoldersLeaveParams{})

	for name, tc := range map[string]struct{ got, want error }{
		"create without a folder": {createNoFolder, ErrFolderIDRequired},
		"create without chats":    {createNoPeers, ErrPeersRequired},
		"list without a folder":   {listNoFolder, ErrFolderIDRequired},
		"edit without a folder":   {editNoFolder, ErrFolderIDRequired},
		"edit without a link":     {editNoLink, ErrLinkRequired},
		"edit of nothing":         {editNothing, ErrFolderLinkNothingToEdit},
		"edit to no chats":        {editEmpty, ErrPeersRequired},
		"revoke without a folder": {revokeNoFolder, ErrFolderIDRequired},
		"revoke without a link":   {revokeNoLink, ErrLinkRequired},
		"check without a link":    {checkNoLink, ErrLinkRequired},
		"join without a link":     {joinNoLink, ErrLinkRequired},
		"join without chats":      {joinNoPeers, ErrPeersRequired},
		"leave without a folder":  {leaveNoFolder, ErrFolderIDRequired},
	} {
		if !errors.Is(tc.got, tc.want) || !errors.Is(tc.got, ErrValidation) {
			t.Errorf("%s: %v, want a validation error %v", name, tc.got, tc.want)
		}
	}

	if len(mock.folderLinkWrites) != 0 {
		t.Errorf("rejected calls still wrote: %q", mock.folderLinkWrites)
	}
}

func TestFoldersInviteCheck_ShowsBothSides(t *testing.T) {
	offer := folderLinkOffer()
	joined := &telegram.FolderInvite{FolderID: 7, Missing: offer.Missing[2:], Already: offer.Missing[:1]}
	mock := &mockClient{folderInvites: []*telegram.FolderInvite{offer, joined}}
	check := NewFoldersInviteCheckHandler(mock)

	_, out, err := check(context.Background(), nil, FoldersInviteCheckParams{Link: "abc"})
	if err != nil {
		t.Fatalf("check: %v", err)
	}

	if out.Title != "Team" || out.FolderID != 0 || len(out.Missing) != 3 || out.Already == nil || len(out.Already) != 0 {
		t.Errorf("result = %+v, want three chats to add and an empty already list", out)
	}

	if want := (FolderLinkChatItem{Peer: "-1000000000010", Name: "News", Username: "news", Accessible: true}); out.Missing[0] != want {
		t.Errorf("chat = %+v, want %+v", out.Missing[0], want)
	}

	_, out, err = check(context.Background(), nil, FoldersInviteCheckParams{Link: "abc"})
	if err != nil {
		t.Fatalf("check of a joined folder: %v", err)
	}

	want := "Already joined as folder 7\nnot taken from the link yet:\n" +
		"- Closed [channel:-1000000000012], closed to this account or not described by Telegram\n" +
		"already taken from the link:\n- News [@news]"
	if out.FolderID != 7 || out.Output != want {
		t.Errorf("result = %+v, want folder 7 and %q", out, want)
	}
}

func TestFoldersJoinInvite_RefusesTheWholeCallBeforeJoining(t *testing.T) {
	for ref, want := range map[string]error{
		"@stranger": ErrChatNotInFolderLink,
		// The same number as @news, in the basic group's ID space.
		"-10":     ErrChatNotInFolderLink,
		"@closed": ErrFolderLinkChatClosed,
	} {
		mock := folderLinkClient()
		mock.folderInvites = []*telegram.FolderInvite{folderLinkOffer()}

		result, _, err := NewFoldersJoinInviteHandler(mock)(context.Background(), nil,
			FoldersJoinInviteParams{Link: "abc", Peers: []string{"@news", ref}})
		if !errors.Is(err, want) || !errors.Is(err, ErrValidation) || result == nil || !result.IsError {
			t.Errorf("%s: err = %v, want %v", ref, err, want)
		}

		if len(mock.folderLinkWrites) != 0 {
			t.Errorf("%s: a refused join still sent %q", ref, mock.folderLinkWrites)
		}
	}
}

func TestFoldersJoinInvite_JoinsOnlyWhatIsMissing(t *testing.T) {
	offer := folderLinkOffer()
	mock := folderLinkClient()
	mock.folderInvites = []*telegram.FolderInvite{{FolderID: 7, Missing: offer.Missing[1:], Already: offer.Missing[:1]}}

	_, out, err := NewFoldersJoinInviteHandler(mock)(context.Background(), nil,
		FoldersJoinInviteParams{Link: "abc", Peers: []string{"@news", "@work", "@work"}})
	if err != nil {
		t.Fatalf("join: %v", err)
	}

	if !slices.Equal(mock.folderLinkPeers, []telegram.InputPeer{folderLinkPeers["@work"]}) {
		t.Errorf("joined %+v, want @work once", mock.folderLinkPeers)
	}

	if out.FolderID != 7 || !slices.Equal(out.Joined, []string{"-1000000000011"}) ||
		out.Output != "Telegram accepted the request to join 1 chat(s) of the folder link, as folder 7" {
		t.Errorf("result = %+v, want folder 7 and @work", out)
	}
}

// A repeated join finds its chats already taken and asks to join nothing.
func TestFoldersJoinInvite_RepeatSendsNoJoin(t *testing.T) {
	mock := folderLinkClient()
	mock.folderInvites = []*telegram.FolderInvite{{FolderID: 7, Already: folderLinkOffer().Missing[:1]}}

	_, out, err := NewFoldersJoinInviteHandler(mock)(context.Background(), nil,
		FoldersJoinInviteParams{Link: "abc", Peers: []string{"@news"}})
	if err != nil || len(mock.folderLinkWrites) != 0 {
		t.Fatalf("err = %v, writes = %q; want success without a write", err, mock.folderLinkWrites)
	}

	if out.FolderID != 7 || out.Joined == nil || out.Output != "Every chat named was already taken from this link, as folder 7" {
		t.Errorf("result = %+v, want the state of folder 7", out)
	}
}

func TestFoldersJoinInvite_FindsTheNewFoldersID(t *testing.T) {
	for name, tc := range map[string]struct {
		fromReply int
		readBack  []*telegram.FolderInvite
		want      int
		output    string
	}{
		"in the reply": {6, nil, 6, "as folder 6"},
		"read back":    {0, []*telegram.FolderInvite{{FolderID: 8}}, 8, "as folder 8"},
		"unknown":      {0, nil, 0, "did not name the folder"},
	} {
		mock := folderLinkClient()
		mock.joinedFolderID = tc.fromReply
		mock.folderInvites = append([]*telegram.FolderInvite{folderLinkOffer()}, tc.readBack...)

		_, out, err := NewFoldersJoinInviteHandler(mock)(context.Background(), nil,
			FoldersJoinInviteParams{Link: "abc", Peers: []string{"@news"}})
		if err != nil || out.FolderID != tc.want || !strings.Contains(out.Output, tc.output) {
			t.Errorf("%s: result = %+v, err = %v; want folder %d and %q", name, out, err, tc.want, tc.output)
		}
	}
}

func TestFoldersLeave_NamesWhatWasLeft(t *testing.T) {
	for name, tc := range map[string]struct {
		leave []string
		want  string
	}{
		"folder only": {nil, "Shared folder 5 is deleted"},
		"with a chat": {[]string{"@news"}, "Shared folder 5 is deleted, and 1 of its chats left"},
	} {
		mock := folderLinkClient()

		_, out, err := NewFoldersLeaveHandler(mock)(context.Background(), nil,
			FoldersLeaveParams{FolderID: 5, LeavePeers: tc.leave})
		if err != nil || out.Output != tc.want || len(mock.folderLinkPeers) != len(tc.leave) {
			t.Errorf("%s: output = %q, err = %v, left %+v; want %q", name, out.Output, err, mock.folderLinkPeers, tc.want)
		}
	}
}

// The username and the numeric ID can resolve with different access hashes.
func TestFolderLinkTools_CollapseARepeatedChat(t *testing.T) {
	peers := []telegram.InputPeer{
		{Type: telegram.PeerChannel, ID: 10, AccessHash: 1},
		{Type: telegram.PeerChannel, ID: 10, AccessHash: 2},
	}

	mock := &mockClient{folderInvites: []*telegram.FolderInvite{folderLinkOffer()}}
	mock.resolvePeerFn = func(string) (telegram.InputPeer, error) {
		return peers[(len(mock.resolvedQueries)-1)%len(peers)], nil
	}

	ctx := context.Background()
	refs := []string{"@news", "-1000000000010"}

	for name, call := range map[string]func() (string, error){
		"create": func() (string, error) {
			_, _, err := NewFoldersInviteLinkCreateHandler(mock)(ctx, nil, FoldersInviteLinkCreateParams{FolderID: 5, Peers: refs})

			return "", err
		},
		"edit": func() (string, error) {
			_, _, err := NewFoldersInviteLinkEditHandler(mock)(ctx, nil,
				FoldersInviteLinkEditParams{FolderID: 5, Link: "abc", Peers: refs})

			return "", err
		},
		"join": func() (string, error) {
			_, out, err := NewFoldersJoinInviteHandler(mock)(ctx, nil, FoldersJoinInviteParams{Link: "abc", Peers: refs})

			return out.Output, err
		},
		"leave": func() (string, error) {
			_, out, err := NewFoldersLeaveHandler(mock)(ctx, nil, FoldersLeaveParams{FolderID: 5, LeavePeers: refs})

			return out.Output, err
		},
	} {
		mock.folderLinkPeers = nil

		output, err := call()
		if err != nil || !slices.Equal(mock.folderLinkPeers, peers[:1]) || strings.Contains(output, "2") {
			t.Errorf("%s: output = %q, err = %v, sent %+v; want one chat", name, output, err, mock.folderLinkPeers)
		}
	}
}

func TestFolderLinkErrors_ExplainTheLimit(t *testing.T) {
	for code, want := range map[string]string{
		"CHATLISTS_TOO_MUCH":   "limit of shared folders",
		"INVITES_TOO_MUCH":     "limit of invite links",
		"FILTER_NOT_SUPPORTED": "no chat-kind rules",
		"INVITE_SLUG_EXPIRED":  "revoked or mistyped",
	} {
		err := telegramErr("failed", tgerr.New(400, code))
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %q, want it to mention %q", code, err, want)
		}
	}
}

// A link's refusals are decided here, so they are not Telegram's failures.
func TestFolderLinkErrors_RefusalsAreValidationErrors(t *testing.T) {
	for _, failure := range []error{
		telegram.ErrFolderLinkInvalid, telegram.ErrFolderLinkBasicGroup, telegram.ErrFolderLinkUser,
		telegram.ErrFolderLinkNotFound, telegram.ErrFolderNotShared, telegram.ErrChatNotInFolder,
	} {
		err := telegramErr("failed", errors.Wrap(failure, "context"))
		if !errors.Is(err, ErrValidation) || errors.Is(err, ErrTelegram) {
			t.Errorf("%v is not a validation error", failure)
		}
	}
}

// folderLinkCalls runs each tool against client, naming ref where the tool
// takes a chat.
func folderLinkCalls(client telegram.Client, ref string) map[string]func() (*mcp.CallToolResult, error) {
	ctx := context.Background()
	refs := []string{ref}

	return map[string]func() (*mcp.CallToolResult, error){
		"create": func() (*mcp.CallToolResult, error) {
			res, _, err := NewFoldersInviteLinkCreateHandler(client)(ctx, nil, FoldersInviteLinkCreateParams{FolderID: 5, Peers: refs})

			return res, err
		},
		"list": func() (*mcp.CallToolResult, error) {
			res, _, err := NewFoldersInviteLinkListHandler(client)(ctx, nil, FoldersInviteLinkListParams{FolderID: 5})

			return res, err
		},
		"edit": func() (*mcp.CallToolResult, error) {
			res, _, err := NewFoldersInviteLinkEditHandler(client)(ctx, nil,
				FoldersInviteLinkEditParams{FolderID: 5, Link: "abc", Peers: refs})

			return res, err
		},
		"join": func() (*mcp.CallToolResult, error) {
			res, _, err := NewFoldersJoinInviteHandler(client)(ctx, nil, FoldersJoinInviteParams{Link: "abc", Peers: refs})

			return res, err
		},
		"leave": func() (*mcp.CallToolResult, error) {
			res, _, err := NewFoldersLeaveHandler(client)(ctx, nil, FoldersLeaveParams{FolderID: 5, LeavePeers: refs})

			return res, err
		},
	}
}

func TestFolderLinkTools_ReportTelegramsRefusal(t *testing.T) {
	for _, name := range []string{"create", "list", "edit", "join", "leave"} {
		mock := folderLinkClient()
		mock.folderInvites = []*telegram.FolderInvite{folderLinkOffer()}
		mock.err = tgerr.New(400, "CHANNELS_TOO_MUCH")

		res, err := folderLinkCalls(mock, "@news")[name]()
		if !errors.Is(err, ErrTelegram) || !tgerr.Is(err, "CHANNELS_TOO_MUCH") || res == nil || !res.IsError {
			t.Errorf("%s: result = %+v, err = %v; want Telegram's refusal as an error", name, res, err)
		}
	}
}

func TestFolderLinkTools_AFailedCheckStopsTheCall(t *testing.T) {
	mock := folderLinkClient()

	checked, _, checkErr := NewFoldersInviteCheckHandler(mock)(context.Background(), nil, FoldersInviteCheckParams{Link: "abc"})
	joined, joinErr := folderLinkCalls(mock, "@news")["join"]()

	if !errors.Is(checkErr, ErrTelegram) || checked == nil || !checked.IsError {
		t.Errorf("check: result = %+v, err = %v; want an error", checked, checkErr)
	}

	if !errors.Is(joinErr, ErrTelegram) || joined == nil || !joined.IsError || len(mock.folderLinkWrites) != 0 {
		t.Errorf("join: result = %+v, err = %v, writes = %q; want an error and no write", joined, joinErr, mock.folderLinkWrites)
	}
}

func TestFolderLinkTools_AnUnresolvedChatSendsNothing(t *testing.T) {
	for _, name := range []string{"create", "edit", "join", "leave"} {
		mock := folderLinkClient()
		mock.folderInvites = []*telegram.FolderInvite{folderLinkOffer()}

		res, err := folderLinkCalls(mock, "@nobody")[name]()
		if err == nil || !strings.Contains(err.Error(), "no peer @nobody") || res == nil || !res.IsError {
			t.Errorf("%s: result = %+v, err = %v; want the resolve error", name, res, err)
		}

		if len(mock.folderLinkWrites) != 0 {
			t.Errorf("%s: sent %q after a failed resolve", name, mock.folderLinkWrites)
		}
	}
}
