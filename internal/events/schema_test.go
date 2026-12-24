package events

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
)

// specSchema resolves one definition of the extension's published schema. Its
// objects are open; the ones named in closed are shut, so that a misspelled
// optional field fails instead of passing as an extra one.
func specSchema(t *testing.T, name string, closed ...string) *jsonschema.Resolved {
	t.Helper()

	raw, err := os.ReadFile("testdata/schema.json")
	if err != nil {
		t.Fatalf("read the schema: %v", err)
	}

	var schema jsonschema.Schema

	err = json.Unmarshal(raw, &schema)
	if err != nil {
		t.Fatalf("parse the schema: %v", err)
	}

	for _, def := range append(closed, name) {
		schema.Defs[def].AdditionalProperties = &jsonschema.Schema{Not: &jsonschema.Schema{}}
	}

	schema.Ref = "#/$defs/" + name

	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve the schema: %v", err)
	}

	return resolved
}

func onTheWire(t *testing.T, value any) any {
	t.Helper()

	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var wire any

	err = json.Unmarshal(raw, &wire)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	return wire
}

func TestListResult_MatchesTheSpecSchema(t *testing.T) {
	result, err := list(tools.NewRegistry(tools.ToolPolicy{}), nil)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	err = specSchema(t, "ListEventsResult", "EventType").Validate(onTheWire(t, result))
	if err != nil {
		t.Error(err)
	}
}

func TestPollResult_MatchesTheSpecSchema(t *testing.T) {
	poll := newPoller(newScriptedClient(10, 11))
	schema := specSchema(t, "PollEventsResult", "EventOccurrence")

	for _, cursor := range []string{at(10), at(11)} {
		err := schema.Validate(onTheWire(t, mustPoll(t, poll, pollParams(cursor))))
		if err != nil {
			t.Errorf("cursor %s: %v", cursor, err)
		}
	}
}

func TestPollData_ConformsToThePayloadSchema(t *testing.T) {
	schema, err := payloadSchema(tools.NewRegistry(tools.ToolPolicy{})).Resolve(nil)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}

	client := newScriptedClient(10, 11, 12)
	client.history[0].FromID = 0

	for _, event := range mustPoll(t, newPoller(client), pollParams(at(10))).Events {
		validateErr := schema.Validate(onTheWire(t, event.Data))
		if validateErr != nil {
			t.Errorf("event %s: %v", event.EventID, validateErr)
		}
	}
}

func TestList_RejectsACursor(t *testing.T) {
	_, err := list(tools.NewRegistry(tools.ToolPolicy{}), &ListParams{Cursor: "next"})
	checkCode(t, err, jsonrpc.CodeInvalidParams)
}
