package telegram

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

const (
	stickerDocID   = 5181593617004757506
	stickerDocHash = 4242
	stickerSetName = "AnimatedEmojies"
)

func stickerFileRef() []byte {
	return []byte{1, 2, 3}
}

// stickerInvoker answers messages.getStickerSet with one document and
// captures the sendMedia request that a sticker send produces.
type stickerInvoker struct {
	sent *tg.MessagesSendMediaRequest
}

func (s *stickerInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	switch req := input.(type) {
	case *tg.MessagesGetStickerSetRequest:
		return encodeResp(cannedStickerSet(), output)
	case *tg.MessagesSendMediaRequest:
		s.sent = req

		return encodeResp(&tg.Updates{}, output)
	default:
		return errUnexpectedRequest
	}
}

func cannedStickerSet() *tg.MessagesStickerSet {
	return &tg.MessagesStickerSet{
		Set: tg.StickerSet{ID: 1, Title: "Animated Emoji", ShortName: stickerSetName, Count: 1},
		Documents: []tg.DocumentClass{
			&tg.Document{
				ID:            stickerDocID,
				AccessHash:    stickerDocHash,
				FileReference: stickerFileRef(),
				MimeType:      "application/x-tgsticker",
				// Stickerset is a required field on
				// documentAttributeSticker#, not a conditional one.
				Attributes: []tg.DocumentAttributeClass{
					&tg.DocumentAttributeSticker{Alt: "👍", Stickerset: &tg.InputStickerSetEmpty{}},
				},
			},
		},
	}
}

func newStickerWrapper(inv *stickerInvoker) *Wrapper {
	return &Wrapper{api: tg.NewClient(inv), cache: NewPeerCache(), stickers: NewStickerCache()}
}

// inputDocument#1abfb575 carries id, access_hash AND file_reference.
// Sending a bare id answers MEDIA_EMPTY, so the send must reuse the
// document the sticker set already handed us.
func TestSendSticker_CarriesAccessHashAndFileReference(t *testing.T) {
	inv := &stickerInvoker{}
	wrap := newStickerWrapper(inv)

	_, err := wrap.GetStickerSet(t.Context(), stickerSetName)
	if err != nil {
		t.Fatalf("GetStickerSet: %v", err)
	}

	_, err = wrap.SendSticker(t.Context(), targetPeer(), stickerDocID, nil)
	if err != nil {
		t.Fatalf("SendSticker: %v", err)
	}

	if inv.sent == nil {
		t.Fatal("messages.sendMedia was never invoked")
	}

	media, ok := inv.sent.Media.(*tg.InputMediaDocument)
	if !ok {
		t.Fatalf("media is %T, want *tg.InputMediaDocument", inv.sent.Media)
	}

	doc, ok := media.ID.(*tg.InputDocument)
	if !ok {
		t.Fatalf("document is %T, want *tg.InputDocument", media.ID)
	}

	if doc.ID != stickerDocID {
		t.Errorf("document id = %d, want %d", doc.ID, stickerDocID)
	}

	if doc.AccessHash != stickerDocHash {
		t.Errorf("access hash = %d, want %d", doc.AccessHash, stickerDocHash)
	}

	if !bytes.Equal(doc.FileReference, stickerFileRef()) {
		t.Errorf("file reference = %v, want %v", doc.FileReference, stickerFileRef())
	}
}

// Without a cached document there is no access hash to send, and guessing
// one produces MEDIA_EMPTY from the server — a code that names neither
// the sticker nor the remedy.
func TestSendSticker_RejectsUnknownStickerBeforeRPC(t *testing.T) {
	inv := &stickerInvoker{}

	_, err := newStickerWrapper(inv).SendSticker(t.Context(), targetPeer(), stickerDocID, nil)
	if !errors.Is(err, ErrStickerNotCached) {
		t.Fatalf("error = %v, want ErrStickerNotCached", err)
	}

	if inv.sent != nil {
		t.Error("messages.sendMedia was invoked for an unknown sticker")
	}
}

