package main

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

// TestWaitSchema_ServiceActionsEnum pins the actions a client may wait for
// against the ones a service message can carry, both ways.
func TestWaitSchema_ServiceActionsEnum(t *testing.T) {
	for _, tool := range listRegisteredTools(t) {
		if tool.Name != "tg_messages_wait" {
			continue
		}

		raw, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatalf("marshal InputSchema: %v", err)
		}

		var schema struct {
			Required   []string `json:"required"`
			Properties map[string]struct {
				Items struct {
					Enum []string `json:"enum"`
				} `json:"items"`
			} `json:"properties"`
		}

		err = json.Unmarshal(raw, &schema)
		if err != nil {
			t.Fatalf("unmarshal InputSchema: %v", err)
		}

		if got := schema.Properties["serviceActions"].Items.Enum; !slices.Equal(got, telegram.ServiceActions()) {
			t.Errorf("serviceActions enum = %v, want %v", got, telegram.ServiceActions())
		}

		if slices.Contains(schema.Required, "serviceActions") {
			t.Error("serviceActions is required")
		}

		return
	}

	t.Fatal("tg_messages_wait is not registered")
}
