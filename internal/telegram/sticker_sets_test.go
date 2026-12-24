package telegram

import (
	"reflect"
	"slices"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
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
