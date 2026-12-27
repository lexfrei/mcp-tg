package tools

import (
	"context"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// FormattingHelpToolName is the MCP tool name.
const FormattingHelpToolName = "tg_formatting_help"

// FormattingHelpParams defines the parameters for the tg_formatting_help tool.
type FormattingHelpParams struct {
	Mode string `json:"mode,omitempty" jsonschema:"The parseMode to explain; without it, an overview of all of them"`
}

// NewFormattingHelpHandler creates a handler for the tg_formatting_help tool.
//
// It returns the text as content and no structured result: that one is JSON,
// where every backslash of the escaping rules would show doubled.
func NewFormattingHelpHandler() mcp.ToolHandlerFor[FormattingHelpParams, any] {
	return func(
		_ context.Context, _ *mcp.CallToolRequest, params FormattingHelpParams,
	) (*mcp.CallToolResult, any, error) {
		mode := normalizeParseMode(params.Mode)

		if mode != "" {
			err := validateParseMode(mode)
			if err != nil {
				return &mcp.CallToolResult{IsError: true}, nil, validationErr(err)
			}
		}

		text, err := telegram.FormattingHelp(mode)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, nil, errors.Wrap(err, "formatting help")
		}

		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
	}
}

// FormattingHelpTool returns the MCP tool definition for tg_formatting_help.
func FormattingHelpTool() *mcp.Tool {
	return &mcp.Tool{
		Name: FormattingHelpToolName,
		Description: "Get the rules, as text, for formatting in the tools that take parseMode: every mark with an example, " +
			"what to escape, what is refused and the known limitations; without mode, which mode to choose",
		InputSchema: inputSchemaWithEnum[FormattingHelpParams]("mode", parseModeEnum()),
		Annotations: readOnlyAnnotations(),
	}
}
