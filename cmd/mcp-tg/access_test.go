package main

import (
	"context"
	"regexp"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"

	"github.com/lexfrei/mcp-tg/v2/internal/config"
	"github.com/lexfrei/mcp-tg/v2/internal/middleware"
	tgclient "github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func listToolsUnder(t *testing.T, access *config.Access) []*mcp.Tool {
	t.Helper()

	_, listed := serveUnder(t, access)

	return listed
}

// serveUnder connects a client to a server built for access and returns
// the instructions it was handed and the tools it can list.
func serveUnder(t *testing.T, access *config.Access) (string, []*mcp.Tool) {
	t.Helper()

	ctx := context.Background()

	authDone := make(chan struct{})
	close(authDone)

	server, err := newHeadlessServer(
		testutil.NoopClient{}, "/tmp/mcp-tg/downloads", nil,
		tgclient.NewSubscriptionBroker(), authDone, middleware.NewSessionHealth(), toolPolicy(access), discardLogger(),
	)
	if err != nil {
		t.Fatalf("build server: %v", err)
	}

	ct, st := mcp.NewInMemoryTransports()

	_, err = server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}

	cs, err := mcp.NewClient(&mcp.Implementation{Name: "access", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}

	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}

	return cs.InitializeResult().Instructions, res.Tools
}

// Read-only mode must leave exactly the read-only half of the census: a
// tool missing its annotation would otherwise slip in as writable or drop
// out as unreadable without anything failing.
func TestReadOnlyMode_ListsOnlyReadOnlyTools(t *testing.T) {
	listed := listToolsUnder(t, &config.Access{ReadOnly: true})

	if len(listed) != wantReadOnlyTools {
		t.Errorf("read-only server lists %d tools, want the %d read-only ones", len(listed), wantReadOnlyTools)
	}

	for _, tool := range listed {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("read-only server lists %s, which is not read-only", tool.Name)
		}
	}
}

func TestToolsAllowlist_ListsOnlyTheNamedTools(t *testing.T) {
	listed := listToolsUnder(t, &config.Access{Tools: []string{"tg_messages_list", "tg_messages_send"}})

	names := make(map[string]bool, len(listed))
	for _, tool := range listed {
		names[tool.Name] = true
	}

	want := []string{"tg_messages_list", "tg_messages_send", tools.ServerVersionToolName}
	if len(names) != len(want) {
		t.Errorf("listed %d tools, want %d: %v", len(names), len(want), names)
	}

	for _, name := range want {
		if !names[name] {
			t.Errorf("%s is missing", name)
		}
	}
}

// The account-wide tools, and the ones that reach a chat by an invite link
// or a phone number, are hidden; the filtered listings stay.
func TestAllowedPeers_HideAccountWideTools(t *testing.T) {
	listed := listToolsUnder(t, &config.Access{AllowedPeers: []string{"@friend"}})

	names := make(map[string]bool, len(listed))
	for _, tool := range listed {
		names[tool.Name] = true
	}

	for _, name := range []string{
		"tg_messages_search_global", "tg_messages_clear_all_drafts", "tg_drafts_list",
		"tg_folders_list", "tg_folders_create", "tg_folders_edit", "tg_folders_delete", "tg_folders_reorder",
		"tg_folders_invite_link_create", "tg_folders_invite_link_list", "tg_folders_invite_link_edit",
		"tg_folders_invite_link_revoke", "tg_folders_invite_check", "tg_folders_join_invite", "tg_folders_leave",
		"tg_groups_invite_check", "tg_groups_join_invite", "tg_contacts_import",
		"tg_privacy_get", "tg_privacy_set", "tg_chats_create",
	} {
		if names[name] {
			t.Errorf("allowlisted server lists account-wide %s", name)
		}
	}

	for _, name := range []string{"tg_dialogs_list", "tg_contacts_list", "tg_chats_search_public"} {
		if !names[name] {
			t.Errorf("allowlisted server hides %s, which it filters", name)
		}
	}
}

var instructionToolName = regexp.MustCompile(`tg_[a-z0-9_]+`)

// The instructions are the model's account of what it can do, so a tool
// they name that the access settings removed is a call that cannot work.
func TestServerInstructions_NameOnlyRegisteredTools(t *testing.T) {
	for name, access := range map[string]*config.Access{
		"no restrictions": {},
		"allowed peers":   {AllowedPeers: []string{"@friend"}},
		"read-only":       {ReadOnly: true},
		"tools list":      {Tools: []string{"tg_messages_list"}},
		"disabled tools":  {DisabledTools: []string{"tg_messages_search_global"}},
	} {
		t.Run(name, func(t *testing.T) {
			instructions, listed := serveUnder(t, access)

			registered := make(map[string]bool, len(listed))
			for _, tool := range listed {
				registered[tool.Name] = true
			}

			named := instructionToolName.FindAllString(instructions, -1)
			if name == "no restrictions" && len(named) == 0 {
				t.Error("unrestricted instructions name no tool, so this test checks nothing")
			}

			for _, tool := range named {
				if !registered[tool] {
					t.Errorf("instructions name %s, which this server does not register", tool)
				}
			}
		})
	}
}

// A misspelt name in TELEGRAM_DISABLED_TOOLS would leave the tool it meant
// to disable enabled; startup must refuse it instead.
func TestUnknownToolName_FailsStartup(t *testing.T) {
	authDone := make(chan struct{})

	_, err := newHeadlessServer(
		testutil.NoopClient{}, "/tmp/mcp-tg/downloads", nil,
		tgclient.NewSubscriptionBroker(), authDone, middleware.NewSessionHealth(),
		toolPolicy(&config.Access{DisabledTools: []string{"tg_messages_delet"}}), discardLogger(),
	)
	if !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("err = %v, want ErrUnknownTool", err)
	}

	// Live-tested wording: the sentence first, then the offending name.
	want := "unknown tool name in TELEGRAM_TOOLS or TELEGRAM_DISABLED_TOOLS: tg_messages_delet"
	if err.Error() != want {
		t.Errorf("err = %q, want %q", err.Error(), want)
	}
}

// With TELEGRAM_ALLOWED_PEERS set the server talks to Telegram through the
// allowlist: an unlisted numeric peer is refused before any request.
func TestAccessClient_PutsTheAllowlistInFront(t *testing.T) {
	invoker := &recordingInvoker{errs: []error{errOffline, errOffline, errOffline}}
	wrapper := tgclient.NewWrapper(tg.NewClient(invoker))

	if client := accessClient(wrapper, &config.Access{}); client != tgclient.Client(wrapper) {
		t.Errorf("without allowed peers the client is %T, want the wrapper itself", client)
	}

	client := accessClient(wrapper, &config.Access{AllowedPeers: []string{"100"}})

	_, err := client.ResolvePeer(context.Background(), "999")
	if !errors.Is(err, tgclient.ErrPeerNotAllowed) || len(invoker.inputs) != 0 {
		t.Errorf("ResolvePeer(999) = %v after %d request(s), want ErrPeerNotAllowed before any",
			err, len(invoker.inputs))
	}
}

var errOffline = errors.New("offline")
