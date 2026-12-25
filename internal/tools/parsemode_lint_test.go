package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

func TestMessagesSendHandler_PlainLintCatchesMarkdown(t *testing.T) {
	handler := NewMessagesSendHandler(&mockClient{})

	result, _, err := handler(context.Background(), nil, MessagesSendParams{
		Peer: "@chat", Text: "this is **bold** move", ParseMode: "plain",
	})
	if !errors.Is(err, ErrPlainLooksLikeMarkdown) {
		t.Errorf("err = %v, want ErrPlainLooksLikeMarkdown", err)
	}

	if result == nil || !result.IsError {
		t.Error("result must be marked IsError")
	}
}

func TestMessagesSendHandler_AllowRawMarkdownOverridesLint(t *testing.T) {
	allow := true
	mock := &mockClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 1}}
	handler := NewMessagesSendHandler(mock)

	_, _, err := handler(context.Background(), nil, MessagesSendParams{
		Peer: "@chat", Text: "literal `backticks` on purpose", ParseMode: "plain",
		AllowRawMarkdown: &allow,
	})
	if err != nil {
		t.Fatalf("allowRawMarkdown must bypass the lint, got: %v", err)
	}
}

func TestMessagesSendHandler_CommonmarkSkipsLint(t *testing.T) {
	mock := &mockClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 1}}
	handler := NewMessagesSendHandler(mock)

	_, _, err := handler(context.Background(), nil, MessagesSendParams{
		Peer: "@chat", Text: "real **bold** here", ParseMode: "commonmark",
	})
	if err != nil {
		t.Fatalf("commonmark text must not be linted, got: %v", err)
	}
}

func TestMessagesEditHandler_PlainLintCatchesMarkdown(t *testing.T) {
	handler := NewMessagesEditHandler(&mockClient{})

	msgID := 5
	_, _, err := handler(context.Background(), nil, MessagesEditParams{
		Peer: "@chat", MessageID: msgID, Text: "see [docs](https://example.com)", ParseMode: "plain",
	})
	if !errors.Is(err, ErrPlainLooksLikeMarkdown) {
		t.Errorf("err = %v, want ErrPlainLooksLikeMarkdown", err)
	}
}

func TestMessagesSendFileHandler_PlainLintOnCaption(t *testing.T) {
	caption := "run ```go build``` first"
	handler := NewMessagesSendFileHandler(&mockClient{}, nil)

	_, _, err := handler(context.Background(), emptyToolRequest(), MessagesSendFileParams{
		Peer: "@chat", Path: "/tmp/f", Caption: &caption, ParseMode: "plain",
	})
	if !errors.Is(err, ErrPlainLooksLikeMarkdown) {
		t.Errorf("err = %v, want ErrPlainLooksLikeMarkdown", err)
	}
}

func TestMediaSendAlbumHandler_PlainLintOnCaption(t *testing.T) {
	caption := "the ||spoiler|| inside"
	handler := NewMediaSendAlbumHandler(&mockClient{}, nil)

	_, _, err := handler(context.Background(), emptyToolRequest(), MediaSendAlbumParams{
		Peer: "@chat", Paths: []string{"/tmp/a"}, Caption: &caption, ParseMode: "plain",
	})
	if !errors.Is(err, ErrPlainLooksLikeMarkdown) {
		t.Errorf("err = %v, want ErrPlainLooksLikeMarkdown", err)
	}
}

func TestMediaSendAlbumHandler_EmptyCaptionSkipsLint(t *testing.T) {
	// No caption means nothing to lint — plain mode must not error on
	// the empty string.
	mock := &mockClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 1}}
	handler := NewMediaSendAlbumHandler(mock, nil)

	_, _, err := handler(context.Background(), emptyToolRequest(), MediaSendAlbumParams{
		Peer: "@chat", Paths: []string{"/tmp/a", "/tmp/b"}, ParseMode: "plain",
	})
	if errors.Is(err, ErrPlainLooksLikeMarkdown) {
		t.Errorf("empty caption must not trip the lint, got: %v", err)
	}
}

