package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// An access hash is an int64 no tool takes back.
func TestToolOutputs_CarryNoAccessHash(t *testing.T) {
	for _, tool := range listRegisteredTools(t) {
		raw, err := json.Marshal(tool.OutputSchema)
		if err != nil {
			t.Fatalf("%s: marshal OutputSchema: %v", tool.Name, err)
		}

		if strings.Contains(strings.ToLower(string(raw)), "accesshash") {
			t.Errorf("%s: its result can serialize an access hash", tool.Name)
		}
	}
}
