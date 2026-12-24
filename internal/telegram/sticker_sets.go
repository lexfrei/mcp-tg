package telegram

import (
	"cmp"
	"context"
	"slices"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
)

// errStickersNotModified is an answer only a request that names a cached
// hash can get, and the sticker listings and searches name none.
var errStickersNotModified = errors.New("telegram answered that a list this client never cached has not changed")

// MaxCustomEmojiSearch is the largest page messages.searchStickers is asked
// for. Telegram's method page names no maximum; TDLib marks the same number
// as a server-side limit.
const MaxCustomEmojiSearch = 100

// MaxCustomEmojiIDs is the most IDs one messages.getCustomEmojiDocuments
// request carries. Telegram's method page names no maximum; TDLib marks the
// same number as a server-side limit.
const MaxCustomEmojiIDs = 200

// ListStickerSets lists the sticker sets of one kind the account has
// installed, or the ones Telegram features.
func (w *Wrapper) ListStickerSets(ctx context.Context, kind StickerKind, featured bool) ([]StickerSet, error) {
	if featured {
		return w.featuredStickerSets(ctx, kind)
	}

	return w.installedStickerSets(ctx, kind)
}

func (w *Wrapper) installedStickerSets(ctx context.Context, kind StickerKind) ([]StickerSet, error) {
	request := w.api.MessagesGetAllStickers
	if kind == StickerKindCustomEmoji {
		request = w.api.MessagesGetEmojiStickers
	}

	result, err := request(ctx, 0)
	if err != nil {
		return nil, errors.Wrap(err, "listing installed sticker sets")
	}

	installed, ok := result.(*tg.MessagesAllStickers)
	if !ok {
		return nil, errStickersNotModified
	}

	sets := make([]StickerSet, len(installed.Sets))
	for idx := range installed.Sets {
		sets[idx] = convertStickerSet(&installed.Sets[idx])
	}

	return sets, nil
}

func (w *Wrapper) featuredStickerSets(ctx context.Context, kind StickerKind) ([]StickerSet, error) {
	request := w.api.MessagesGetFeaturedStickers
	if kind == StickerKindCustomEmoji {
		request = w.api.MessagesGetFeaturedEmojiStickers
	}

	result, err := request(ctx, 0)
	if err != nil {
		return nil, errors.Wrap(err, "listing featured sticker sets")
	}

	featured, ok := result.(*tg.MessagesFeaturedStickers)
	if !ok {
		return nil, errStickersNotModified
	}

	return stickerSetsFromCovered(featured.Sets), nil
}

// SearchCustomEmoji searches the globally available custom emoji one by one,
// not by pack.
func (w *Wrapper) SearchCustomEmoji(ctx context.Context, search CustomEmojiSearch) (CustomEmojiPage, error) {
	result, err := w.api.MessagesSearchStickers(ctx, &tg.MessagesSearchStickersRequest{
		Emojis:   true,
		Q:        search.Query,
		Emoticon: search.Emoji,
		Offset:   search.Offset,
		Limit:    cmp.Or(search.Limit, MaxCustomEmojiSearch),
	})
	if err != nil {
		return CustomEmojiPage{}, errors.Wrap(err, "searching custom emoji")
	}

	found, ok := result.(*tg.MessagesFoundStickers)
	if !ok {
		return CustomEmojiPage{}, errStickersNotModified
	}

	return CustomEmojiPage{Emoji: convertStickers(found.Stickers), NextOffset: found.NextOffset}, nil
}

// GetCustomEmoji looks custom emoji up by document ID. An ID is left out when
// Telegram returns no document for it, or one that is not a custom emoji.
func (w *Wrapper) GetCustomEmoji(ctx context.Context, ids []int64) ([]Sticker, error) {
	documents, err := w.api.MessagesGetCustomEmojiDocuments(ctx, ids)
	if err != nil {
		return nil, errors.Wrap(err, "getting custom emoji")
	}

	// Free is set only from the custom emoji attribute.
	return slices.DeleteFunc(convertStickers(documents), func(sticker Sticker) bool { return sticker.Free == nil }), nil
}