// TestValidateTextMarkup_Matrix covers the (mode x allowRaw x text) grid
// at the single point where the rule lives, instead of relying on the
// per-tool handler tests to cover it by accident.
func TestValidateTextMarkup_Matrix(t *testing.T) {
	cases := []struct {
		name     string
		mode     string
		allowRaw bool
		text     string
		want     error
	}{
		{"plain markdown rejected", telegram.ParseModePlain, false, "a **b** c", ErrPlainLooksLikeMarkdown},
		{"plain prose passes", telegram.ParseModePlain, false, "a plain sentence", nil},
		{"plain empty passes", telegram.ParseModePlain, false, "", nil},
		{"plain override passes", telegram.ParseModePlain, true, "a **b** c", nil},
		{"commonmark markdown passes", telegram.ParseModeCommonMark, false, "a **b** c", nil},
		{
			"commonmark override rejected",
			telegram.ParseModeCommonMark, true, "a **b** c",
			ErrAllowRawMarkdownWithoutPlain,
		},
	}

	for _, tc := range cases {
		got := validateTextMarkup(tc.mode, tc.allowRaw, tc.text)
		if !errors.Is(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Text the parser cannot turn into what the caller wrote is refused before
// any request, in each of the text tools.
func TestTextTools_CommonmarkRefusesBeforeAnyRequest(t *testing.T) {
	for name, tc := range map[string]struct {
		text string
		want error
	}{
		"custom emoji with a bad id": {"done ![\U0001F916](tg://emoji?id=not-a-number)", telegram.ErrCustomEmojiID},
		"source over the cap":        {strings.Repeat("a", telegram.MaxMarkdownSource+1), telegram.ErrMarkdownTooLong},
	} {
		t.Run(name, func(t *testing.T) {
			assertTextToolsRefuse(t, tc.text, tc.want)
		})
	}
}

func assertTextToolsRefuse(t *testing.T, bad string, want error) {
	t.Helper()

	ctx := context.Background()

	_, _, sendErr := NewMessagesSendHandler(&mockClient{})(ctx, nil, MessagesSendParams{
		Peer: "@chat", Text: bad, ParseMode: "commonmark",
	})
	_, _, editErr := NewMessagesEditHandler(&mockClient{})(ctx, nil, MessagesEditParams{
		Peer: "@chat", MessageID: 5, Text: bad, ParseMode: "commonmark",
	})
	_, _, fileErr := NewMessagesSendFileHandler(&mockClient{}, nil)(ctx, emptyToolRequest(), MessagesSendFileParams{
		Peer: "@chat", Path: "/tmp/f", Caption: &bad, ParseMode: "commonmark",
	})
	_, _, albumErr := NewMediaSendAlbumHandler(&mockClient{}, nil)(ctx, emptyToolRequest(), MediaSendAlbumParams{
		Peer: "@chat", Paths: []string{"/tmp/a"}, Caption: &bad, ParseMode: "commonmark",
	})
	_, _, draftErr := NewDraftsSetHandler(&mockClient{})(ctx, nil, DraftsSetParams{
		Peer: "@chat", Text: bad, ParseMode: "commonmark",
	})

	for tool, err := range map[string]error{
		"tg_drafts_set": draftErr, "tg_messages_send": sendErr, "tg_messages_edit": editErr,
		"tg_messages_send_file": fileErr, "tg_media_send_album": albumErr,
	} {
		if !errors.Is(err, want) {
			t.Errorf("%s: err = %v, want %v", tool, err, want)
		}

		if !errors.Is(err, ErrValidation) {
			t.Errorf("%s: err = %v is not marked as a validation error", tool, err)
		}
	}
}

// A placeholder that is a description rather than an emoji would be sent
// as that word alone: Telegram drops the custom emoji without an error.
func TestMessagesSendHandler_CommonmarkRejectsAWordAsCustomEmojiPlaceholder(t *testing.T) {
	_, _, err := NewMessagesSendHandler(&mockClient{})(context.Background(), nil, MessagesSendParams{
		Peer: "@chat", Text: "done ![robot](tg://emoji?id=5384247740446315685)", ParseMode: "commonmark",
	})
	if !errors.Is(err, telegram.ErrCustomEmojiPlaceholder) || !errors.Is(err, ErrValidation) {
		t.Errorf("err = %v, want a validation error wrapping ErrCustomEmojiPlaceholder", err)
	}
}

func TestMessagesSendHandler_CommonmarkAcceptsACustomEmoji(t *testing.T) {
	mock := &mockClient{peer: telegram.InputPeer{Type: telegram.PeerUser, ID: 1}}

	_, _, err := NewMessagesSendHandler(mock)(context.Background(), nil, MessagesSendParams{
		Peer: "@chat", Text: "done ![\U0001F916](tg://emoji?id=5384247740446315685)", ParseMode: "commonmark",
	})
	if err != nil {
		t.Fatalf("a well-formed custom emoji must pass, got: %v", err)
	}
}

func TestMessagesSendHandler_PlainLintCatchesACustomEmoji(t *testing.T) {
	_, _, err := NewMessagesSendHandler(&mockClient{})(context.Background(), nil, MessagesSendParams{
		Peer: "@chat", Text: "done![\U0001F916](tg://emoji?id=5384247740446315685)", ParseMode: "plain",
	})
	if !errors.Is(err, ErrPlainLooksLikeMarkdown) {
		t.Errorf("err = %v, want ErrPlainLooksLikeMarkdown", err)
	}
}
