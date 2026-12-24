package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

// customEmojiID does not survive a float64, so a JSON number would
// corrupt it in a client that parses numbers as one.
const customEmojiID = 5181593617004757506

func TestStickersGetSet_ListsEntriesWithStringIDs(t *testing.T) {
	mock := &mockClient{setFull: &telegram.StickerSetFull{
		StickerSet: telegram.StickerSet{Title: "Mascot", Name: "mascot"},
		Stickers: []telegram.Sticker{
			{FileID: customEmojiID, Emoji: "🤖", Free: new(true)},
			{FileID: 2, Emoji: "👍", Free: new(false)},
			{FileID: 3, Emoji: "🔥"},
		},
	}}

	_, result, err := NewStickersGetSetHandler(mock)(context.Background(), nil, StickersGetSetParams{Name: "mascot"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	raw, err := json.Marshal(result.Stickers)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	want := `[{"id":"5181593617004757506","emoji":"🤖","free":true},` +
		`{"id":"2","emoji":"👍","free":false},{"id":"3","emoji":"🔥"}]`

	if string(raw) != want {
		t.Errorf("stickers = %s, want %s", raw, want)
	}

	if !strings.Contains(result.Output, "fileID:5181593617004757506 (emoji: 🤖, free)\n") ||
		!strings.Contains(result.Output, "fileID:2 (emoji: 👍)\n") {
		t.Errorf("output = %q, want the free entry marked and the other not", result.Output)
	}
}

func TestExplainMTProtoCode_PremiumAccountRequired(t *testing.T) {
	got := explainMTProtoCode("rpc error code 403: PREMIUM_ACCOUNT_REQUIRED")
	if !strings.Contains(got, "Telegram Premium") {
		t.Errorf("explanation = %q, want it to name Telegram Premium", got)
	}
}

func TestStickersSearch_PassesTheType(t *testing.T) {
	for typ, want := range map[string]telegram.StickerKind{
		"":             telegram.StickerKindSticker,
		"stickers":     telegram.StickerKindSticker,
		"custom_emoji": telegram.StickerKindCustomEmoji,
	} {
		mock := &mockClient{}

		_, _, err := NewStickersSearchHandler(mock)(context.Background(), nil, StickersSearchParams{Query: "robot", Type: typ})
		if err != nil {
			t.Fatalf("type %q: %v", typ, err)
		}

		if mock.lastStickerKind != want {
			t.Errorf("type %q searched %q, want %q", typ, mock.lastStickerKind, want)
		}
	}
}

func TestStickersSearch_RejectsAnUnknownType(t *testing.T) {
	_, _, err := NewStickersSearchHandler(&mockClient{})(context.Background(), nil,
		StickersSearchParams{Query: "robot", Type: "masks"})
	if !errors.Is(err, ErrInvalidStickerType) || !errors.Is(err, ErrValidation) {
		t.Errorf("error = %v, want ErrInvalidStickerType", err)
	}
}

func TestStickersListSets_PassesTypeAndSource(t *testing.T) {
	for name, tc := range map[string]struct {
		params   StickersListSetsParams
		kind     telegram.StickerKind
		featured bool
	}{
		"defaults": {StickersListSetsParams{}, telegram.StickerKindSticker, false},
		"featured emoji": {
			StickersListSetsParams{Type: "custom_emoji", Source: "featured"}, telegram.StickerKindCustomEmoji, true,
		},
		"installed": {StickersListSetsParams{Source: "installed"}, telegram.StickerKindSticker, false},
	} {
		mock := &mockClient{sets: []telegram.StickerSet{{ID: 9, Title: "Mascot", Name: "mascot", Count: 5}}}

		_, result, err := NewStickersListSetsHandler(mock)(context.Background(), nil, tc.params)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if mock.lastStickerKind != tc.kind || mock.lastStickerFeatured != tc.featured {
			t.Errorf("%s: listed %q, featured %v", name, mock.lastStickerKind, mock.lastStickerFeatured)
		}

		if result.Count != 1 || result.Sets[0] != (StickerSetItem{Name: "mascot", Title: "Mascot", Count: 5}) ||
			result.Output != "[mascot] Mascot (5 stickers)\n" {
			t.Errorf("%s: result = %+v", name, result)
		}
	}
}

func TestStickersListSets_RejectsUnknownValues(t *testing.T) {
	for want, params := range map[error]StickersListSetsParams{
		ErrInvalidStickerType:   {Type: "masks"},
		ErrInvalidStickerSource: {Source: "archived"},
	} {
		_, _, err := NewStickersListSetsHandler(&mockClient{})(context.Background(), nil, params)
		if !errors.Is(err, want) || !errors.Is(err, ErrValidation) {
			t.Errorf("params %+v: error = %v, want %v", params, err, want)
		}
	}
}
