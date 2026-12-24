package telegram

import (
	"context"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
)

// errStickersNotModified is an answer only a request that names a cached
// hash can get, and the requests here name none.
var errStickersNotModified = errors.New("telegram answered that a list this client never cached has not changed")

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
