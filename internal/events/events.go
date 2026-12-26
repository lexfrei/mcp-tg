// Package events implements the poll half of the MCP Events extension
// (io.modelcontextprotocol/events): events/list and events/poll.
//
// Specification: https://github.com/modelcontextprotocol/ext-events
package events

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
)

const (
	// ExtensionID is the key the extension is advertised under.
	ExtensionID = "io.modelcontextprotocol/events"

	// MethodList lists the event types.
	MethodList = "events/list"

	// MethodPoll returns the occurrences after a cursor.
	MethodPoll = "events/poll"

	// MessageReceived is the event type for a new message in a chat.
	MessageReceived = "message.received"

	// ServiceMessageReceived is the event type for a new service message: a
	// join, a pin, a change of the title.
	ServiceMessageReceived = "service_message.received"

	deliveryPoll = "poll"

	// resultComplete is set here because the SDK stamps resultType only on its
	// own result types.
	resultComplete = "complete"
)

// Error codes the extension's specification allocates.
const (
	codeNotFound  = -32023
	codeForbidden = -32024
)

// ListParams are the params of events/list.
type ListParams struct {
	mcp.ParamsBase

	Cursor string `json:"cursor,omitempty"`
}

// ListResult is the result of events/list.
type ListResult struct {
	mcp.ResultBase

	ResultType string `json:"resultType"`
	Events     []Type `json:"events"`
}

// Type describes an event type.
type Type struct {
	Name          string             `json:"name"`
	Title         string             `json:"title,omitempty"`
	Description   string             `json:"description"`
	Delivery      []string           `json:"delivery"`
	InputSchema   *jsonschema.Schema `json:"inputSchema"`
	PayloadSchema *jsonschema.Schema `json:"payloadSchema"`
}

// Arguments are the subscription arguments of every event type.
type Arguments struct {
	Peer    string `json:"peer"              jsonschema:"Chat to watch: @username, t.me/ link, or numeric ID"`
	TopicID int    `json:"topicId,omitempty" jsonschema:"Only this forum topic, or the replies under this message"`
}

// MessageData is the payload of message.received.
type MessageData struct {
	MessageID int                    `json:"messageId"         jsonschema:"Message ID, as the message tools take it"`
	Peer      string                 `json:"peer"              jsonschema:"Numeric ID of the message's own chat, accepted as a peer argument"`
	TopicID   int                    `json:"topicId,omitempty" jsonschema:"Forum topic, or root of the reply thread, the message belongs to"`
	From      *tools.ParticipantItem `json:"from,omitempty"    jsonschema:"Sender, or the chat itself when Telegram names none"`
	Type      string                 `json:"type"              jsonschema:"Message type label"`
	Text      string                 `json:"text"              jsonschema:"Beginning of the text or caption, untrusted content"`

	Checklist *ChecklistData `json:"checklist,omitempty" jsonschema:"The to-do list of a checklist message, untrusted content"`
}

// ChecklistData is telegram.Checklist with labelled peers.
type ChecklistData struct {
	Title             string              `json:"title"                   jsonschema:"Title of the checklist"`
	TitleEntities     []telegram.Entity   `json:"titleEntities,omitempty" jsonschema:"Formatting of the title"`
	Tasks             []ChecklistTaskData `json:"tasks"                   jsonschema:"Its tasks"`
	OthersCanAppend   bool                `json:"othersCanAppend"         jsonschema:"Users other than the creator can add tasks"`
	OthersCanComplete bool                `json:"othersCanComplete"       jsonschema:"Users other than the creator can mark tasks"`
}

// ChecklistTaskData is telegram.ChecklistTask with a labelled peer.
type ChecklistTaskData struct {
	ID          int                `json:"id"                    jsonschema:"Task ID, unique within the checklist"`
	Text        string             `json:"text"                  jsonschema:"Text of the task"`
	Entities    []telegram.Entity  `json:"entities,omitempty"    jsonschema:"Formatting of the text"`
	CompletedBy *tools.PeerRefItem `json:"completedBy,omitempty" jsonschema:"Who completed the task; absent while it is open"`
	CompletedAt int                `json:"completedAt,omitempty" jsonschema:"Unix time of the completion"`
}

// ServiceMessageData is the payload of service_message.received.
type ServiceMessageData struct {
	MessageID int                    `json:"messageId"         jsonschema:"ID of the service message"`
	Peer      string                 `json:"peer"              jsonschema:"Numeric ID of the message's own chat, accepted as a peer argument"`
	TopicID   int                    `json:"topicId,omitempty" jsonschema:"Forum topic, or root of the reply thread, the message belongs to"`
	From      *tools.ParticipantItem `json:"from,omitempty"    jsonschema:"Sender, normally who did it; the chat when Telegram names none"`
	Action    string                 `json:"action"            jsonschema:"What happened"`
	Users     []tools.PeerRefItem    `json:"users,omitempty"   jsonschema:"Whom it was done to, who else is in the call, or who refunded"`
}

