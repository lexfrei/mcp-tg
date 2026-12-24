package telegram

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestSearchStickerSets_AsksTheMethodOfTheKind(t *testing.T) {
	for kind, wantEmoji := range map[StickerKind]bool{StickerKindSticker: false, StickerKindCustomEmoji: true} {
		var (
			emoji bool
			query string
		)

		invoker := &scriptedInvoker{reply: func(_ int, input bin.Encoder) (bin.Encoder, error) {
			switch req := input.(type) {
			case *tg.MessagesSearchStickerSetsRequest:
				query = req.Q
			case *tg.MessagesSearchEmojiStickerSetsRequest:
				emoji, query = true, req.Q
			default:
				return nil, errUnexpectedRequest
			}

			return &tg.MessagesFoundStickerSets{Sets: []tg.StickerSetCoveredClass{
				&tg.StickerSetFullCovered{Set: tg.StickerSet{ID: 1, Title: "Mascot", ShortName: "mascot", Count: 5}},
			}}, nil
		}}

		sets, err := newWrapperWithInvoker(invoker).SearchStickerSets(t.Context(), kind, "robot")
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}

		if emoji != wantEmoji || query != "robot" {
			t.Errorf("%s: emoji method = %v, query = %q", kind, emoji, query)
		}

		if !slices.Equal(sets, []StickerSet{{ID: 1, Title: "Mascot", Name: "mascot", Count: 5}}) {
			t.Errorf("%s: sets = %+v", kind, sets)
		}
	}
}

func TestListStickerSets_AsksTheMethodOfTheKindAndSource(t *testing.T) {
	set := tg.StickerSet{ID: 1, Title: "Mascot", ShortName: "mascot", Count: 5}
	installed := &tg.MessagesAllStickers{Sets: []tg.StickerSet{set}}
	featured := &tg.MessagesFeaturedStickers{Sets: []tg.StickerSetCoveredClass{&tg.StickerSetFullCovered{Set: set}}}

	for name, tc := range map[string]struct {
		kind     StickerKind
		featured bool
		want     bin.Encoder
		reply    bin.Encoder
	}{
		"installed stickers": {StickerKindSticker, false, &tg.MessagesGetAllStickersRequest{}, installed},
		"installed emoji":    {StickerKindCustomEmoji, false, &tg.MessagesGetEmojiStickersRequest{}, installed},
		"featured stickers":  {StickerKindSticker, true, &tg.MessagesGetFeaturedStickersRequest{}, featured},
		"featured emoji":     {StickerKindCustomEmoji, true, &tg.MessagesGetFeaturedEmojiStickersRequest{}, featured},
	} {
		var sent bin.Encoder

		invoker := &scriptedInvoker{reply: func(_ int, input bin.Encoder) (bin.Encoder, error) {
			sent = input

			return tc.reply, nil
		}}

		sets, err := newWrapperWithInvoker(invoker).ListStickerSets(t.Context(), tc.kind, tc.featured)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		if !reflect.DeepEqual(sent, tc.want) {
			t.Errorf("%s: sent %T, want %T", name, sent, tc.want)
		}

		if !slices.Equal(sets, []StickerSet{{ID: 1, Title: "Mascot", Name: "mascot", Count: 5}}) {
			t.Errorf("%s: sets = %+v", name, sets)
		}
	}
}

// An empty list would tell the caller the account has no packs.
func TestListStickerSets_RefusesAReplyWithoutSets(t *testing.T) {
	for _, tc := range []struct {
		featured bool
		reply    bin.Encoder
	}{
		{false, &tg.MessagesAllStickersNotModified{}},
		{true, &tg.MessagesFeaturedStickersNotModified{}},
	} {
		invoker := &scriptedInvoker{reply: func(int, bin.Encoder) (bin.Encoder, error) { return tc.reply, nil }}

		sets, err := newWrapperWithInvoker(invoker).ListStickerSets(t.Context(), StickerKindCustomEmoji, tc.featured)
		if err == nil {
			t.Errorf("%T: sets = %v, want an error", tc.reply, sets)
		}
	}
}

