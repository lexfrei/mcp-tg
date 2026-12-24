package tools

import (
	"context"
	"fmt"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MessagesSendFileParams defines the parameters for the tg_messages_send_file tool.
type MessagesSendFileParams struct {
	Peer         string  `json:"peer"                   jsonschema:"@username, t.me/ link, or numeric ID"`
	Path         string  `json:"path"                   jsonschema:"Local file path to send"`
	Caption      *string `json:"caption,omitempty"      jsonschema:"Optional caption for the file"`
	TopicID      *int    `json:"topicId,omitempty"      jsonschema:"Forum topic ID to send into"`
	ParseMode    string  `json:"parseMode"              jsonschema:"Caption: 'plain' (no formatting) or 'commonmark' (CommonMark subset)"`
	Silent       *bool   `json:"silent,omitempty"       jsonschema:"Send without notification sound"`
	ScheduleDate *int    `json:"scheduleDate,omitempty" jsonschema:"Unix timestamp for scheduled delivery"`
	SendAs       *string `json:"sendAs,omitempty"       jsonschema:"Post as this channel; see tg_chats_get_send_as. Omit for the chat default"`

	// AllowRawMarkdown skips the plain-mode markdown lint.
	AllowRawMarkdown *bool `json:"allowRawMarkdown,omitempty" jsonschema:"Send markdown-looking caption characters literally in plain mode"`
}

// MessagesSendFileResult is the output of the tg_messages_send_file tool.
//
// EntitiesParsed mirrors MessagesSendResult: present even at 0.
type MessagesSendFileResult struct {
	MessageID      int    `json:"messageId"`
	EntitiesParsed int    `json:"entitiesParsed"`
	Output         string `json:"output"`
}

// NewMessagesSendFileHandler creates a handler for the tg_messages_send_file tool.
func NewMessagesSendFileHandler(
	client telegram.Client, fileRoots []string,
) mcp.ToolHandlerFor[MessagesSendFileParams, MessagesSendFileResult] {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		params MessagesSendFileParams,
	) (*mcp.CallToolResult, MessagesSendFileResult, error) {
		if params.Peer == "" {
			return &mcp.CallToolResult{IsError: true}, MessagesSendFileResult{},
				validationErr(ErrPeerRequired)
		}

		if params.Path == "" {
			return &mcp.CallToolResult{IsError: true}, MessagesSendFileResult{},
				validationErr(ErrPathRequired)
		}

		pmErr := validateParseMode(params.ParseMode)
		if pmErr != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesSendFileResult{},
				validationErr(pmErr)
		}

		lintErr := validatePlainText(
			normalizeParseMode(params.ParseMode), deref(params.AllowRawMarkdown), deref(params.Caption))
		if lintErr != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesSendFileResult{},
				validationErr(lintErr)
		}

		msg, err := uploadAndSendFile(ctx, client, req, &params, fileRoots)
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MessagesSendFileResult{}, err
		}

		msgID := 0
		if msg != nil {
			msgID = msg.ID
		}

		return nil, MessagesSendFileResult{
			MessageID:      msgID,
			EntitiesParsed: entityCount(msg),
			Output:         fmt.Sprintf("File sent to %s (message ID: %d)", params.Peer, msgID),
		}, nil
	}
}

func uploadAndSendFile(
	ctx context.Context, client telegram.Client, req *mcp.CallToolRequest,
	params *MessagesSendFileParams, fileRoots []string,
) (*telegram.Message, error) {
	rootErr := validatePathAgainstRoots(fileRoots, params.Path)
	if rootErr != nil {
		return nil, validationErr(rootErr)
	}

	token := req.Params.GetProgressToken()
	notifyProgress(ctx, req.Session, token, 0, 1, "Resolving peer")

	peer, err := client.ResolvePeer(ctx, params.Peer)
	if err != nil {
		return nil, telegramErr("failed to resolve peer", err)
	}

	topicErr := validateTopicID(ctx, client, peer, deref(params.TopicID))
	if topicErr != nil {
		return nil, validationErr(topicErr)
	}

	sendAs, err := resolveSendAs(ctx, client, deref(params.SendAs))
	if err != nil {
		return nil, err
	}

	fwd := newProgressForwarder(req.Session, token, "Uploading file")

	opts := telegram.SendOpts{
		TopicID:      deref(params.TopicID),
		ParseMode:    normalizeParseMode(params.ParseMode),
		Silent:       deref(params.Silent),
		ScheduleDate: deref(params.ScheduleDate),
		SendAs:       sendAs,
		Progress:     fwd.callback(),
	}

	msg, err := client.SendFile(ctx, peer, params.Path, deref(params.Caption), opts)
	if err != nil {
		return nil, sendErr("failed to send file", err, opts.SendAs)
	}

	fwd.done(ctx, "File sent")

	return msg, nil
}

// MessagesSendFileTool returns the MCP tool definition for tg_messages_send_file.
func MessagesSendFileTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_messages_send_file",
		Description: "Send a file to a Telegram chat " +
			"(caption parseMode is required: 'plain' or 'commonmark')",
		InputSchema: inputSchemaWithEnum[MessagesSendFileParams]("parseMode", parseModeEnum()),
		Annotations: writeAnnotations(),
	}
}
