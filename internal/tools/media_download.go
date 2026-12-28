package tools

import (
	"context"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MediaDownloadParams defines the parameters for the tg_media_download tool.
type MediaDownloadParams struct {
	Peer      string  `json:"peer"                jsonschema:"@username, t.me/ link, or numeric ID"`
	MessageID int     `json:"messageId"           jsonschema:"Message ID containing the media"`
	OutputDir *string `json:"outputDir,omitempty" jsonschema:"Directory to save the downloaded file"`
}

// MediaDownloadResult is the output of the tg_media_download tool.
type MediaDownloadResult struct {
	FilePath string `json:"filePath"`
	Output   string `json:"output"`
}

// NewMediaDownloadHandler creates a handler for the tg_media_download tool.
func NewMediaDownloadHandler(
	client telegram.Client, defaultDownloadDir string, fileRoots []string,
) mcp.ToolHandlerFor[MediaDownloadParams, MediaDownloadResult] {
	return func(
		ctx context.Context,
		req *mcp.CallToolRequest,
		params MediaDownloadParams,
	) (*mcp.CallToolResult, MediaDownloadResult, error) {
		if params.Peer == "" {
			return &mcp.CallToolResult{IsError: true}, MediaDownloadResult{},
				validationErr(ErrPeerRequired)
		}

		if params.MessageID == 0 {
			return &mcp.CallToolResult{IsError: true}, MediaDownloadResult{},
				validationErr(ErrMessageIDRequired)
		}

		outDir := deref(params.OutputDir)
		if outDir == "" {
			outDir = defaultDownloadDir
		}

		rootErr := validatePathAgainstRoots(fileRoots, outDir)
		if rootErr != nil {
			return &mcp.CallToolResult{IsError: true}, MediaDownloadResult{},
				validationErr(rootErr)
		}

		fwd := newProgressForwarder(req.Session, req.Params.GetProgressToken(), "Downloading file")

		filePath, err := downloadMedia(ctx, client, params, outDir, telegram.DownloadOpts{Progress: fwd.callback()})
		if err != nil {
			return &mcp.CallToolResult{IsError: true}, MediaDownloadResult{}, err
		}

		fwd.done(ctx, "Download complete")

		return nil, MediaDownloadResult{
			FilePath: filePath,
			Output:   "Downloaded media to " + filePath,
		}, nil
	}
}

func downloadMedia(
	ctx context.Context, client telegram.Client, params MediaDownloadParams, outDir string,
	opts telegram.DownloadOpts,
) (string, error) {
	peer, err := client.ResolvePeer(ctx, params.Peer)
	if err != nil {
		return "", telegramErr("failed to resolve peer", err)
	}

	filePath, err := client.DownloadMedia(ctx, peer, params.MessageID, outDir, opts)
	if err != nil {
		return "", telegramErr("failed to download media", err)
	}

	return filePath, nil
}

// MediaDownloadTool returns the MCP tool definition for tg_media_download.
func MediaDownloadTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "tg_media_download",
		Description: "Download media from a Telegram message to a local file; " +
			"a chat-photo change or a profile-photo suggestion downloads its photo",
		Annotations: readOnlyAnnotations(),
	}
}