func TestSearchCustomEmoji_SendsTheSearchAndReturnsTheCursor(t *testing.T) {
	var sent *tg.MessagesSearchStickersRequest

	invoker := &scriptedInvoker{reply: func(_ int, input bin.Encoder) (bin.Encoder, error) {
		req, ok := input.(*tg.MessagesSearchStickersRequest)
		if !ok {
			return nil, errUnexpectedRequest
		}

		sent = req
		reply := &tg.MessagesFoundStickers{Stickers: []tg.DocumentClass{
			&tg.Document{ID: stickerDocID, Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeCustomEmoji{Alt: "🤖", Free: true, Stickerset: &tg.InputStickerSetEmpty{}},
			}},
		}}
		reply.SetNextOffset(40)

		return reply, nil
	}}

	page, err := newWrapperWithInvoker(invoker).SearchCustomEmoji(t.Context(),
		CustomEmojiSearch{Query: "robot", Emoji: "🤖 👾", Limit: 20, Offset: 20})
	if err != nil {
		t.Fatalf("SearchCustomEmoji: %v", err)
	}

	if !sent.Emojis || sent.Q != "robot" || sent.Emoticon != "🤖 👾" || sent.Limit != 20 || sent.Offset != 20 {
		t.Errorf("request = %+v", sent)
	}

	if len(page.Emoji) != 1 || page.Emoji[0].FileID != stickerDocID || page.Emoji[0].Emoji != "🤖" ||
		page.Emoji[0].Free == nil || !*page.Emoji[0].Free {
		t.Errorf("emoji = %+v", page.Emoji)
	}

	if page.NextOffset != 40 {
		t.Errorf("next offset = %d, want 40", page.NextOffset)
	}
}

func TestSearchCustomEmoji_AsksForAFullPageByDefault(t *testing.T) {
	limit := 0

	invoker := &scriptedInvoker{reply: func(_ int, input bin.Encoder) (bin.Encoder, error) {
		req, ok := input.(*tg.MessagesSearchStickersRequest)
		if !ok {
			return nil, errUnexpectedRequest
		}

		limit = req.Limit

		return &tg.MessagesFoundStickers{}, nil
	}}

	page, err := newWrapperWithInvoker(invoker).SearchCustomEmoji(t.Context(), CustomEmojiSearch{Query: "robot"})
	if err != nil {
		t.Fatalf("SearchCustomEmoji: %v", err)
	}

	if limit != MaxCustomEmojiSearch || page.NextOffset != 0 {
		t.Errorf("limit = %d, next offset = %d, want %d and 0", limit, page.NextOffset, MaxCustomEmojiSearch)
	}
}

func TestSearchCustomEmoji_RefusesAReplyWithoutEmoji(t *testing.T) {
	invoker := &scriptedInvoker{reply: func(int, bin.Encoder) (bin.Encoder, error) {
		return &tg.MessagesFoundStickersNotModified{}, nil
	}}

	page, err := newWrapperWithInvoker(invoker).SearchCustomEmoji(t.Context(), CustomEmojiSearch{Query: "robot"})
	if err == nil {
		t.Errorf("page = %+v, want an error", page)
	}
}

// An empty list would tell the caller that nothing matches the query.
func TestSearchStickerSets_RefusesAReplyWithoutSets(t *testing.T) {
	invoker := &scriptedInvoker{reply: func(int, bin.Encoder) (bin.Encoder, error) {
		return &tg.MessagesFoundStickerSetsNotModified{}, nil
	}}

	for _, kind := range []StickerKind{StickerKindSticker, StickerKindCustomEmoji} {
		sets, err := newWrapperWithInvoker(invoker).SearchStickerSets(t.Context(), kind, "robot")
		if !errors.Is(err, errStickersNotModified) {
			t.Errorf("%s: sets = %v, error = %v, want errStickersNotModified", kind, sets, err)
		}
	}
}

