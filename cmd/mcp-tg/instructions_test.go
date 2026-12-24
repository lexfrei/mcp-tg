package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lexfrei/mcp-tg/v2/internal/tools"
)

func TestServerInstructions_FollowThePolicy(t *testing.T) {
	tests := []struct {
		name    string
		policy  tools.ToolPolicy
		present []string
		absent  []string
	}{
		{
			name:    "no restrictions",
			policy:  tools.ToolPolicy{},
			present: []string{"t.me/+invite_hash", "tg_messages_search_global", "parseMode", "tg_inline_query"},
			absent:  []string{"safe to call freely"},
		},
		{
			name:    "allowed peers",
			policy:  tools.NewToolPolicy(false, nil, nil, true),
			present: []string{"https://t.me/username", "parseMode", "nextOffset*"},
			absent:  []string{"invite", "tg_messages_search_global", "offsetRate"},
		},
		{
			name:    "read-only",
			policy:  tools.NewToolPolicy(true, nil, nil, false),
			present: []string{"t.me/+invite_hash", "tg_messages_search_global", "tg_inline_query sends its query text to the bot"},
			absent:  []string{"parseMode", "entitiesParsed"},
		},
		{
			name:    "inline queries disabled",
			policy:  tools.NewToolPolicy(true, nil, []string{"tg_inline_query"}, false),
			present: []string{"Read-only tools leave the account unchanged. "},
			absent:  []string{"tg_inline_query", "bot it names"},
		},
		{
			name:    "tools list without a text tool",
			policy:  tools.NewToolPolicy(false, []string{"tg_messages_list"}, nil, false),
			present: []string{"t.me/+invite_hash", "offsetId"},
			absent:  []string{"tg_messages_search_global", "parseMode"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			instructions := serverInstructions(&tt.policy)

			for _, needle := range tt.present {
				if !strings.Contains(instructions, needle) {
					t.Errorf("instructions leave out %q:\n%s", needle, instructions)
				}
			}

			for _, needle := range tt.absent {
				if strings.Contains(instructions, needle) {
					t.Errorf("instructions mention %q:\n%s", needle, instructions)
				}
			}
		})
	}
}

// textTools is a hand list; this keeps it equal to the tools whose schema
// takes parseMode, in both directions.
func TestServerInstructions_ExplainParseModeExactlyForTextTools(t *testing.T) {
	for _, tool := range listRegisteredTools(t) {
		policy := tools.NewToolPolicy(false, []string{tool.Name}, nil, false)

		explained := strings.Contains(serverInstructions(&policy), "parseMode")
		if takes := takesParseMode(t, tool); explained != takes {
			t.Errorf("%s takes parseMode: %v, instructions offering only it explain parseMode: %v",
				tool.Name, takes, explained)
		}
	}
}

func takesParseMode(t *testing.T, tool *mcp.Tool) bool {
	t.Helper()

	raw, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatalf("%s: marshal InputSchema: %v", tool.Name, err)
	}

	var schema wireSchema
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("%s: unmarshal InputSchema: %v", tool.Name, err)
	}

	_, ok := schema.Properties["parseMode"]

	return ok
}