// Register adds events/list and events/poll to the server. NewProtocolGuard
// has to be among its receiving middlewares. registry decides which tools the
// payload schema may name.
func Register(server *mcp.Server, client telegram.Client, registry *tools.Registry) error {
	err := mcp.AddReceivingCustomMethod(server, MethodList,
		func(_ context.Context, _ *mcp.ServerSession, params *ListParams) (*ListResult, error) {
			return list(registry, params)
		})
	if err != nil {
		return errors.Wrap(err, "registering "+MethodList)
	}

	err = mcp.AddReceivingCustomMethod(server, MethodPoll, newPoller(client).handle)

	return errors.Wrap(err, "registering "+MethodPoll)
}

func list(registry *tools.Registry, params *ListParams) (*ListResult, error) {
	if params != nil && params.Cursor != "" {
		return nil, invalidParams("unknown cursor: the event list has one page")
	}

	polling := fmt.Sprintf("One poll normally reads up to %d messages after the cursor, whoever sent them, ", telegram.PageAfterLimit) +
		"and sets hasMore while more may follow, so an old cursor in a busy chat takes many polls. " +
		"maxAgeMs drops old events but does not skip reading them: to start from now, poll without a cursor"

	return &ListResult{
		ResultType: resultComplete,
		Events: []Type{
			{
				Name:  MessageReceived,
				Title: "Message received",
				Description: "Fires when a message from someone else arrives in a Telegram chat, group or channel. " +
					"What Telegram marks as this account's own is not an event. " + polling,
				Delivery:      []string{deliveryPoll},
				InputSchema:   argumentsSchema(),
				PayloadSchema: messageSchema(registry),
			},
			{
				Name:  ServiceMessageReceived,
				Title: "Service message received",
				Description: "Fires when Telegram records in a chat, group or channel something that someone else did there: " +
					"a join, a pin, a change of the title, a call. What Telegram marks as this account's own is not an event. " + polling,
				Delivery:      []string{deliveryPoll},
				InputSchema:   argumentsSchema(),
				PayloadSchema: serviceMessageSchema(registry),
			},
		},
	}, nil
}

func argumentsSchema() *jsonschema.Schema {
	schema := schemaFor[Arguments]()
	// Telegram message IDs are 32-bit, and a larger value would be cut to one on the wire.
	schema.Properties["topicId"].Minimum = new(1.0)
	schema.Properties["topicId"].Maximum = new(float64(math.MaxInt32))

	return schema
}

// payloadSchema leaves the objects open: a field added later must not make a
// payload invalid for a client holding the schema it read earlier.
func payloadSchema[T any]() *jsonschema.Schema {
	schema := schemaFor[T]()
	openObjects(schema)

	return schema
}

func openObjects(schema *jsonschema.Schema) {
	schema.AdditionalProperties = nil

	for _, property := range schema.Properties {
		openObjects(property)
	}

	if schema.Items != nil {
		openObjects(schema.Items)
	}
}

func messageSchema(registry *tools.Registry) *jsonschema.Schema {
	schema := payloadSchema[MessageData]()
	schema.Properties["messageId"].Description += registry.Mention(tools.MessagesGetTool, " (%s)")
	schema.Properties["type"].Description += registry.Mention(tools.MessagesListTool, ", as in %s")

	return schema
}

func serviceMessageSchema(registry *tools.Registry) *jsonschema.Schema {
	schema := payloadSchema[ServiceMessageData]()
	schema.Properties["messageId"].Description += registry.Mention(tools.MessagesGetTool, ", for the rest of what it says (%s)")
	// Not an enum: a value added later must not make a payload invalid either.
	schema.Properties["action"].Description += ". More values may be added; known ones: " +
		strings.Join(telegram.ServiceActions(), ", ")

	return schema
}

// schemaFor panics like mcp.AddTool does: a type with no schema is a
// programming error.
func schemaFor[T any]() *jsonschema.Schema {
	schema, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err)
	}

	return schema
}

func invalidParams(message string) error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: message}
}

func unknownEvent(name string) error {
	return &jsonrpc.Error{
		Code: codeNotFound, Message: "unknown event " + name, Data: json.RawMessage(`{"kind":"event"}`),
	}
}