func TestSendSticker_StillCarriesSendAs(t *testing.T) {
	inv := &stickerInvoker{}
	wrap := newStickerWrapper(inv)
	identity := sendAsIdentity()

	_, err := wrap.GetStickerSet(t.Context(), stickerSetName)
	if err != nil {
		t.Fatalf("GetStickerSet: %v", err)
	}

	_, err = wrap.SendSticker(t.Context(), targetPeer(), stickerDocID, &identity)
	if err != nil {
		t.Fatalf("SendSticker: %v", err)
	}

	got, ok := inv.sent.GetSendAs()
	if !ok {
		t.Fatal("send_as flag is not set on the request")
	}

	assertSendAsIdentity(t, got)
}

func TestSendSticker_OmitsSendAsWhenNil(t *testing.T) {
	inv := &stickerInvoker{}
	wrap := newStickerWrapper(inv)

	_, err := wrap.GetStickerSet(t.Context(), stickerSetName)
	if err != nil {
		t.Fatalf("GetStickerSet: %v", err)
	}

	_, err = wrap.SendSticker(t.Context(), targetPeer(), stickerDocID, nil)
	if err != nil {
		t.Fatalf("SendSticker: %v", err)
	}

	if _, ok := inv.sent.GetSendAs(); ok {
		t.Error("send_as flag is set even though sendAs is nil")
	}
}

func TestStickerCache_StoresAndLooksUp(t *testing.T) {
	cache := NewStickerCache()

	if _, ok := cache.Lookup(stickerDocID); ok {
		t.Fatal("empty cache returned a document")
	}

	cache.StoreAll(cannedStickerSet().Documents)

	doc, ok := cache.Lookup(stickerDocID)
	if !ok {
		t.Fatal("stored document was not found")
	}

	if doc.AccessHash != stickerDocHash || !bytes.Equal(doc.FileReference, stickerFileRef()) {
		t.Errorf("cached document = %+v, want hash %d and ref %v", doc, stickerDocHash, stickerFileRef())
	}
}

func fakeStickerDocs(count int) []tg.DocumentClass {
	docs := make([]tg.DocumentClass, count)
	for i := range docs {
		docs[i] = &tg.Document{ID: int64(i + 1), AccessHash: int64(i + 1)}
	}

	return docs
}

func TestStickerCache_KeepsEntriesAtTheLimit(t *testing.T) {
	cache := NewStickerCache()
	cache.StoreAll(fakeStickerDocs(maxStickerCacheEntries))

	if _, ok := cache.Lookup(1); !ok {
		t.Error("an entry was evicted while the cache was exactly at its limit")
	}

	if _, ok := cache.Lookup(int64(maxStickerCacheEntries)); !ok {
		t.Error("the last entry stored at the limit is missing")
	}
}

// Eviction drops everything rather than tracking recency: a sticker set
// holds a few hundred documents, so the limit is a runaway guard, not a
// working-set policy. It runs before the insert, so the set that
// triggered it is the one that survives.
func TestStickerCache_EvictsOldEntriesButKeepsTheIncomingSet(t *testing.T) {
	cache := NewStickerCache()
	cache.StoreAll(fakeStickerDocs(maxStickerCacheEntries))

	cache.StoreAll(cannedStickerSet().Documents)

	if _, ok := cache.Lookup(1); ok {
		t.Error("an old entry survived an eviction it should have triggered")
	}

	// Evicting after the insert would drop this one, and the send that
	// follows a get_set would be told to call get_set again.
	if _, ok := cache.Lookup(stickerDocID); !ok {
		t.Error("the set that triggered eviction was evicted along with the old entries")
	}
}

// A set larger than the whole cache still ends up addressable.
func TestStickerCache_StoresASetLargerThanTheLimit(t *testing.T) {
	cache := NewStickerCache()
	cache.StoreAll(fakeStickerDocs(maxStickerCacheEntries + 1))

	if _, ok := cache.Lookup(1); !ok {
		t.Error("an oversized set was stored but its first document is missing")
	}
}

