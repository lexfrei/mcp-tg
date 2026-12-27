package tools

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// parseModeEnum locks the parseMode schema property to the telegram
// constants, so the protocol itself rejects any other value before a
// handler runs.
func parseModeEnum() []any {
	return []any{telegram.ParseModePlain, telegram.ParseModeCommonMark, telegram.ParseModeMarkdownV2, telegram.ParseModeHTML}
}

// parseModeHint is in the schema because an MCP client sees no other account of
// the modes. The custom emoji spelling is this parser's own, not CommonMark.
const parseModeHint = ": 'plain' (no formatting), 'commonmark' (CommonMark subset), 'markdownv2' or 'html' " +
	"(as in the Bot API, malformed text is refused). In commonmark a custom emoji is ![\U0001F916](tg://emoji?id=<document id>): " +
	"exactly one emoji between the brackets, never inside a link text"

// textInputSchema is the input schema of a tool that takes parseMode.
func textInputSchema[P any]() *jsonschema.Schema {
	schema := inputSchemaWithEnum[P]("parseMode", parseModeEnum())
	schema.Properties["parseMode"].Description += parseModeHint

	return schema
}

// inputSchemaWithEnum infers the input schema for P exactly as
// mcp.AddTool would, then constrains one property, or the items of a
// list property, to an enum. It panics on a bad property name at
// registration time — the same failure mode mcp.AddTool itself has for
// an invalid schema.
func inputSchemaWithEnum[P any](property string, values []any) *jsonschema.Schema {
	schema, err := jsonschema.For[P](nil)
	if err != nil {
		panic(err)
	}

	prop, ok := schema.Properties[property]
	if !ok {
		panic("inputSchemaWithEnum: no property " + property)
	}

	if prop.Items != nil {
		prop = prop.Items
	}

	prop.Enum = values

	return schema
}

// withDefault sets one property's schema default. It panics on a bad
// property name, like inputSchemaWithEnum.
func withDefault(schema *jsonschema.Schema, property string, value any) *jsonschema.Schema {
	prop, ok := schema.Properties[property]
	if !ok {
		panic("withDefault: no property " + property)
	}

	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}

	prop.Default = raw

	return schema
}

// BoolFieldRegistry mirrors middleware.BoolFieldRegistry without creating a
// dependency on the middleware package. The cmd/mcp-tg entry point passes
// the same map to both packages.
type BoolFieldRegistry = map[string]map[string]struct{}

// AddTool wraps mcp.AddTool, additionally recording the JSON names of every
// bool / *bool field on the In type into registry under the tool's name. The
// registry is later used by the bool-coercion middleware to rewrite
// string-encoded booleans (e.g. "true") into real JSON booleans before the
// SDK validator runs.
//
// A tool the registry's policy rejects is not registered at all. A nil
// registry admits every tool and records nothing.
//
// gate, when non-nil, runs the Telegram login before the handler on any tool
// that needs an account. It is applied here rather than in a middleware
// because only a result returned from the tool dispatch can carry a login
// prompt back to the client.
func AddTool[In, Out any](
	server *mcp.Server,
	registry *Registry,
	gate *LoginGate,
	tool *mcp.Tool,
	handler mcp.ToolHandlerFor[In, Out],
) {
	if registry != nil {
		if !registry.admit(tool) {
			return
		}

		fields := boolJSONFields[In]()
		if len(fields) > 0 {
			registry.BoolFields[tool.Name] = fields
		}

		addDefinitionHints[In](registry, tool)
		handler = hinted(registry, handler)
	}

	if gate != nil && !slices.Contains(OfflineTools(), tool.Name) {
		handler = gated(gate, handler)
	}

	mcp.AddTool(server, tool, handler)
}

// OfflineTools returns the names of the tools that never touch Telegram: they
// work without a login and with a revoked session.
func OfflineTools() []string {
	return []string{ServerVersionToolName, FormattingHelpToolName}
}

// gated runs the login gate ahead of the handler. The zero Out is safe: the
// SDK skips marshalling it when the result carries input requests, and an
// error result never reaches it.
func gated[In, Out any](gate *LoginGate, next mcp.ToolHandlerFor[In, Out]) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, req *mcp.CallToolRequest, input In) (*mcp.CallToolResult, Out, error) {
		var zero Out

		result, err := gate.Admit(ctx, req)
		if err != nil || result != nil {
			return result, zero, err
		}

		return next(ctx, req, input)
	}
}

// boolJSONFields returns the JSON field names of every bool/*bool member of
// the struct type T. Empty map when there are none.
func boolJSONFields[T any]() map[string]struct{} {
	var zero T

	return collectBoolJSONFields(reflect.TypeOf(zero))
}

func collectBoolJSONFields(typ reflect.Type) map[string]struct{} {
	if typ == nil {
		return nil
	}

	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}

	if typ.Kind() != reflect.Struct {
		return nil
	}

	out := make(map[string]struct{})

	for field := range typ.Fields() {
		ft := field.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}

		if ft.Kind() != reflect.Bool {
			continue
		}

		name := jsonFieldName(&field)
		if name != "" {
			out[name] = struct{}{}
		}
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

func jsonFieldName(field *reflect.StructField) string {
	tag, ok := field.Tag.Lookup("json")
	if !ok {
		return field.Name
	}

	if comma := strings.IndexByte(tag, ','); comma >= 0 {
		tag = tag[:comma]
	}

	if tag == "-" || tag == "" {
		return ""
	}

	return tag
}
