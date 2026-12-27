package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/lexfrei/mcp-tg/v2/internal/config"
	"github.com/lexfrei/mcp-tg/v2/internal/middleware"
	tgclient "github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
)

// companionMentions is what a tool says about another one when both are
// registered: the guidance that makes a model call the right tool first.
var companionMentions = map[string][]string{
	"tg_chats_get_send_as":         {"tg_chats_set_send_as"},
	"tg_chats_search_public":       {"tg_contacts_search", "tg_dialogs_search"},
	"tg_checklists_add_tasks":      {"tg_formatting_help"},
	"tg_checklists_create":         {"tg_chats_get_send_as", "tg_formatting_help"},
	"tg_checklists_edit":           {"tg_messages_get", "tg_formatting_help"},
	"tg_checklists_mark":           {"tg_messages_get"},
	"tg_contacts_search":           {"tg_chats_search_public"},
	"tg_dialogs_search":            {"tg_chats_search_public"},
	"tg_drafts_set":                {"tg_formatting_help"},
	"tg_folders_delete":            {"tg_folders_leave"},
	"tg_folders_edit":              {"tg_folders_list"},
	"tg_folders_join_invite":       {"tg_folders_invite_check"},
	"tg_folders_reorder":           {"tg_folders_list"},
	"tg_groups_invite_link_create": {"tg_groups_invite_link_get"},
	"tg_inline_query":              {"tg_inline_send"},
	"tg_inline_send":               {"tg_inline_query", "tg_chats_get_send_as"},
	"tg_media_send_album":          {"tg_chats_get_send_as", "tg_formatting_help"},
	"tg_media_send_voice":          {"tg_chats_get_send_as"},
	"tg_messages_edit":             {"tg_formatting_help"},
	"tg_messages_forward":          {"tg_chats_get_send_as"},
	"tg_messages_get_buttons":      {"tg_messages_press_button"},
	"tg_messages_press_button":     {"tg_messages_get_buttons"},
	"tg_messages_send":             {"tg_chats_get_send_as", "tg_formatting_help"},
	"tg_messages_send_contact":     {"tg_chats_get_send_as"},
	"tg_messages_send_file":        {"tg_chats_get_send_as", "tg_formatting_help"},
	"tg_messages_wait":             {"tg_messages_list"},
	"tg_polls_vote":                {"tg_polls_get"},
	"tg_privacy_set":               {"tg_privacy_get"},
	"tg_stickers_send":             {"tg_stickers_get_set", "tg_chats_get_send_as"},
	"tg_topics_create":             {"tg_chats_get_send_as"},
}

func TestToolDefinitions_NameTheirCompanions(t *testing.T) {
	definitions := map[string]string{}

	for _, tool := range listToolsUnder(t, &config.Access{}) {
		definition, err := json.Marshal(tool)
		if err != nil {
			t.Fatalf("marshal %s: %v", tool.Name, err)
		}

		definitions[tool.Name] = string(definition)
	}

	for tool, companions := range companionMentions {
		for _, companion := range companions {
			if !strings.Contains(definitions[tool], companion) {
				t.Errorf("%s does not name %s in the full install", tool, companion)
			}
		}
	}
}

// A tool that names another in its description or schema sends the model to
// a tool the access settings may have removed.
func TestToolDefinitions_NameOnlyRegisteredTools(t *testing.T) {
	policies := map[string]*config.Access{
		"no restrictions": {},
		"allowed peers":   {AllowedPeers: []string{"@friend"}},
		"read-only":       {ReadOnly: true},
	}

	for _, companions := range companionMentions {
		for _, companion := range companions {
			policies["without "+companion] = &config.Access{DisabledTools: []string{companion}}
		}
	}

	// Each tool alone is the narrowest list an operator can write.
	for _, tool := range listToolsUnder(t, &config.Access{}) {
		policies["only "+tool.Name] = &config.Access{Tools: []string{tool.Name}}
	}

	for name, access := range policies {
		t.Run(name, func(t *testing.T) {
			listed := listToolsUnder(t, access)

			registered := make(map[string]bool, len(listed))
			for _, tool := range listed {
				registered[tool.Name] = true
			}

			for _, tool := range listed {
				definition, err := json.Marshal(tool)
				if err != nil {
					t.Fatalf("marshal %s: %v", tool.Name, err)
				}

				for _, named := range instructionToolName.FindAllString(string(definition), -1) {
					if !registered[named] {
						t.Errorf("%s names %s, which this server does not register", tool.Name, named)
					}
				}
			}
		})
	}
}

// Error messages and result text reach the model too, and no listing walks
// them: outside a tool's own name declaration, no string may name a tool.
func TestToolStrings_NameNoTool(t *testing.T) {
	declaration := regexp.MustCompile(`^tg_[a-z0-9_]+$`)

	for _, dir := range []string{"tools", "telegram", "events", "resources", "prompts", "middleware", "completions"} {
		files, err := filepath.Glob(filepath.Join("..", "..", "internal", dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no sources under internal/%s: %v", dir, err)
		}

		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}

			for _, literal := range stringLiterals(t, path) {
				if instructionToolName.MatchString(literal) && !declaration.MatchString(literal) {
					t.Errorf("%s: string names a tool: %q", path, literal)
				}
			}
		}
	}
}

func stringLiterals(t *testing.T, path string) []string {
	t.Helper()

	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	file, err := parser.ParseFile(token.NewFileSet(), path, source, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}

	var literals []string

	ast.Inspect(file, func(node ast.Node) bool {
		literal, ok := node.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}

		value, err := strconv.Unquote(literal.Value)
		if err != nil {
			t.Fatalf("unquote %s in %s: %v", literal.Value, path, err)
		}

		literals = append(literals, value)

		return true
	})

	return literals
}

// eventsDefinition is what events/list tells the model under policy.
func eventsDefinition(t *testing.T, policy tools.ToolPolicy) string {
	t.Helper()

	server, err := buildServer(
		testutil.NoopClient{}, t.TempDir(), nil, tgclient.NewSubscriptionBroker(), loggedIn(),
		middleware.NewSessionHealth(), nil, policy, discardLogger(),
	)
	if err != nil {
		t.Fatalf("build server: %v", err)
	}

	definition, err := json.Marshal(listEvents(t, connectEventsInMemory(t, server, "2026-07-28")))
	if err != nil {
		t.Fatalf("marshal the event types: %v", err)
	}

	return string(definition)
}

func TestEventDefinitions_NameAToolOnlyWhenRegistered(t *testing.T) {
	full := eventsDefinition(t, tools.ToolPolicy{})

	for _, companion := range []string{"tg_messages_get", "tg_messages_list"} {
		if !instructionNames(full, companion) {
			t.Errorf("events/list does not name %s in the full install", companion)
		}

		without := eventsDefinition(t, tools.NewToolPolicy(false, nil, []string{companion}, false))
		if instructionNames(without, companion) {
			t.Errorf("events/list names %s, which is disabled", companion)
		}
	}
}

func instructionNames(text, tool string) bool {
	return slices.Contains(instructionToolName.FindAllString(text, -1), tool)
}