// A custom emoji pack is a sticker set whose documents name their emoji
// in documentAttributeCustomEmoji. Reading the sticker attribute alone
// listed every entry of such a pack with no emoji at all.
func TestConvertStickerSetFull_ReadsTheEmojiOfACustomEmojiPack(t *testing.T) {
	set := &tg.MessagesStickerSet{
		Set: tg.StickerSet{ID: 2, Title: "Mascot", ShortName: "mascot", Count: 2, Emojis: true},
		Documents: []tg.DocumentClass{
			&tg.Document{ID: 10, Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeImageSize{W: 100, H: 100},
				&tg.DocumentAttributeCustomEmoji{Alt: "\U0001F916", Stickerset: &tg.InputStickerSetEmpty{}},
			}},
			&tg.Document{ID: 11, Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeSticker{Alt: "\U0001F44D", Stickerset: &tg.InputStickerSetEmpty{}},
				&tg.DocumentAttributeFilename{FileName: "sticker.webp"},
			}},
		},
	}

	full := convertStickerSetFull(set)
	if len(full.Stickers) != 2 {
		t.Fatalf("got %d stickers, want 2", len(full.Stickers))
	}

	if full.Stickers[0].Emoji != "\U0001F916" {
		t.Errorf("custom emoji: Emoji = %q, want the attribute's alt", full.Stickers[0].Emoji)
	}

	if full.Stickers[1].Emoji != "\U0001F44D" {
		t.Errorf("sticker: Emoji = %q, want the attribute's alt", full.Stickers[1].Emoji)
	}
}

// messages.searchStickerSets may answer with any StickerSetCovered
// constructor; they differ only in how many preview documents come along.
func TestExtractStickerSets_KeepsEveryCoveredVariant(t *testing.T) {
	set := func(id int64, name string) tg.StickerSet {
		return tg.StickerSet{ID: id, Title: "Title " + name, ShortName: name, Count: int(id)}
	}

	got, err := extractStickerSets(&tg.MessagesFoundStickerSets{Sets: []tg.StickerSetCoveredClass{
		&tg.StickerSetCovered{Set: set(1, "covered"), Cover: &tg.DocumentEmpty{}},
		&tg.StickerSetMultiCovered{Set: set(2, "multi")},
		&tg.StickerSetFullCovered{Set: set(3, "full")},
		&tg.StickerSetNoCovered{Set: set(4, "none")},
	}})
	if err != nil {
		t.Fatalf("extractStickerSets: %v", err)
	}

	want := []StickerSet{
		{ID: 1, Title: "Title covered", Name: "covered", Count: 1},
		{ID: 2, Title: "Title multi", Name: "multi", Count: 2},
		{ID: 3, Title: "Title full", Name: "full", Count: 3},
		{ID: 4, Title: "Title none", Name: "none", Count: 4},
	}

	if !slices.Equal(got, want) {
		t.Errorf("extractStickerSets = %+v, want %+v", got, want)
	}
}

// Only documentAttributeCustomEmoji says who may send its emoji, so a
// sticker carries no such flag rather than a false one.
func TestConvertStickerSetFull_CarriesTheFreeFlagOfCustomEmojiOnly(t *testing.T) {
	full := convertStickerSetFull(&tg.MessagesStickerSet{Documents: []tg.DocumentClass{
		&tg.Document{ID: 1, Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeCustomEmoji{Free: true}}},
		&tg.Document{ID: 2, Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeCustomEmoji{}}},
		&tg.Document{ID: 3, Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeSticker{}}},
	}})

	if len(full.Stickers) != 3 {
		t.Fatalf("got %d stickers, want 3", len(full.Stickers))
	}

	if free := full.Stickers[0].Free; free == nil || !*free {
		t.Errorf("free custom emoji: Free = %v, want true", free)
	}

	if free := full.Stickers[1].Free; free == nil || *free {
		t.Errorf("Premium custom emoji: Free = %v, want false", free)
	}

	if free := full.Stickers[2].Free; free != nil {
		t.Errorf("sticker: Free = %v, want none", *free)
	}
}
