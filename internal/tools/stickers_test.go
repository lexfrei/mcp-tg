package tools

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/gotd/td/tgerr"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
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

func TestCustomEmojiSearch_ReturnsStringIDsAndTheNextOffset(t *testing.T) {
	mock := &mockClient{emojiPage: telegram.CustomEmojiPage{
		Emoji:      []telegram.Sticker{{FileID: customEmojiID, Emoji: "🤖", Free: new(true)}},
		NextOffset: 40,
	}}

	_, result, err := NewCustomEmojiSearchHandler(mock)(context.Background(), nil,
		CustomEmojiSearchParams{Query: " robot ", Emoji: "🤖", Limit: new(20), Offset: new(20)})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := telegram.CustomEmojiSearch{Query: "robot", Emoji: "🤖", Limit: 20, Offset: 20}
	if mock.lastEmojiSearch != want {
		t.Errorf("search = %+v, want %+v", mock.lastEmojiSearch, want)
	}

	if result.Count != 1 || result.CustomEmoji[0].ID != "5181593617004757506" || result.NextOffset != 40 {
		t.Errorf("result = %+v", result)
	}

	if !strings.Contains(result.Output, "fileID:5181593617004757506 (emoji: 🤖, free)") {
		t.Errorf("output = %q", result.Output)
	}
}

func TestCustomEmojiSearch_ValidatesBeforeTheRequest(t *testing.T) {
	for name, tc := range map[string]struct {
		params CustomEmojiSearchParams
		want   error
	}{
		"nothing to search for": {CustomEmojiSearchParams{Query: " "}, ErrQueryOrEmojiRequired},
		"negative limit":        {CustomEmojiSearchParams{Query: "x", Limit: new(-1)}, ErrNegativeLimit},
		"limit over the page":   {CustomEmojiSearchParams{Query: "x", Limit: new(101)}, ErrCustomEmojiLimit},
		"negative offset":       {CustomEmojiSearchParams{Query: "x", Offset: new(-1)}, ErrNegativeOffset},
	} {
		mock := &mockClient{}

		_, _, err := NewCustomEmojiSearchHandler(mock)(context.Background(), nil, tc.params)
		if !errors.Is(err, tc.want) || !errors.Is(err, ErrValidation) {
			t.Errorf("%s: error = %v, want %v", name, err, tc.want)
		}

		if mock.lastEmojiSearch != (telegram.CustomEmojiSearch{}) {
			t.Errorf("%s: the search was sent", name)
		}
	}
}

func TestStickerSchemas_OptionalEnums(t *testing.T) {
	kinds := []any{"stickers", "custom_emoji"}

	for _, tc := range []struct {
		tool     *mcp.Tool
		property string
		want     []any
	}{
		{StickersSearchTool(), "type", kinds},
		{StickersListSetsTool(), "type", kinds},
		{StickersListSetsTool(), "source", []any{"installed", "featured"}},
	} {
		schema, ok := tc.tool.InputSchema.(*jsonschema.Schema)
		if !ok {
			t.Errorf("%s: InputSchema is %T, want *jsonschema.Schema", tc.tool.Name, tc.tool.InputSchema)

			continue
		}

		prop := schema.Properties[tc.property]
		if prop == nil || !slices.Equal(prop.Enum, tc.want) {
			t.Errorf("%s: %s = %+v, want enum %v", tc.tool.Name, tc.property, prop, tc.want)
		}

		if slices.Contains(schema.Required, tc.property) {
			t.Errorf("%s: %s must not be required", tc.tool.Name, tc.property)
		}
	}
}

func TestCustomEmojiSearch_AcceptsAFullPage(t *testing.T) {
	mock := &mockClient{}

	_, _, err := NewCustomEmojiSearchHandler(mock)(context.Background(), nil,
		CustomEmojiSearchParams{Query: "x", Limit: new(100)})
	if err != nil {
		t.Fatalf("limit 100: %v", err)
	}

	if mock.lastEmojiSearch.Limit != 100 {
		t.Errorf("limit = %d, want 100", mock.lastEmojiSearch.Limit)
	}
}

