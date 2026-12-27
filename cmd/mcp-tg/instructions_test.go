package main

import (
	"encoding/json"
	"strings"
	"testing"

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
			present: []string{"t.me/+invite_hash", "tg_messages_search_global", "parseMode", "tg_formatting_help", "tg_inline_query"},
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
			absent:  []string{"parseMode", "entitiesParsed", "tg_formatting_help"},
		},
		{
			name:    "inline queries disabled",
			policy:  tools.NewToolPolicy(true, nil, []string{"tg_inline_query"}, false),
			present: []string{"Read-only tools leave the account unchanged. "},
			absent:  []string{"tg_inline_query", "bot it names"},
		},
		{
			name:    "drafts as the only text tool",
			policy:  tools.NewToolPolicy(false, []string{"tg_drafts_set"}, nil, false),
			present: []string{"parseMode", "![\U0001F916](tg://emoji?id=<document id>)"},
			absent:  []string{"entitiesParsed"},
		},
		{
			name:    "formatting help disabled",
			policy:  tools.NewToolPolicy(false, nil, []string{"tg_formatting_help"}, false),
			present: []string{"parseMode"},
			absent:  []string{"tg_formatting_help"},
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

// textTools and sentTextTools are hand lists; this keeps them equal to the
// tools whose schema takes parseMode and whose result carries entitiesParsed,
// in both directions.
func TestServerInstructions_ExplainParseModeExactlyForTextTools(t *testing.T) {
	for _, tool := range listRegisteredTools(t) {
		policy := tools.NewToolPolicy(false, []string{tool.Name}, nil, false)

		for field, schema := range map[string]any{"parseMode": tool.InputSchema, "entitiesParsed": tool.OutputSchema} {
			explained := strings.Contains(serverInstructions(&policy), field)
			if has := schemaHasProperty(t, schema, field); explained != has {
				t.Errorf("%s has %s: %v, instructions offering only it explain %s: %v",
					tool.Name, field, has, field, explained)
			}
		}
	}
}

func schemaHasProperty(t *testing.T, schema any, property string) bool {
	t.Helper()

	raw, err := json.Marshal(schema)
	if err != nil {
		t.Fatalf("marshal schema: %v", err)
	}

	var wire wireSchema
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}

	_, ok := wire.Properties[property]

	return ok
}
