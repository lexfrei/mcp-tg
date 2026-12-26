package events

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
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
	client := newScriptedClient(10, 11)
	client.join(12)
	poll := newPoller(client)
	schema := specSchema(t, "PollEventsResult", "EventOccurrence")

	for _, params := range []*PollParams{pollParams(at(10)), pollParams(at(11)), servicePollParams(at(10))} {
		err := schema.Validate(onTheWire(t, mustPoll(t, poll, params)))
		if err != nil {
			t.Errorf("%s from %s: %v", params.Name, *params.Cursor, err)
		}
	}
}

// Occurrence.Data has no static shape, so every event type is polled and its
// payloads are held to the schema events/list gives for that name. The schema
// is shut here for the reason specSchema shuts its own.
func TestPollData_ConformsToThePayloadSchema(t *testing.T) {
	listed, err := list(tools.NewRegistry(tools.ToolPolicy{}), nil)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	client := newScriptedClient(10, 11, 12)
	client.history[0].FromID = 0
	client.history[0].Checklist = &telegram.Checklist{Tasks: []telegram.ChecklistTask{
		{ID: 1, Entities: []telegram.Entity{{Type: telegram.EntityTypeBold}}, CompletedBy: &telegram.PeerRef{}, CompletedAt: 1}, {ID: 2},
	}}
	client.join(13, 14)
	client.history[0].FromID = 0
	client.history[0].Service = &telegram.ServiceAction{
		Action: telegram.ServiceMembersAdded, Users: []telegram.PeerRef{{Peer: telegram.InputPeer{ID: 5}}},
	}

	for _, event := range listed.Events {
		event.PayloadSchema.AdditionalProperties = &jsonschema.Schema{Not: &jsonschema.Schema{}}

		schema, err := event.PayloadSchema.Resolve(nil)
		if err != nil {
			t.Fatalf("%s: resolve: %v", event.Name, err)
		}

		params := pollParams(at(10))
		params.Name = event.Name

		occurrences := mustPoll(t, newPoller(client), params).Events
		if len(occurrences) != 2 {
			t.Errorf("%s: %d events, want 2", event.Name, len(occurrences))
		}

		for _, occurrence := range occurrences {
			err = schema.Validate(onTheWire(t, occurrence.Data))
			if occurrence.Name != event.Name || err != nil {
				t.Errorf("%s: event %s named %s: %v", event.Name, occurrence.EventID, occurrence.Name, err)
			}
		}
	}
}

// A client may hold the schema it read earlier, so nothing in a payload may be
// limited to what this version sends.
func TestPayloadSchemas_StayOpen(t *testing.T) {
	listed, err := list(tools.NewRegistry(tools.ToolPolicy{}), nil)
	if err != nil {
		t.Fatalf("list: %v", err)
	}

	var check func(path string, schema *jsonschema.Schema)

	check = func(path string, schema *jsonschema.Schema) {
		if schema.AdditionalProperties != nil || schema.Enum != nil {
			t.Errorf("%s is closed: additionalProperties %v, enum %v", path, schema.AdditionalProperties, schema.Enum)
		}

		for name, property := range schema.Properties {
			check(path+"."+name, property)
		}

		if schema.Items != nil {
			check(path+"[]", schema.Items)
		}
	}

	for _, event := range listed.Events {
		check(event.Name, event.PayloadSchema)
	}

	action := listed.Events[1].PayloadSchema.Properties["action"].Description
	for _, known := range telegram.ServiceActions() {
		if !strings.Contains(action, known) {
			t.Errorf("the description of action does not name %s", known)
		}
	}
}

func TestList_RejectsACursor(t *testing.T) {
	_, err := list(tools.NewRegistry(tools.ToolPolicy{}), &ListParams{Cursor: "next"})
	checkCode(t, err, jsonrpc.CodeInvalidParams)
}