func TestCustomEmojiGet_ReportsWhatWasNotFound(t *testing.T) {
	mock := &mockClient{customEmoji: []telegram.Sticker{
		{FileID: customEmojiID, Emoji: "🤖", Free: new(false), PackName: "mascot"},
	}}

	_, result, err := NewCustomEmojiGetHandler(mock)(context.Background(), nil,
		CustomEmojiGetParams{IDs: []string{"5181593617004757506", "7", "7"}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !slices.Equal(mock.lastEmojiIDs, []int64{customEmojiID, 7}) {
		t.Errorf("looked up %v, want each id once", mock.lastEmojiIDs)
	}

	if result.Count != 1 || result.CustomEmoji[0].ID != "5181593617004757506" || result.CustomEmoji[0].PackName != "mascot" {
		t.Errorf("custom emoji = %+v", result.CustomEmoji)
	}

	if !slices.Equal(result.NotFound, []string{"7"}) {
		t.Errorf("not found = %v, want [7]", result.NotFound)
	}

	if want := "  fileID:5181593617004757506 (emoji: 🤖, pack: mascot)\nNot found: 7\n"; result.Output != want {
		t.Errorf("output = %q, want %q", result.Output, want)
	}
}

func TestCustomEmojiGet_ValidatesBeforeTheRequest(t *testing.T) {
	for name, tc := range map[string]struct {
		ids  []string
		want error
	}{
		"no ids":       {nil, ErrCustomEmojiIDsRequired},
		"too many ids": {slices.Repeat([]string{"1"}, 201), ErrTooManyCustomEmojiIDs},
		"not a number": {[]string{"1", "robot"}, ErrInvalidCustomEmojiID},
		"zero":         {[]string{"0"}, ErrInvalidCustomEmojiID},
		"negative":     {[]string{"-1"}, ErrInvalidCustomEmojiID},
	} {
		mock := &mockClient{}

		_, _, err := NewCustomEmojiGetHandler(mock)(context.Background(), nil, CustomEmojiGetParams{IDs: tc.ids})
		if !errors.Is(err, tc.want) || !errors.Is(err, ErrValidation) {
			t.Errorf("%s: error = %v, want %v", name, err, tc.want)
		}

		if mock.lastEmojiIDs != nil {
			t.Errorf("%s: the lookup was sent", name)
		}
	}
}

func TestCustomEmojiGet_AcceptsAFullRequest(t *testing.T) {
	mock := &mockClient{}
	ids := make([]string, 200)

	for idx := range ids {
		ids[idx] = strconv.Itoa(idx + 1)
	}

	_, _, err := NewCustomEmojiGetHandler(mock)(context.Background(), nil, CustomEmojiGetParams{IDs: ids})
	if err != nil || len(mock.lastEmojiIDs) != 200 {
		t.Errorf("looked up %d ids, error = %v, want 200 and none", len(mock.lastEmojiIDs), err)
	}
}

func TestCustomEmoji_ReportsATelegramFailure(t *testing.T) {
	mock := &mockClient{err: tgerr.New(420, "FLOOD_WAIT_30")}

	call, page, err := NewCustomEmojiSearchHandler(mock)(context.Background(), nil, CustomEmojiSearchParams{Query: "robot"})
	if !errors.Is(err, ErrFloodWait) || call == nil || !call.IsError || !reflect.DeepEqual(page, CustomEmojiSearchResult{}) {
		t.Errorf("search: result = %+v, error = %v, want ErrFloodWait and no result", page, err)
	}

	call, found, err := NewCustomEmojiGetHandler(mock)(context.Background(), nil, CustomEmojiGetParams{IDs: []string{"7"}})
	if !errors.Is(err, ErrFloodWait) || call == nil || !call.IsError || !reflect.DeepEqual(found, CustomEmojiGetResult{}) {
		t.Errorf("lookup: result = %+v, error = %v, want ErrFloodWait and no result", found, err)
	}
}
