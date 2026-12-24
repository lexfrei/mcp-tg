package telegram

import (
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
