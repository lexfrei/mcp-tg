package tools

import (
	"context"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

func TestDraftsSetHandler_ParseModeContract(t *testing.T) {
	allow := true

	for name, tc := range map[string]struct {
		params DraftsSetParams
		want   error
	}{
		"omitted":            {DraftsSetParams{Text: "hi"}, ErrParseModeRequired},
		"retired alias":      {DraftsSetParams{Text: "hi", ParseMode: "markdown"}, ErrMarkdownAliasRemoved},
		"unknown":            {DraftsSetParams{Text: "hi", ParseMode: testBadParseMode}, ErrUnknownParseMode},
		"plain lint":         {DraftsSetParams{Text: "a **b** c", ParseMode: "plain"}, ErrPlainLooksLikeMarkdown},
		"override elsewhere": {DraftsSetParams{Text: "hi", ParseMode: "commonmark", AllowRawMarkdown: &allow}, ErrAllowRawMarkdownWithoutPlain},
	} {
		t.Run(name, func(t *testing.T) {
			tc.params.Peer = "@chat"

			result, _, err := NewDraftsSetHandler(&mockClient{})(context.Background(), nil, tc.params)
			if !errors.Is(err, tc.want) || !errors.Is(err, ErrValidation) {
				t.Errorf("err = %v, want a validation error wrapping %v", err, tc.want)
			}

			if result == nil || !result.IsError {
				t.Error("result must be marked IsError")
			}
		})
	}
}

func TestDraftsSetHandler_PassesTheNormalizedMode(t *testing.T) {
	allow := true

	for name, tc := range map[string]struct {
		params DraftsSetParams
		want   string
	}{
		"commonmark":         {DraftsSetParams{Text: "a **b** c", ParseMode: "CommonMark"}, telegram.ParseModeCommonMark},
		"html":               {DraftsSetParams{Text: "a <b>b</b> c", ParseMode: "HTML"}, telegram.ParseModeHTML},
		"markdownv2":         {DraftsSetParams{Text: "a *b* c", ParseMode: "MarkdownV2"}, telegram.ParseModeMarkdownV2},
		"plain":              {DraftsSetParams{Text: "a b c", ParseMode: "plain"}, telegram.ParseModePlain},
		"plain with markers": {DraftsSetParams{Text: "a **b** c", ParseMode: "plain", AllowRawMarkdown: &allow}, telegram.ParseModePlain},
	} {
		t.Run(name, func(t *testing.T) {
			mock := &mockClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 1}}
			tc.params.Peer = "@chat"

			_, _, err := NewDraftsSetHandler(mock)(context.Background(), nil, tc.params)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if mock.lastParseMode != tc.want {
				t.Errorf("parse mode = %q, want %q", mock.lastParseMode, tc.want)
			}
		})
	}
}

func TestDraftsSetHandler_EmptyDraftIsAValidationError(t *testing.T) {
	mock := &mockClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 1}, err: telegram.ErrEmptyDraft}

	_, _, err := NewDraftsSetHandler(mock)(context.Background(), nil, DraftsSetParams{
		Peer: "@chat", Text: ">", ParseMode: "commonmark",
	})
	if !errors.Is(err, ErrValidation) || errors.Is(err, ErrTelegram) {
		t.Errorf("err = %v, want a validation error: no request was sent", err)
	}
}