// A pack referred to by ID and access hash has no name to report, and the ID
// must not take its place.
func TestGetCustomEmoji_NamesThePackOnlyFromAShortName(t *testing.T) {
	var sent []int64

	emoji := func(id int64, set tg.InputStickerSetClass) tg.DocumentClass {
		return &tg.Document{ID: id, Attributes: []tg.DocumentAttributeClass{
			&tg.DocumentAttributeCustomEmoji{Alt: "🤖", Free: true, Stickerset: set},
		}}
	}

	invoker := &scriptedInvoker{reply: func(_ int, input bin.Encoder) (bin.Encoder, error) {
		req, ok := input.(*tg.MessagesGetCustomEmojiDocumentsRequest)
		if !ok {
			return nil, errUnexpectedRequest
		}

		sent = req.DocumentID

		return &tg.DocumentClassVector{Elems: []tg.DocumentClass{
			emoji(stickerDocID, &tg.InputStickerSetID{ID: 7, AccessHash: 8}),
			emoji(2, &tg.InputStickerSetShortName{ShortName: "mascot"}),
			&tg.DocumentEmpty{ID: 3},
		}}, nil
	}}

	got, err := newWrapperWithInvoker(invoker).GetCustomEmoji(t.Context(), []int64{stickerDocID, 2, 3})
	if err != nil {
		t.Fatalf("GetCustomEmoji: %v", err)
	}

	if !slices.Equal(sent, []int64{stickerDocID, 2, 3}) {
		t.Errorf("sent ids = %v", sent)
	}

	want := []Sticker{
		{ID: stickerDocID, FileID: stickerDocID, Emoji: "🤖", Free: new(true)},
		{ID: 2, FileID: 2, Emoji: "🤖", Free: new(true), PackName: "mascot"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("custom emoji = %+v, want %+v", got, want)
	}
}

func TestGetCustomEmoji_LeavesOutAnOrdinarySticker(t *testing.T) {
	invoker := &scriptedInvoker{reply: func(int, bin.Encoder) (bin.Encoder, error) {
		return &tg.DocumentClassVector{Elems: []tg.DocumentClass{
			&tg.Document{ID: 1, Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeSticker{Alt: "🤖", Stickerset: &tg.InputStickerSetEmpty{}},
			}},
			&tg.Document{ID: 2, Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeCustomEmoji{Alt: "👾", Stickerset: &tg.InputStickerSetEmpty{}},
			}},
		}}, nil
	}}

	got, err := newWrapperWithInvoker(invoker).GetCustomEmoji(t.Context(), []int64{1, 2})
	if err != nil {
		t.Fatalf("GetCustomEmoji: %v", err)
	}

	if want := []Sticker{{ID: 2, FileID: 2, Emoji: "👾", Free: new(false)}}; !reflect.DeepEqual(got, want) {
		t.Errorf("custom emoji = %+v, want %+v", got, want)
	}
}

// A lost error would read as a search or a lookup that found nothing.
func TestCustomEmoji_ReportsATelegramFailure(t *testing.T) {
	invoker := &scriptedInvoker{reply: func(int, bin.Encoder) (bin.Encoder, error) {
		return nil, tgerr.New(420, "FLOOD_WAIT_30")
	}}
	wrapper := newWrapperWithInvoker(invoker)

	page, err := wrapper.SearchCustomEmoji(t.Context(), CustomEmojiSearch{Query: "robot"})
	if _, flood := tgerr.AsFloodWait(err); !flood {
		t.Errorf("search: page = %+v, error = %v, want the FLOOD_WAIT", page, err)
	}

	found, err := wrapper.GetCustomEmoji(t.Context(), []int64{stickerDocID})
	if _, flood := tgerr.AsFloodWait(err); !flood {
		t.Errorf("lookup: found = %+v, error = %v, want the FLOOD_WAIT", found, err)
	}
}
