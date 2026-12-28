package telegram

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"golang.org/x/sync/singleflight"
)

const (
	warmDialogsPageLimit = 100
	// warmDialogsMaxPages bounds a single folder's warm so a pathological
	// account cannot spin forever; a normal folder exhausts (the server
	// returns a complete *tg.MessagesDialogs) long before this cap.
	warmDialogsMaxPages = 50
	warmDialogsThrottle = 60 * time.Second
	// warmRetryFirst is how long a failed warm waits before the next one.
	// Each further failure doubles the wait, up to warmDialogsThrottle.
	warmRetryFirst = 5 * time.Second
	// warmArchiveFolderID is the peer folder holding archived dialogs.
	// A request without a folder was seen returning part of the archive
	// with the main list, not checked to return all of it, so the archive
	// has its own pass in the warm.
	warmArchiveFolderID = 1
)

// cachedServerConfig holds the subset of help.getConfig fields we read.
// Stored as a pointer so atomic loads see "fetched" vs "not fetched"
// unambiguously, even when a field happens to be zero.
type cachedServerConfig struct {
	messageLengthMax int
	captionLengthMax int
}

// Wrapper implements Client using gotd/td.
type Wrapper struct {
	api            *tg.Client
	up             *uploader.Uploader
	down           *downloader.Downloader
	cache          *PeerCache
	stickers       *StickerCache
	transcriptions *TranscriptionBroker
	warmedAt       atomic.Int64
	warmFailure    atomic.Pointer[heldFailure]
	warmSF         singleflight.Group
	cfg            atomic.Pointer[cachedServerConfig]
	cfgSF          singleflight.Group
	self           atomic.Pointer[InputPeer] // the account itself, set by its first lookup
	// folderMu serializes the folder writes. A create picks a free id from
	// the list it read, and updateDialogFilter on an id another create took
	// meanwhile is an edit, not an error. An edit writes back the filter it
	// read, which would undo a delete landing in between. A delete resent
	// after a lost answer would remove a folder a create took the freed id for.
	folderMu sync.Mutex
	// checklistMu serializes checklist edits and adds, which depend on what they read.
	// An edit writes the whole list back, which would undo another write landing
	// in between, and two adds would pick the same task IDs.
	checklistMu sync.Mutex

	logger *slog.Logger // nil discards
}

// cryptoRandID generates a cryptographically random int64 for Telegram's RandomID field.
// Telegram requires a unique RandomID per request to prevent duplicate sends on retry.
func cryptoRandID() (int64, error) {
	var buf [8]byte

	_, err := rand.Read(buf[:])
	if err != nil {
		return 0, errors.Wrap(err, "generating random ID")
	}

	return int64(binary.LittleEndian.Uint64(buf[:])), nil //nolint:gosec // Intentional: RandomID is opaque, overflow is harmless.
}

func cryptoRandIDs(count int) ([]int64, error) {
	ids := make([]int64, count)

	for idx := range ids {
		randID, err := cryptoRandID()
		if err != nil {
			return nil, err
		}

		ids[idx] = randID
	}

	return ids, nil
}

// NewWrapper creates a new Wrapper around gotd/td client primitives.
func NewWrapper(api *tg.Client) *Wrapper {
	return NewWrapperWithTranscriptionBroker(api, NewTranscriptionBroker())
}

// NewWrapperWithTranscriptionBroker creates a Wrapper sharing the same
// transcription broker as the gotd update dispatcher.
func NewWrapperWithTranscriptionBroker(api *tg.Client, broker *TranscriptionBroker) *Wrapper {
	if broker == nil {
		broker = NewTranscriptionBroker()
	}

	return &Wrapper{
		api:            api,
		up:             uploader.NewUploader(api),
		down:           downloader.NewDownloader(),
		cache:          NewPeerCache(),
		stickers:       NewStickerCache(),
		transcriptions: broker,
	}
}

// LogTo sets where the wrapper logs. Call it before the first request.
func (w *Wrapper) LogTo(logger *slog.Logger) {
	w.logger = logger
}

// MessageLengthMax returns the server-reported maximum text message length
// in UTF-8 codepoints. See serverConfig for caching semantics.
func (w *Wrapper) MessageLengthMax(ctx context.Context) (int, error) {
	cfg, err := w.serverConfig(ctx)
	if err != nil {
		return 0, err
	}

	return cfg.messageLengthMax, nil
}

// CaptionLengthMax returns the server-reported maximum media caption length
// in UTF-8 codepoints. Premium accounts get a higher limit than non-Premium
// — the server reports the value applicable to the current account. See
// serverConfig for caching semantics.
func (w *Wrapper) CaptionLengthMax(ctx context.Context) (int, error) {
	cfg, err := w.serverConfig(ctx)
	if err != nil {
		return 0, err
	}

	return cfg.captionLengthMax, nil
}

// ResolvePeer resolves a string identifier to an InputPeer.
// Peers resolved with a valid AccessHash are cached so that
// subsequent numeric-ID lookups can reuse the hash.
func (w *Wrapper) ResolvePeer(
	ctx context.Context,
	identifier string,
) (InputPeer, error) {
	peer, err := Resolve(ctx, w.api, identifier)
	if err != nil {
		return InputPeer{}, err
	}

	if peer.AccessHash != 0 {
		w.cache.Store(peer)

		return peer, nil
	}

	if cached, hit := w.cache.Lookup(peer.Type, peer.ID); hit {
		return cached, nil
	}

	resolved, ok, err := w.resolveByID(ctx, peer)
	if err != nil {
		return InputPeer{}, err
	}

	if ok {
		return resolved, nil
	}

	// Hash-0 fallback. A cache miss is not a failure worth reporting: the
	// request that follows fails with the server's own error, which names
	// the real problem (CHANNEL_INVALID, PEER_ID_INVALID) and the remedy
	// (@username). A cache-shaped error told the caller to go warm an
	// internal cache instead, which is our bookkeeping, not their problem.
	return peer, nil
}

// GetSelf returns the authenticated user's profile.
func (w *Wrapper) GetSelf(ctx context.Context) (*User, error) {
	full, err := w.api.UsersGetFullUser(ctx, &tg.InputUserSelf{})
	if err != nil {
		return nil, errors.Wrap(err, "getting self")
	}

	for _, usr := range full.Users {
		if u, ok := usr.(*tg.User); ok && u.Self {
			result := ConvertUser(u)
			result.Bio = full.FullUser.About

			return &result, nil
		}
	}

	return nil, errors.New("self user not found in response")
}

// GetDialogs returns a list of dialogs. The server caps one page at 100
// dialogs, so a larger Limit is fetched page by page, following the same
// date/id/peer cursor as the cache warm, until Limit is reached, the list
// ends, or the cursor stalls. A dialog seen on an earlier page is not
// repeated.
func (w *Wrapper) GetDialogs(ctx context.Context, opts DialogOpts) ([]Dialog, error) {
	result, err := w.GetDialogsResult(ctx, opts)

	return result.Dialogs, err
}

// GetDialogsResult is GetDialogs with its paging signal: HasMore is true when
// Limit was reached before the end of the list or the cursor stalled on a full
// page, and Next then continues after the dialogs returned. It is true as well
// when warmDialogsMaxPages stopped the walk short of Limit, which a long run
// of dialogs from the other folder can do; Next then goes on from the date
// reached. A count against Limit alone would read either as the end.
//
// Every request asks for a full server page, however small Limit is. A short
// one can hold nothing to continue from: only pinned dialogs, whose dates say
// nothing about the rest of the list, or only the archive's folder row.
func (w *Wrapper) GetDialogsResult(ctx context.Context, opts DialogOpts) (DialogResult, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultLimit
	}

	// Sized by one server page, never by limit: limit comes from the caller,
	// and sizing by it would allocate (or panic in makeslice) before the
	// first request.
	var (
		dialogs = make([]Dialog, 0, min(limit, warmDialogsPageLimit))
		seen    = make(map[InputPeer]bool, min(limit, warmDialogsPageLimit))
		cursor  = w.dialogOffsetOf(&opts)
	)

	for range warmDialogsMaxPages {
		read, err := w.readDialogsPage(ctx, cursor, warmDialogsPageLimit, opts.Archived)
		if err != nil {
			return DialogResult{}, err
		}

		overflow := appendNewDialogs(&dialogs, seen, read.dialogs, limit)

		if len(dialogs) >= limit || !read.more {
			return newDialogResult(opts, dialogs, overflow || read.more || read.stalled), nil
		}

		cursor = read.next
	}

	return DialogResult{Dialogs: dialogs, HasMore: true, Next: continueFromDate(opts, cursor.date)}, nil
}

// continueFromDate returns opts moved to the place a bounded walk reached,
// whose chat the caller has not seen. The date alone marks it one second late,
// so the next call repeats that second's dialogs instead of skipping some.
func continueFromDate(opts DialogOpts, date int) *DialogOpts {
	opts.OffsetDate, opts.OffsetID, opts.OffsetPeer = date+1, 0, nil

	return &opts
}

// newDialogResult pairs a listing with the request that continues it.
func newDialogResult(opts DialogOpts, dialogs []Dialog, hasMore bool) DialogResult {
	result := DialogResult{Dialogs: dialogs, HasMore: hasMore}
	if hasMore {
		result.Next = continueAfter(opts, dialogs)
	}

	return result
}

// continueAfter returns opts moved past the last of dialogs that can mark a
// place in the list, or nil if none can. An unpinned dialog without a date
// cannot, nor can any without an access hash, so the next page repeats such
// dialogs at the tail instead of skipping what follows them.
//
// Pinned dialogs come first whatever their date, so the date of one would
// skip every newer unpinned dialog. Its cursor is the peer alone,
// which readDialogsPage takes for a place among the pinned ones.
func continueAfter(opts DialogOpts, dialogs []Dialog) *DialogOpts {
	for _, dlg := range slices.Backward(dialogs) {
		if dlg.Peer.AccessHash == 0 && dlg.Peer.Type != PeerChat {
			continue
		}

		if dlg.LastMessageDate == 0 && !dlg.Pinned {
			continue
		}

		next := opts
		next.OffsetDate, next.OffsetID, next.OffsetPeer = dlg.LastMessageDate, dlg.TopMessageID, &dlg.Peer

		if dlg.Pinned {
			next.OffsetDate, next.OffsetID = 0, 0
		}

		return &next
	}

	return nil
}

// GetDialogsPage reads one server page of the dialog list from the cursor
// in opts (at most 100 dialogs, however large opts.Limit is, unless more than
// that are pinned) and returns the request for the page after it, or a nil
// Next once the list ended.
// The end is decided on the server's reply, the way GetDialogs decides it,
// never on how many dialogs survived the conversion: buildDialogs drops
// entries that are not a plain dialog (the archive's folder row) or have
// no peer, so a full page can convert to fewer dialogs than were asked for.
func (w *Wrapper) GetDialogsPage(ctx context.Context, opts DialogOpts) (DialogPage, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultLimit
	}

	read, err := w.readDialogsPage(ctx, w.dialogOffsetOf(&opts), min(limit, warmDialogsPageLimit), opts.Archived)
	if err != nil {
		return DialogPage{}, err
	}

	if !read.more {
		return DialogPage{Dialogs: read.dialogs, Incomplete: read.stalled}, nil
	}

	nextOpts := opts
	nextOpts.OffsetDate, nextOpts.OffsetID, nextOpts.OffsetPeer = read.next.date, read.next.id, &read.next.ref

	return DialogPage{Dialogs: read.dialogs, Next: &nextOpts}, nil
}

func dialogsRequest(cursor dialogOffset, limit int, archived bool) *tg.MessagesGetDialogsRequest {
	req := &tg.MessagesGetDialogsRequest{
		Limit:      limit,
		OffsetDate: cursor.date,
		OffsetID:   cursor.id,
		OffsetPeer: cursor.peer,
		// The first page lists the pinned dialogs, so a later one must not
		// bring them back.
		ExcludePinned: cursor.date != 0,
	}
	if archived {
		req.SetFolderID(warmArchiveFolderID)
	}

	return req
}

// inFolder keeps the dialogs the server itself files under the archive, or
// under the main list. A reply can hold both: the main list's pinned dialogs
// came ahead of an archive page, and archived ones among the main list when
// the request named no folder (both seen on a live account).
func inFolder(page []Dialog, archived bool) []Dialog {
	return slices.DeleteFunc(page, func(dlg Dialog) bool { return dlg.Archived != archived })
}

// appendNewDialogs appends the page's dialogs not already in seen, up to
// limit, and reports whether the limit left any of them out.
func appendNewDialogs(dialogs *[]Dialog, seen map[InputPeer]bool, page []Dialog, limit int) bool {
	for _, dlg := range page {
		key := InputPeer{Type: dlg.Peer.Type, ID: dlg.Peer.ID}
		if seen[key] {
			continue
		}

		if len(*dialogs) >= limit {
			return true
		}

		seen[key] = true

		*dialogs = append(*dialogs, dlg)
	}

	return false
}

// SearchDialogs searches dialogs by query.
func (w *Wrapper) SearchDialogs(ctx context.Context, query string) ([]Dialog, error) {
	result, err := w.api.ContactsSearch(ctx, &tg.ContactsSearchRequest{
		Q:     query,
		Limit: defaultLimit,
	})
	if err != nil {
		return nil, errors.Wrap(err, "searching dialogs")
	}

	dialogs := dialogsFromSearch(result)
	w.cacheDialogPeers(dialogs)

	return dialogs, nil
}

// GetPeerInfo returns metadata about a peer.
func (w *Wrapper) GetPeerInfo(ctx context.Context, peer InputPeer) (*PeerInfo, error) {
	switch peer.Type {
	case PeerUser:
		return w.getUserPeerInfo(ctx, peer)
	case PeerChat:
		return w.getChatPeerInfo(ctx, peer)
	case PeerChannel:
		return w.getChannelPeerInfo(ctx, peer)
	default:
		return nil, errors.New("unknown peer type")
	}
}

// GetHistory retrieves message history from a chat. A Limit above the
// 100-message server page size is fetched in chunks and merged. The bool
// reports whether older messages remain beyond the returned batch.
//
//nolint:gocritic // unnamedResult: a named (msgs, total, hasMore, err) tuple adds no clarity.
func (w *Wrapper) GetHistory(ctx context.Context, peer InputPeer, opts HistoryOpts) ([]Message, int, bool, error) {
	return pageHistory(ctx, opts, historyPages(w.api, peer, 0))
}

// GetTopicMessages retrieves messages from a specific forum topic. It
// pages the same way GetHistory does; the bool reports whether older
// messages remain beyond the returned batch.
//
//nolint:gocritic // unnamedResult: a named (msgs, total, hasMore, err) tuple adds no clarity.
func (w *Wrapper) GetTopicMessages(
	ctx context.Context, peer InputPeer, topicID int, opts HistoryOpts,
) ([]Message, int, bool, error) {
	return pageHistory(ctx, opts, threadPages(w.api, peer, topicID, 0))
}

// GetNewestPage reads the newest page of a chat, or of one forum topic or
// reply thread when topicID is not 0.
func (w *Wrapper) GetNewestPage(ctx context.Context, peer InputPeer, topicID int) (NewestPage, error) {
	data, err := chatOrThreadPages(w.api, peer, topicID, 0)(ctx, 0, 0, maxHistoryPage)
	if err != nil {
		return NewestPage{}, err
	}

	return NewestPage{
		Messages: data.Messages,
		Oldest:   data.NextOffset,
		Newest:   data.Newest,
		HasMore:  historyMayHaveMore(false, data.RawCount, maxHistoryPage, data.NextOffset),
	}, nil
}

func chatOrThreadPages(api *tg.Client, peer InputPeer, topicID, addOffset int) historyPageFunc {
	if topicID != 0 {
		return threadPages(api, peer, topicID, addOffset)
	}

	return historyPages(api, peer, addOffset)
}

func historyPages(api *tg.Client, peer InputPeer, addOffset int) historyPageFunc {
	return func(
		ctx context.Context, offsetID, offsetDate, limit int,
	) (historyPageData, error) {
		result, err := api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
			Peer:       InputPeerToTG(peer),
			Limit:      limit,
			OffsetID:   offsetID,
			OffsetDate: offsetDate,
			AddOffset:  addOffset,
		})

		return historyPageResult(result, err, peer, "getting history")
	}
}

func threadPages(api *tg.Client, peer InputPeer, topicID, addOffset int) historyPageFunc {
	return func(
		ctx context.Context, offsetID, offsetDate, limit int,
	) (historyPageData, error) {
		result, err := api.MessagesGetReplies(ctx, &tg.MessagesGetRepliesRequest{
			Peer:       InputPeerToTG(peer),
			MsgID:      topicID,
			Limit:      limit,
			OffsetID:   offsetID,
			OffsetDate: offsetDate,
			AddOffset:  addOffset,
		})
		if err == nil {
			err = refuseForeignPage(result, peer)
		}

		return historyPageResult(result, err, peer, "getting topic messages")
	}
}

// historyPageData is one fetched history page. Messages/Total come from
// extractMessages, service messages included; RawCount and NextOffset are
// read from the raw reply so paging decisions are not skewed when the
// reader leaves service messages out — a full raw page whose messages are
// all service entries must not read as "history ended".
type historyPageData struct {
	Messages   []Message
	Total      int
	RawCount   int
	IDs        []int // every raw ID, in reply order
	NextOffset int
	Newest     int // largest raw ID, 0 for an empty page
}

// historyPageResult converts one raw history RPC reply into the shape
// pageHistory consumes, wrapping a fetch error with what.
func historyPageResult(
	result tg.MessagesMessagesClass, err error, peer InputPeer, what string,
) (historyPageData, error) {
	if err != nil {
		return historyPageData{}, errors.Wrap(err, what)
	}

	msgs, total := extractMessages(result, peer)
	raw := rawHistoryMessages(result)

	return historyPageData{
		Messages:   msgs,
		Total:      total,
		RawCount:   len(raw),
		IDs:        rawMessageIDs(raw),
		NextOffset: minRawMessageID(raw),
		Newest:     maxRawMessageID(raw),
	}, nil
}

// maxHistoryPage is the largest number of messages Telegram returns from
// one getHistory/getReplies call; larger requests page.
const maxHistoryPage = DefaultLimit

// maxPagedHistory bounds a single internally-paginated read regardless of
// the requested Limit. It caps both the pre-allocation and the merged
// result, so an uncapped caller (e.g. a large message-context radius)
// cannot drive unbounded allocation. The tg_messages_list tool rejects a
// larger limit outright; other callers are silently capped here.
const maxPagedHistory = 1000

// maxHistoryScan bounds the RAW messages a single paged read will scan.
// merged grows only by VISIBLE messages, so a service-message-heavy
// stretch of history would otherwise let the loop issue many full-page
// fetches without merged ever reaching the limit. This caps the
// round-trips independently of visible-message density, mirroring the
// tg_messages_list filter path's maxFilterScan. It leaves generous headroom to
// fill maxPagedHistory even in a mostly-service history.
const maxHistoryScan = 5000

// historyPageFunc fetches a single history page (at most maxHistoryPage
// messages) starting at offsetID, optionally anchored at offsetDate.
type historyPageFunc func(ctx context.Context, offsetID, offsetDate, limit int) (historyPageData, error)

// pageHistory fetches up to opts.Limit messages by calling fetch in
// chunks of at most maxHistoryPage, advancing the offset past the oldest
// raw message of each page. OffsetDate anchors the first page only.
// Paging stops at the limit, a page the server returned short (fewer raw
// messages than requested), an exhausted cursor, the maxHistoryScan
// raw-scan cap, a message older than opts.MinDate, or after the first
// page when opts.SinglePage is set. The returned total is the server's
// count from the first page. Short-page and empty checks use the RAW
// page size, not the visible message count, so a page dominated by
// service messages does not end the walk prematurely.
//
// The returned bool reports whether older messages remain beyond this
// batch: the last fetched page was full and its cursor still live. It is
// computed from the RAW page, so it stays true when the pager stops on
// the scan cap with the limit unfilled — the visible count alone would
// misreport that as "no more" and strand a caller that pages on it.
//
//nolint:gocritic // unnamedResult: a named (msgs, total, hasMore, err) tuple adds no clarity.
func pageHistory(ctx context.Context, opts HistoryOpts, fetch historyPageFunc) ([]Message, int, bool, error) {
	limit := pagedHistoryLimit(opts.Limit)
	merged := make([]Message, 0, limit)
	offsetID := opts.OffsetID
	total := 0
	scanned := 0
	hasMore := false

	for page := 0; len(merged) < limit; page++ {
		offsetDate := 0
		if page == 0 {
			offsetDate = opts.OffsetDate
		}

		want := historyChunk(limit - len(merged))

		data, err := fetch(ctx, offsetID, offsetDate, want)
		if err != nil {
			return nil, 0, false, err
		}

		if page == 0 {
			total = data.Total
		}

		if data.RawCount == 0 {
			hasMore = false

			break
		}

		scanned += data.RawCount
		floorHit := appendUntilFloor(&merged, visibleMessages(data.Messages, opts), opts.MinDate, limit)
		offsetID = data.NextOffset
		hasMore = historyMayHaveMore(floorHit, data.RawCount, want, offsetID)

		if opts.SinglePage || historyPagingDone(floorHit, data.RawCount, want, offsetID, scanned) {
			break
		}
	}

	return merged, total, hasMore, nil
}

func visibleMessages(msgs []Message, opts HistoryOpts) []Message {
	if opts.IncludeService {
		return msgs
	}

	return withoutService(msgs)
}

// historyMayHaveMore reports whether older messages remain after a page:
// the server filled the request (full raw page), the cursor is still
// live, and no MinDate floor ended the range. A short page, dead cursor,
// or floor all mean the walk reached an end.
func historyMayHaveMore(floorHit bool, rawCount, want, offsetID int) bool {
	return !floorHit && rawCount >= want && offsetID != 0
}

// historyPagingDone reports whether the pager should stop after a page:
// a MinDate floor was crossed, the server returned a short raw page (no
// more history), the cursor is exhausted, or the raw-scan cap is hit.
func historyPagingDone(floorHit bool, rawCount, want, offsetID, scanned int) bool {
	return floorHit ||
		rawCount < want ||
		offsetID == 0 ||
		scanned >= maxHistoryScan
}

// pagedHistoryLimit resolves the effective per-call limit: the server
// default when unset, bounded by maxPagedHistory.
func pagedHistoryLimit(limit int) int {
	if limit <= 0 {
		return defaultLimit
	}

	if limit > maxPagedHistory {
		return maxPagedHistory
	}

	return limit
}

// historyChunk caps a remaining count to a single server page.
func historyChunk(remaining int) int {
	if remaining > maxHistoryPage {
		return maxHistoryPage
	}

	return remaining
}

// appendUntilFloor appends page messages (newest-first) into *merged,
// stopping at the first message older than minDate or once the limit is
// reached. It returns true ONLY when the MinDate floor ended the walk —
// NOT when the limit was reached. Conflating the two is a data-loss trap:
// filling the limit is the strongest signal that older messages remain,
// so reporting it as a stop would make hasMore falsely read "no more" on
// a full page. The limit-reached stop is handled by pageHistory's loop
// condition (`len(merged) < limit`) instead.
func appendUntilFloor(merged *[]Message, page []Message, minDate, limit int) bool {
	for i := range page {
		if minDate > 0 && page[i].Date < minDate {
			return true
		}

		if len(*merged) >= limit {
			return false
		}

		*merged = append(*merged, page[i])
	}

	return false
}

// rawHistoryMessages returns the raw message slice from a history reply,
// before conversion drops the empty ones.
func rawHistoryMessages(result tg.MessagesMessagesClass) []tg.MessageClass {
	switch res := result.(type) {
	case *tg.MessagesMessages:
		return res.Messages
	case *tg.MessagesMessagesSlice:
		return res.Messages
	case *tg.MessagesChannelMessages:
		return res.Messages
	default:
		return nil
	}
}

// minRawMessageID returns the smallest positive ID across raw messages,
// service entries included, so the cursor advances past everything the
// page carried. Zero means the page held no usable cursor.
func minRawMessageID(raw []tg.MessageClass) int {
	next := 0

	for _, msg := range raw {
		msgID := msg.GetID()
		if msgID <= 0 {
			continue
		}

		if next == 0 || msgID < next {
			next = msgID
		}
	}

	return next
}

func rawMessageIDs(raw []tg.MessageClass) []int {
	ids := make([]int, len(raw))
	for idx, msg := range raw {
		ids[idx] = msg.GetID()
	}

	return ids
}

func maxRawMessageID(raw []tg.MessageClass) int {
	newest := 0
	for _, msg := range raw {
		newest = max(newest, msg.GetID())
	}

	return newest
}

// GetMessages retrieves specific messages by ID.
func (w *Wrapper) GetMessages(ctx context.Context, peer InputPeer, ids []int) ([]Message, error) {
	inputIDs := make([]tg.InputMessageClass, len(ids))
	for idx, msgID := range ids {
		inputIDs[idx] = &tg.InputMessageID{ID: msgID}
	}

	var (
		result tg.MessagesMessagesClass
		err    error
	)

	if peer.Type == PeerChannel {
		result, err = w.api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
			Channel: InputChannelFromPeer(peer),
			ID:      inputIDs,
		})
	} else {
		result, err = w.api.MessagesGetMessages(ctx, inputIDs)
	}

	if err != nil {
		return nil, errors.Wrap(err, "getting messages")
	}

	msgs, _ := extractMessages(result, peer)

	return slices.DeleteFunc(msgs, func(msg Message) bool { return !isPeer(msg.PeerID, peer) }), nil
}

// SearchMessages searches for messages in a chat. The returned int is
// the server's total match count, which exceeds len(messages) when the
// result is paginated.
func (w *Wrapper) SearchMessages(
	ctx context.Context, peer InputPeer, query string, opts SearchOpts,
) ([]Message, int, error) {
	req, err := buildSearchRequest(peer, query, opts)
	if err != nil {
		return nil, 0, err
	}

	result, err := w.api.MessagesSearch(ctx, req)
	if err != nil {
		return nil, 0, errors.Wrap(err, "searching messages")
	}

	if opts.TopicID > 0 {
		err = refuseForeignPage(result, peer)
		if err != nil {
			return nil, 0, err
		}
	}

	msgs, total := extractMessages(result, peer)

	return msgs, total, nil
}

// buildSearchRequest assembles the TL request for SearchMessages,
// setting conditional fields only when the caller asked for them.
// MinDate/MaxDate are unconditional because zero is already the TL-side
// "unbounded" sentinel.
func buildSearchRequest(peer InputPeer, query string, opts SearchOpts) (*tg.MessagesSearchRequest, error) {
	filter, err := searchFilterToTG(opts.Filter)
	if err != nil {
		return nil, err
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = defaultLimit
	}

	req := &tg.MessagesSearchRequest{
		Peer:     InputPeerToTG(peer),
		Q:        query,
		Filter:   filter,
		Limit:    limit,
		OffsetID: opts.OffsetID,
		MinDate:  opts.MinDate,
		MaxDate:  opts.MaxDate,
	}

	if opts.TopicID > 0 {
		req.SetTopMsgID(opts.TopicID)
	}

	if opts.FromID != nil {
		req.SetFromID(InputPeerToTG(*opts.FromID))
	}

	return req, nil
}

// SendMessage sends a text message.
func (w *Wrapper) SendMessage(ctx context.Context, peer InputPeer, text string, opts SendOpts) (*Message, error) {
	err := w.checkInChat(ctx, peer, opts.TopicID, opts.ReplyTo)
	if err != nil {
		return nil, err
	}

	return w.sendText(ctx, peer, text, opts)
}

// EditMessage edits an existing message.
//
// noWebpage is stated on every edit rather than left to the server, as
// the reference clients do: TDLib's editMessageText takes it from the new
// content alone, and both TDLib and Telegram Desktop derive it from the
// message's current state even on an edit that leaves the text untouched.
func (w *Wrapper) EditMessage(
	ctx context.Context, peer InputPeer, msgID int, text string, parseMode string, noWebpage bool,
) (*Message, error) {
	plain, entities, err := w.formatText(ctx, text, parseMode)
	if err != nil {
		return nil, err
	}

	req := &tg.MessagesEditMessageRequest{
		Peer:      InputPeerToTG(peer),
		ID:        msgID,
		Message:   plain,
		Entities:  entities,
		NoWebpage: noWebpage,
	}

	validErr := validateMessageLength(ctx, req.Message, w.MessageLengthMax)
	if validErr != nil {
		return nil, validErr
	}

	err = w.checkInChat(ctx, peer, msgID)
	if err != nil {
		return nil, err
	}

	result, err := w.api.MessagesEditMessage(ctx, req)
	if tgerr.Is(err, "MESSAGE_NOT_MODIFIED") {
		// The stored message equals the submitted one, entities included
		// but for those Telegram may have dropped, so the edit's
		// postcondition holds — whether the caller repeated the call or a
		// resend below this layer landed after the first copy applied. Same
		// contract as tools.alreadyDone, which this package cannot import.
		return &Message{ID: msgID, Entities: ConvertEntities(withoutSilentDrops(req.Entities))}, nil
	}

	if err != nil {
		return nil, errors.Wrap(err, "editing message")
	}

	return echoOrSubmitted(editedMessageFromUpdate(result, msgID, peer), msgID, req.Entities), nil
}

// DeleteMessages deletes messages from a chat. It cannot report how many
// were actually removed: messages.affectedMessages carries a PtsCount, but
// that field belongs to the update-sequence/gap-detection mechanism
// (core.telegram.org/api/updates defines pts_count only on Update
// constructors in the update stream, not on method-response types like
// AffectedMessages), and Telegram's own reference client, tdlib, confirms
// the practical answer: DeleteMessagesQuery::on_result feeds PtsCount
// straight into its local pts-sync bookkeeping and never compares it
// against the request to learn what was actually deleted — tdlib exposes
// no affected-count from this RPC to its own callers either. Treat
// PtsCount as sync-only; do not derive a deleted-count from it.
func (w *Wrapper) DeleteMessages(ctx context.Context, peer InputPeer, ids []int, revoke bool) error {
	if peer.Type == PeerChannel {
		_, err := w.api.ChannelsDeleteMessages(ctx, &tg.ChannelsDeleteMessagesRequest{
			Channel: InputChannelFromPeer(peer),
			ID:      ids,
		})

		return errors.Wrap(err, "deleting channel messages")
	}

	ids, err := w.idsInChat(ctx, peer, ids)
	if err != nil || len(ids) == 0 {
		return err
	}

	_, err = w.api.MessagesDeleteMessages(ctx, &tg.MessagesDeleteMessagesRequest{
		ID:     ids,
		Revoke: revoke,
	})

	return errors.Wrap(err, "deleting messages")
}

// DeleteScheduledMessages deletes messages queued for later delivery.
// Scheduled messages have their own ID namespace that overlaps with the
// published history, so messages.deleteScheduledMessages is the only RPC
// that reaches them; messages.deleteMessages with the same IDs would
// delete whatever is published under those numbers.
func (w *Wrapper) DeleteScheduledMessages(ctx context.Context, peer InputPeer, ids []int) (int, error) {
	result, err := w.api.MessagesDeleteScheduledMessages(ctx, &tg.MessagesDeleteScheduledMessagesRequest{
		Peer: InputPeerToTG(peer),
		ID:   ids,
	})
	if err != nil {
		return 0, errors.Wrap(err, "deleting scheduled messages")
	}

	return deletedScheduledCount(result, peer), nil
}

// ForwardMessages forwards messages from one chat to another. Outside a
// channel the IDs are account-wide and nothing verified binds them to
// from_peer, so they are read first: one ID of another chat refuses the whole
// call, IDs that name no message are left out, and the rest keep their order.
func (w *Wrapper) ForwardMessages(
	ctx context.Context, from, dest InputPeer, ids []int, sendAs *InputPeer,
) ([]Message, error) {
	if from.Type != PeerChannel {
		kept, err := w.idsInChat(ctx, from, ids)
		if err != nil {
			return nil, err
		}

		ids = slices.DeleteFunc(slices.Clone(ids), func(id int) bool { return !slices.Contains(kept, id) })
		if len(ids) == 0 {
			return nil, nil
		}
	}

	randIDs, err := cryptoRandIDs(len(ids))
	if err != nil {
		return nil, err
	}

	req := &tg.MessagesForwardMessagesRequest{
		FromPeer: InputPeerToTG(from),
		ToPeer:   InputPeerToTG(dest),
		ID:       ids,
		RandomID: randIDs,
	}

	applySendAs(sendAs, req.SetSendAs)

	result, err := w.api.MessagesForwardMessages(ctx, req)
	if err != nil {
		return nil, errors.Wrap(err, "forwarding messages")
	}

	return messagesFromUpdates(result, dest, randIDs...), nil
}

// PinMessage pins or unpins a message in a chat.
func (w *Wrapper) PinMessage(ctx context.Context, peer InputPeer, msgID int, unpin bool) error {
	err := w.checkInChat(ctx, peer, msgID)
	if err != nil {
		return err
	}

	_, err = w.api.MessagesUpdatePinnedMessage(ctx, &tg.MessagesUpdatePinnedMessageRequest{
		Peer:  InputPeerToTG(peer),
		ID:    msgID,
		Unpin: unpin,
	})

	return errors.Wrap(err, "updating pinned message")
}

// SendReaction adds or removes reactions on a message.
//
// A non-removing call sets every reaction in opts.Emojis at once; a removing
// call sends an empty reaction list, which clears the message's reactions.
func (w *Wrapper) SendReaction(ctx context.Context, peer InputPeer, msgID int, opts ReactionOpts) error {
	var reactions []tg.ReactionClass

	if !opts.Remove {
		reactions = make([]tg.ReactionClass, 0, len(opts.Emojis))

		for _, emoji := range opts.Emojis {
			reaction, err := parseReaction(emoji)
			if err != nil {
				return err
			}

			reactions = append(reactions, reaction)
		}
	}

	err := w.checkInChat(ctx, peer, msgID)
	if err != nil {
		return err
	}

	_, err = w.api.MessagesSendReaction(ctx, &tg.MessagesSendReactionRequest{
		Peer:     InputPeerToTG(peer),
		MsgID:    msgID,
		Reaction: reactions,
		Big:      opts.Big,
	})

	return errors.Wrap(err, "sending reaction")
}

// ValidateReactionString reports whether s is a well-formed reaction: a
// standard unicode emoji or a "custom:<document_id>" with a numeric id.
// Callers use it to reject malformed input before issuing the send RPC.
func ValidateReactionString(s string) error {
	_, err := parseReaction(s)

	return err
}

// parseReaction turns a reaction string into the matching tg.ReactionClass.
// A "custom:<document_id>" string maps to a premium custom-emoji reaction;
// anything else is treated as a standard unicode emoji.
func parseReaction(emoji string) (tg.ReactionClass, error) {
	if rest, ok := strings.CutPrefix(emoji, ReactionCustomPrefix); ok {
		id, err := strconv.ParseInt(rest, 10, 64)
		if err != nil {
			return nil, errors.Wrapf(err, "parsing custom emoji document id %q", rest)
		}

		return &tg.ReactionCustomEmoji{DocumentID: id}, nil
	}

	return &tg.ReactionEmoji{Emoticon: emoji}, nil
}

// MarkRead marks messages as read up to maxID.
func (w *Wrapper) MarkRead(ctx context.Context, peer InputPeer, maxID int) error {
	if peer.Type == PeerChannel {
		_, err := w.api.ChannelsReadHistory(ctx, &tg.ChannelsReadHistoryRequest{
			Channel: InputChannelFromPeer(peer),
			MaxID:   maxID,
		})

		return errors.Wrap(err, "marking channel messages read")
	}

	_, err := w.api.MessagesReadHistory(ctx, &tg.MessagesReadHistoryRequest{
		Peer:  InputPeerToTG(peer),
		MaxID: maxID,
	})

	return errors.Wrap(err, "marking messages read")
}

// SendFile sends a file with an optional caption.
// Uses ParseMode, Silent, ScheduleDate from opts.
// NoWebpage is not applicable to media sends.
func (w *Wrapper) SendFile(ctx context.Context, peer InputPeer, path, caption string, opts SendOpts) (*Message, error) {
	plain, entities, err := w.captionBeforeUpload(ctx, peer, caption, opts)
	if err != nil {
		return nil, err
	}

	file, err := w.uploaderFor(opts.Progress).FromPath(ctx, path)
	if err != nil {
		return nil, errors.Wrap(err, "uploading file")
	}

	randID, err := cryptoRandID()
	if err != nil {
		return nil, err
	}

	req := &tg.MessagesSendMediaRequest{
		Peer: InputPeerToTG(peer),
		Media: &tg.InputMediaUploadedDocument{
			File:     file,
			MimeType: mimeByPath(path),
			Attributes: []tg.DocumentAttributeClass{
				&tg.DocumentAttributeFilename{FileName: filepath.Base(path)},
			},
		},
		Message:  plain,
		Entities: entities,
		RandomID: randID,
		Silent:   opts.Silent,
	}

	if reply := buildReplyTo(&opts); reply != nil {
		req.ReplyTo = reply
	}

	if opts.ScheduleDate > 0 {
		req.SetScheduleDate(opts.ScheduleDate)
	}

	applySendAs(opts.SendAs, req.SetSendAs)

	result, err := w.api.MessagesSendMedia(ctx, req)
	if err != nil {
		return nil, errors.Wrap(err, "sending file")
	}

	return echoOrSubmitted(messageFromUpdate(result, peer, randID, req.Entities), 0, req.Entities), nil
}

// SendAlbum sends a group of media files.
// Uses ParseMode (for the first item's caption), Silent, ScheduleDate.
// NoWebpage is not applicable to media sends.
func (w *Wrapper) SendAlbum(ctx context.Context, peer InputPeer, paths []string, caption string, opts SendOpts) ([]Message, error) {
	plain, entities, err := w.captionBeforeUpload(ctx, peer, caption, opts)
	if err != nil {
		return nil, err
	}

	peerTG := InputPeerToTG(peer)
	visual := albumIsVisual(paths)
	sizing := albumSizes(paths)
	multiMedia := make([]tg.InputSingleMedia, 0, len(paths))

	var (
		base       int64
		albumRands []int64
	)

	for idx, path := range paths {
		itemProgress := albumItemProgress(opts.Progress, base, sizing.total)

		input, err := w.finalizeAlbumMedia(ctx, peerTG, path, visual, itemProgress)
		if err != nil {
			return nil, errors.Wrapf(err, "album item %d", idx)
		}

		base += sizing.sizes[idx]

		randID, randErr := cryptoRandID()
		if randErr != nil {
			return nil, randErr
		}

		albumRands = append(albumRands, randID)

		media := tg.InputSingleMedia{RandomID: randID, Media: input}

		if idx == 0 {
			media.Message, media.Entities = plain, entities
		}

		multiMedia = append(multiMedia, media)
	}

	req := buildMultiMediaRequest(peer, multiMedia, opts)

	result, err := w.api.MessagesSendMultiMedia(ctx, req)
	if err != nil {
		return nil, errors.Wrap(err, "sending album")
	}

	return messagesFromUpdates(result, peer, albumRands...), nil
}

// DownloadMedia downloads media from a message to the specified directory.
func (w *Wrapper) DownloadMedia(
	ctx context.Context, peer InputPeer, msgID int, outputDir string, opts DownloadOpts,
) (string, error) {
	media, err := w.getMessageMedia(ctx, peer, msgID)
	if err != nil {
		return "", errors.Wrap(err, "getting message for download")
	}

	location, fileName := extractMediaLocation(media)
	if location == nil {
		return "", ErrNoDownloadableMedia
	}

	mkdirErr := os.MkdirAll(outputDir, outputDirPerms)
	if mkdirErr != nil {
		return "", errors.Wrap(mkdirErr, "creating output directory")
	}

	outPath := filepath.Join(outputDir, fileName)

	targetErr := ensureReplaceable(outPath)
	if targetErr != nil {
		return "", errors.Wrap(targetErr, "validating download target")
	}

	builder := w.down.Download(w.api, location)

	if opts.Progress != nil {
		// Not through WithSize: gotd would also stop at the stated size and
		// lose the rest of a larger file.
		total := mediaByteSize(media, location)

		builder.WithProgress(func(done, _ int64) { opts.Progress(ctx, done, total) })
	}

	err = downloadToPath(ctx, builder, outPath)
	if err != nil {
		return "", errors.Wrap(err, "downloading media")
	}

	return outPath, nil
}

// downloadToPath writes to a temporary file beside outPath and renames it at
// the end, so nothing incomplete ever sits under the final name.
func downloadToPath(ctx context.Context, builder *downloader.Builder, outPath string) error {
	err := ensureWritable(outPath)
	if err != nil {
		return err
	}

	file, err := createTemporary(outPath)
	if err != nil {
		return err
	}

	tmpPath := file.Name()

	defer func() { _ = os.Remove(tmpPath) }()

	err = copyMode(file, outPath)
	if err != nil {
		_ = file.Close()

		return err
	}

	_, err = builder.Parallel(ctx, file)
	closeErr := file.Close()

	if err != nil {
		return errors.Wrap(err, "receiving file")
	}

	if closeErr != nil {
		return errors.Wrap(closeErr, "closing temporary file")
	}

	// Again, since a download can run for minutes.
	for _, path := range []string{tmpPath, outPath} {
		err = ensureReplaceable(path)
		if err != nil {
			return err
		}
	}

	return errors.Wrap(os.Rename(tmpPath, outPath), "moving the finished download into place")
}

// createTemporary creates the file a download is written to, with the
// permissions of the file at outPath if there is one: created wider and
// narrowed later, it could be opened by another user in between.
func createTemporary(outPath string) (*os.File, error) {
	// Not derived from the final name: a suffix could push a long one past the
	// filesystem's limit.
	tmpPath := filepath.Join(filepath.Dir(outPath), ".mcp-tg-"+rand.Text()+".part")
	perms := os.FileMode(downloadFilePerms)

	replaced, statErr := os.Lstat(outPath)
	if statErr == nil {
		perms = replaced.Mode().Perm()
	}

	// O_EXCL never opens an existing name, a symlink included. os.CreateTemp
	// would make the file 0600, and the rename would carry that over.
	file, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perms)

	return file, errors.Wrap(err, "creating temporary file")
}

// ensureWritable refuses to replace a file this process may not write to: a
// rename needs permission on the directory only and would not notice.
func ensureWritable(path string) error {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return errors.Wrap(err, "opening the file to replace")
	}

	return errors.Wrap(file.Close(), "closing the file to replace")
}

// copyMode gives file the permissions of the file it is going to replace, if
// there is one, the bits the umask took away included.
func copyMode(file *os.File, replaced string) error {
	info, err := os.Lstat(replaced)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return errors.Wrap(err, "reading the mode of the file to replace")
	}

	created, err := file.Stat()
	if err != nil {
		return errors.Wrap(err, "reading the mode of the temporary file")
	}

	replacedMode := info.Mode().Perm()
	chmodErr := file.Chmod(replacedMode)

	// A mount with a fixed owner (vfat, SMB) refuses every chmod by another
	// user, even one that changes nothing. That only matters when the new file
	// would allow more than the old one did.
	if chmodErr != nil && created.Mode().Perm()&^replacedMode != 0 {
		return errors.Wrap(chmodErr, "keeping the mode of the replaced file")
	}

	return nil
}

// ensureReplaceable refuses a download target that exists as anything but a
// regular file. The sender controls the filename, so a symlink planted under a
// matching name is neither followed nor replaced. Replacing a regular file stays
// allowed. A name the filesystem cannot take is refused here as well: the rename
// would only find out after the whole transfer.
func ensureReplaceable(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return errors.Wrap(err, "checking download target")
	}

	if info.Mode()&os.ModeSymlink != 0 {
		return errors.Errorf("download target %q is a symlink; refusing to follow it", path)
	}

	if !info.Mode().IsRegular() {
		return errors.Errorf("download target %q is not a regular file", path)
	}

	return nil
}

// UploadFile uploads a file and returns its metadata.
func (w *Wrapper) UploadFile(ctx context.Context, path string, opts UploadOpts) (*UploadedFile, error) {
	file, err := w.uploaderFor(opts.Progress).FromPath(ctx, path)
	if err != nil {
		return nil, errors.Wrap(err, "uploading file")
	}

	info, statErr := os.Stat(path)
	if statErr != nil {
		return nil, errors.Wrap(statErr, "stat file")
	}

	return &UploadedFile{
		ID:   uploadedFileID(file),
		Name: filepath.Base(path),
		Size: info.Size(),
	}, nil
}

// GetContact returns a user by peer.
func (w *Wrapper) GetContact(ctx context.Context, peer InputPeer) (*User, error) {
	return w.GetUser(ctx, peer)
}

// defaultContactSearchLimit is the default tg_contacts_search advertises.
const defaultContactSearchLimit = 50

// SearchContacts searches contacts by query.
func (w *Wrapper) SearchContacts(ctx context.Context, query string, limit int) (ContactPage, error) {
	if limit <= 0 {
		limit = defaultContactSearchLimit
	}

	result, err := w.api.ContactsSearch(ctx, &tg.ContactsSearchRequest{
		Q:     query,
		Limit: limit,
	})
	if err != nil {
		return ContactPage{}, errors.Wrap(err, "searching contacts")
	}

	// The reply also carries global matches, strangers among them.
	contacts := slices.DeleteFunc(slices.Clone(result.Users), func(usr tg.UserClass) bool {
		user, ok := usr.(*tg.User)

		return !ok || !user.Contact
	})
	truncated := len(contacts) > limit
	contacts = contacts[:min(len(contacts), limit)]

	w.cachePeersOf(nil, contacts)

	// An own list exactly at the limit may have been cut by it; a longer one
	// shows the server did not cut it.
	hasMore := truncated || len(result.MyResults) == limit

	return ContactPage{Users: convertUsers(contacts), HasMore: hasMore}, nil
}

// GetUser returns user info by peer.
func (w *Wrapper) GetUser(ctx context.Context, peer InputPeer) (*User, error) {
	user, err := InputUserFromPeer(peer)
	if err != nil {
		return nil, err
	}

	full, err := w.api.UsersGetFullUser(ctx, user)
	if err != nil {
		return nil, errors.Wrap(err, "getting user")
	}

	for _, usr := range full.Users {
		if u, ok := usr.(*tg.User); ok && u.ID == peer.ID {
			result := ConvertUser(u)
			result.Bio = full.FullUser.About

			return &result, nil
		}
	}

	return nil, errors.New("user not found in response")
}

// GetUserPhotos returns profile photos for a user.
func (w *Wrapper) GetUserPhotos(ctx context.Context, peer InputPeer, limit int) ([]Photo, error) {
	user, err := InputUserFromPeer(peer)
	if err != nil {
		return nil, err
	}

	result, err := w.api.PhotosGetUserPhotos(ctx, &tg.PhotosGetUserPhotosRequest{
		UserID: user,
		Limit:  limit,
	})
	if err != nil {
		return nil, errors.Wrap(err, "getting user photos")
	}

	return extractPhotos(result), nil
}

// SetProfileName updates the authenticated user's name.
func (w *Wrapper) SetProfileName(ctx context.Context, firstName, lastName string) error {
	req := &tg.AccountUpdateProfileRequest{}
	req.SetFirstName(firstName)
	req.SetLastName(lastName)

	_, err := w.api.AccountUpdateProfile(ctx, req)

	return errors.Wrap(err, "updating profile name")
}

// SetProfileBio updates the authenticated user's bio.
func (w *Wrapper) SetProfileBio(ctx context.Context, bio string) error {
	req := &tg.AccountUpdateProfileRequest{}
	req.SetAbout(bio)

	_, err := w.api.AccountUpdateProfile(ctx, req)

	return errors.Wrap(err, "updating profile bio")
}

// SetProfilePhoto sets the authenticated user's profile photo.
func (w *Wrapper) SetProfilePhoto(ctx context.Context, path string) error {
	if !isImagePath(path) {
		return ErrNotAnImage
	}

	file, err := w.up.FromPath(ctx, path)
	if err != nil {
		return errors.Wrap(err, "uploading profile photo")
	}

	_, err = w.api.PhotosUploadProfilePhoto(ctx, &tg.PhotosUploadProfilePhotoRequest{
		File: file,
	})

	return errors.Wrap(err, "setting profile photo")
}

// BlockUser blocks or unblocks a user.
func (w *Wrapper) BlockUser(ctx context.Context, peer InputPeer, block bool) error {
	if block {
		_, err := w.api.ContactsBlock(ctx, &tg.ContactsBlockRequest{
			ID: InputPeerToTG(peer),
		})

		return errors.Wrap(err, "blocking user")
	}

	_, err := w.api.ContactsUnblock(ctx, &tg.ContactsUnblockRequest{
		ID: InputPeerToTG(peer),
	})

	return errors.Wrap(err, "unblocking user")
}

// GetCommonChats returns chats shared with a user.
func (w *Wrapper) GetCommonChats(ctx context.Context, peer InputPeer) ([]PeerInfo, error) {
	user, err := InputUserFromPeer(peer)
	if err != nil {
		return nil, err
	}

	result, err := w.api.MessagesGetCommonChats(ctx, &tg.MessagesGetCommonChatsRequest{
		UserID: user,
		Limit:  defaultLimit,
	})
	if err != nil {
		return nil, errors.Wrap(err, "getting common chats")
	}

	return peerInfosFromChats(result), nil
}

// GetGroupInfo returns detailed info about a group or channel.
func (w *Wrapper) GetGroupInfo(ctx context.Context, peer InputPeer) (*GroupInfo, error) {
	full, err := w.fullChat(ctx, peer)
	if err != nil {
		return nil, err
	}

	if peer.Type == PeerChannel {
		return w.channelGroupInfo(peer, full)
	}

	return chatGroupInfo(peer, full)
}

// JoinGroup joins a group or channel.
func (w *Wrapper) JoinGroup(ctx context.Context, peer InputPeer) error {
	switch peer.Type {
	case PeerChannel:
		result, err := w.api.ChannelsJoinChannel(ctx, &tg.ChannelsJoinChannelRequest{Channel: InputChannelFromPeer(peer)})
		if err != nil {
			return errors.Wrap(err, "joining channel")
		}

		if _, ok := result.(*tg.MessagesChatInviteJoinResultOk); !ok {
			return ErrJoinNeedsWebView
		}

		return nil
	case PeerChat:
		return errors.Wrap(ErrChannelOnly, "joining a basic group takes an invite link")
	case PeerUser:
		return ErrChannelOnly
	default:
		return ErrChannelOnly
	}
}

// LeaveGroup leaves a group or channel.
func (w *Wrapper) LeaveGroup(ctx context.Context, peer InputPeer) error {
	err := requireGroup(peer)
	if err != nil {
		return err
	}

	if peer.Type == PeerChannel {
		_, err = w.api.ChannelsLeaveChannel(ctx, InputChannelFromPeer(peer))

		return errors.Wrap(err, "leaving channel")
	}

	_, err = w.api.MessagesDeleteChatUser(ctx, &tg.MessagesDeleteChatUserRequest{
		ChatID: peer.ID,
		UserID: &tg.InputUserSelf{},
	})

	return errors.Wrap(err, "leaving chat")
}

// RenameGroup renames a group or channel.
func (w *Wrapper) RenameGroup(ctx context.Context, peer InputPeer, title string) error {
	err := requireGroup(peer)
	if err != nil {
		return err
	}

	if peer.Type == PeerChannel {
		_, err = w.api.ChannelsEditTitle(ctx, &tg.ChannelsEditTitleRequest{
			Channel: InputChannelFromPeer(peer),
			Title:   title,
		})

		return errors.Wrap(err, "renaming channel")
	}

	_, err = w.api.MessagesEditChatTitle(ctx, &tg.MessagesEditChatTitleRequest{
		ChatID: peer.ID,
		Title:  title,
	})

	return errors.Wrap(err, "renaming chat")
}

// AddGroupMember adds a user to a group.
func (w *Wrapper) AddGroupMember(ctx context.Context, group, user InputPeer) error {
	err := requireGroup(group)
	if err != nil {
		return err
	}

	member, err := InputUserFromPeer(user)
	if err != nil {
		return err
	}

	if group.Type == PeerChannel {
		result, inviteErr := w.api.ChannelsInviteToChannel(ctx, &tg.ChannelsInviteToChannelRequest{
			Channel: InputChannelFromPeer(group),
			Users:   []tg.InputUserClass{member},
		})

		return invited(result, inviteErr, "adding channel member")
	}

	result, err := w.api.MessagesAddChatUser(ctx, &tg.MessagesAddChatUserRequest{
		ChatID:   group.ID,
		UserID:   member,
		FwdLimit: defaultLimit,
	})

	return invited(result, err, "adding chat member")
}

// ErrNotInvited is returned when Telegram accepts the request to add a user
// but leaves the user out.
var ErrNotInvited = errors.New(
	"the user was not added, usually because of their privacy settings or a Premium requirement")

// invited is the outcome of a request that adds a single user.
func invited(result *tg.MessagesInvitedUsers, err error, operation string) error {
	if err == nil && len(result.MissingInvitees) > 0 {
		err = ErrNotInvited
	}

	return errors.Wrap(err, operation)
}

// RemoveGroupMember removes a user from a group.
func (w *Wrapper) RemoveGroupMember(ctx context.Context, group, user InputPeer) error {
	err := requireGroup(group)
	if err != nil {
		return err
	}

	if group.Type == PeerChannel {
		rights := tg.ChatBannedRights{}
		rights.SetViewMessages(true)
		rights.UntilDate = int(time.Now().Add(time.Minute).Unix())

		_, err = w.api.ChannelsEditBanned(ctx, &tg.ChannelsEditBannedRequest{
			Channel:      InputChannelFromPeer(group),
			Participant:  InputPeerToTG(user),
			BannedRights: rights,
		})

		return errors.Wrap(err, "removing channel member")
	}

	member, err := InputUserFromPeer(user)
	if err != nil {
		return err
	}

	_, err = w.api.MessagesDeleteChatUser(ctx, &tg.MessagesDeleteChatUserRequest{
		ChatID: group.ID,
		UserID: member,
	})

	return errors.Wrap(err, "removing chat member")
}

// CreateChat creates a new group or channel. A channel takes no users. For a
// group it also returns the IDs of the users Telegram did not add.
func (w *Wrapper) CreateChat(
	ctx context.Context, title string, users []InputPeer, isChannel bool,
) (*PeerInfo, []int64, error) {
	if isChannel {
		info, err := w.createChannel(ctx, title)

		return info, nil, err
	}

	return w.createBasicChat(ctx, title, users)
}

// ArchiveChat archives or unarchives a chat.
func (w *Wrapper) ArchiveChat(ctx context.Context, peer InputPeer, archive bool) error {
	folderID := 0
	if archive {
		folderID = 1
	}

	_, err := w.api.FoldersEditPeerFolders(ctx, []tg.InputFolderPeer{
		{Peer: InputPeerToTG(peer), FolderID: folderID},
	})

	return errors.Wrap(err, "archiving chat")
}

// MuteChat mutes or unmutes a chat's notifications.
func (w *Wrapper) MuteChat(ctx context.Context, peer InputPeer, muteUntil int) error {
	settings := tg.InputPeerNotifySettings{}
	settings.SetMuteUntil(muteUntil)

	_, err := w.api.AccountUpdateNotifySettings(ctx, &tg.AccountUpdateNotifySettingsRequest{
		Peer:     &tg.InputNotifyPeer{Peer: InputPeerToTG(peer)},
		Settings: settings,
	})

	return errors.Wrap(err, "muting chat")
}

// DeleteChat deletes a channel or supergroup.
func (w *Wrapper) DeleteChat(ctx context.Context, peer InputPeer) error {
	if peer.Type == PeerChannel {
		_, err := w.api.ChannelsDeleteChannel(ctx, InputChannelFromPeer(peer))

		return errors.Wrap(err, "deleting channel")
	}

	return ErrChannelOnly
}

// SetChatPhoto sets the photo for a group or channel.
func (w *Wrapper) SetChatPhoto(ctx context.Context, peer InputPeer, path string) error {
	err := requireGroup(peer)
	if err != nil {
		return err
	}

	if !isImagePath(path) {
		return ErrNotAnImage
	}

	file, err := w.up.FromPath(ctx, path)
	if err != nil {
		return errors.Wrap(err, "uploading chat photo")
	}

	chatPhoto := &tg.InputChatUploadedPhoto{File: file}

	if peer.Type == PeerChannel {
		_, editErr := w.api.ChannelsEditPhoto(ctx, &tg.ChannelsEditPhotoRequest{
			Channel: InputChannelFromPeer(peer),
			Photo:   chatPhoto,
		})

		return errors.Wrap(editErr, "setting channel photo")
	}

	_, editErr := w.api.MessagesEditChatPhoto(ctx, &tg.MessagesEditChatPhotoRequest{
		ChatID: peer.ID,
		Photo:  chatPhoto,
	})

	return errors.Wrap(editErr, "setting chat photo")
}

// SetChatAbout sets the description/about text for a group or channel.
func (w *Wrapper) SetChatAbout(ctx context.Context, peer InputPeer, about string) error {
	_, err := w.api.MessagesEditChatAbout(ctx, &tg.MessagesEditChatAboutRequest{
		Peer:  InputPeerToTG(peer),
		About: about,
	})

	return errors.Wrap(err, "setting chat about")
}

// GetChatAdmins returns the administrators of a chat.
func (w *Wrapper) GetChatAdmins(ctx context.Context, peer InputPeer) ([]User, error) {
	if peer.Type != PeerChannel {
		return nil, ErrChannelOnly
	}

	result, err := w.api.ChannelsGetParticipants(ctx, &tg.ChannelsGetParticipantsRequest{
		Channel: InputChannelFromPeer(peer),
		Filter:  &tg.ChannelParticipantsAdmins{},
		Limit:   defaultLimit,
	})
	if err != nil {
		return nil, errors.Wrap(err, "getting chat admins")
	}

	return w.usersFromParticipants(result), nil
}

// SetChatPermissions sets default permissions for a chat.
func (w *Wrapper) SetChatPermissions(ctx context.Context, peer InputPeer, perms ChatPermissions) error {
	rights := convertPermissions(perms)

	_, err := w.api.MessagesEditChatDefaultBannedRights(ctx, &tg.MessagesEditChatDefaultBannedRightsRequest{
		Peer:         InputPeerToTG(peer),
		BannedRights: rights,
	})

	return errors.Wrap(err, "setting chat permissions")
}

// GetForumTopics returns forum topics for a supergroup.
func (w *Wrapper) GetForumTopics(ctx context.Context, peer InputPeer, opts TopicOpts) ([]ForumTopic, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultLimit
	}

	result, err := w.api.MessagesGetForumTopics(ctx, &tg.MessagesGetForumTopicsRequest{
		Peer:  InputPeerToTG(peer),
		Limit: limit,
		Q:     opts.Query,
	})
	if err != nil {
		return nil, errors.Wrap(err, "getting forum topics")
	}

	return extractForumTopics(result), nil
}

// SearchStickerSets searches for sticker sets of one kind by query.
func (w *Wrapper) SearchStickerSets(ctx context.Context, kind StickerKind, query string) ([]StickerSet, error) {
	var (
		result tg.MessagesFoundStickerSetsClass
		err    error
	)

	if kind == StickerKindCustomEmoji {
		result, err = w.api.MessagesSearchEmojiStickerSets(ctx, &tg.MessagesSearchEmojiStickerSetsRequest{Q: query})
	} else {
		result, err = w.api.MessagesSearchStickerSets(ctx, &tg.MessagesSearchStickerSetsRequest{Q: query})
	}

	if err != nil {
		return nil, errors.Wrap(err, "searching sticker sets")
	}

	return extractStickerSets(result)
}

// GetStickerSet returns a sticker set by short name.
func (w *Wrapper) GetStickerSet(ctx context.Context, name string) (*StickerSetFull, error) {
	result, err := w.api.MessagesGetStickerSet(ctx, &tg.MessagesGetStickerSetRequest{
		Stickerset: &tg.InputStickerSetShortName{ShortName: name},
	})
	if err != nil {
		return nil, errors.Wrap(err, "getting sticker set")
	}

	stickerSet, ok := result.(*tg.MessagesStickerSet)
	if !ok {
		return nil, errors.New("unexpected sticker set type")
	}

	// The access hashes and file references only ever arrive here. A
	// later SendSticker has no other way to address these documents.
	w.stickers.StoreAll(stickerSet.Documents)

	return convertStickerSetFull(stickerSet), nil
}

// SendSticker sends a sticker to a chat.
func (w *Wrapper) SendSticker(
	ctx context.Context, peer InputPeer, stickerFileID int64, sendAs *InputPeer,
) (*Message, error) {
	doc, found := w.stickers.Lookup(stickerFileID)
	if !found {
		return nil, errors.Wrapf(ErrStickerNotCached, "sticker %d", stickerFileID)
	}

	randID, err := cryptoRandID()
	if err != nil {
		return nil, err
	}

	req := &tg.MessagesSendMediaRequest{
		Peer: InputPeerToTG(peer),
		Media: &tg.InputMediaDocument{
			ID: &tg.InputDocument{
				ID:            doc.ID,
				AccessHash:    doc.AccessHash,
				FileReference: doc.FileReference,
			},
		},
		RandomID: randID,
	}

	applySendAs(sendAs, req.SetSendAs)

	result, err := w.api.MessagesSendMedia(ctx, req)
	if err != nil {
		return nil, errors.Wrap(err, "sending sticker")
	}

	return messageFromUpdate(result, peer, randID, nil), nil
}

// ErrEmptyDraft is returned for a draft with nothing but whitespace in it
// once any markup is parsed.
var ErrEmptyDraft = errors.New(
	"the text is blank once any markup is removed: a draft needs text; saving an empty one is how a draft is cleared",
)

// SetDraft sets a draft message in a chat. Telegram answers with a bool, so
// there is no stored entity set to return.
func (w *Wrapper) SetDraft(ctx context.Context, peer InputPeer, text, parseMode string, replyTo int) error {
	plain, entities, err := w.formatText(ctx, text, parseMode)
	if err != nil {
		return err
	}

	req := &tg.MessagesSaveDraftRequest{
		Peer:     InputPeerToTG(peer),
		Message:  plain,
		Entities: entities,
	}

	// Whether Telegram trims before deciding a draft is empty is not documented.
	if strings.TrimSpace(req.Message) == "" {
		return ErrEmptyDraft
	}

	err = w.checkInChat(ctx, peer, replyTo)
	if err != nil {
		return err
	}

	if replyTo > 0 {
		req.ReplyTo = &tg.InputReplyToMessage{ReplyToMsgID: replyTo}
	}

	_, err = w.api.MessagesSaveDraft(ctx, req)

	return errors.Wrap(err, "setting draft")
}

// ClearDraft clears a draft message in a chat.
func (w *Wrapper) ClearDraft(ctx context.Context, peer InputPeer) error {
	_, err := w.api.MessagesSaveDraft(ctx, &tg.MessagesSaveDraftRequest{
		Peer:    InputPeerToTG(peer),
		Message: "",
	})

	return errors.Wrap(err, "clearing draft")
}

// GetFolders returns chat folders.
func (w *Wrapper) GetFolders(ctx context.Context) ([]Folder, error) {
	result, err := w.api.MessagesGetDialogFilters(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "getting folders")
	}

	return extractFolders(result), nil
}

// CreateFolder creates a new chat folder.
func (w *Wrapper) CreateFolder(ctx context.Context, title string, peers []InputPeer) (*Folder, error) {
	// Held across the list, the pick and the update: two overlapping creates
	// would otherwise both take the same free id, and the second would
	// replace the first while both report success. Another device can still
	// race this, as it can the official clients; this process cannot.
	w.folderMu.Lock()
	defer w.folderMu.Unlock()

	existing, err := w.api.MessagesGetDialogFilters(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "getting folders")
	}

	folderID, err := freeFolderID(existing.Filters)
	if err != nil {
		return nil, err
	}

	includePeers := make([]tg.InputPeerClass, len(peers))
	for idx, peer := range peers {
		includePeers[idx] = InputPeerToTG(peer)
	}

	filter := tg.DialogFilter{
		ID:           folderID,
		Title:        tg.TextWithEntities{Text: title},
		IncludePeers: includePeers,
	}

	_, err = w.api.MessagesUpdateDialogFilter(ctx, &tg.MessagesUpdateDialogFilterRequest{
		ID:     folderID,
		Filter: &filter,
	})
	if err != nil {
		return nil, errors.Wrap(err, "creating folder")
	}

	return &Folder{ID: folderID, Title: title, Peers: peers}, nil
}

// EditFolder updates an existing chat folder's title and, when peers is
// non-nil, the chats it holds. updateDialogFilter replaces the whole
// filter, so the current one is read back first and everything else it
// carries — chat-kind rules, excluded chats, emoticon, a shared folder's
// kind — is sent unchanged; a request built from the title and peers
// alone would silently wipe it.
func (w *Wrapper) EditFolder(ctx context.Context, folderID int, title string, peers []InputPeer) error {
	// The edit writes back the filter it read, so a delete landing between
	// the read and the write would be undone by it and the deleted folder
	// would come back. Serialized with deletes and with other edits.
	w.folderMu.Lock()
	defer w.folderMu.Unlock()

	current, err := w.rawFolder(ctx, folderID)
	if err != nil {
		return err
	}

	_, err = w.api.MessagesUpdateDialogFilter(ctx, &tg.MessagesUpdateDialogFilterRequest{
		ID:     folderID,
		Filter: editedFilter(current, title, peers),
	})

	return errors.Wrap(err, "editing folder")
}

// DeleteFolder deletes a chat folder.
func (w *Wrapper) DeleteFolder(ctx context.Context, folderID int) error {
	// Serialized with creates and edits: a delete resent after a lost answer
	// would otherwise remove a folder a create took the freed id for in
	// between, and a delete landing between an edit's read and its write
	// would be undone by that write.
	w.folderMu.Lock()
	defer w.folderMu.Unlock()

	_, err := w.api.MessagesUpdateDialogFilter(ctx, &tg.MessagesUpdateDialogFilterRequest{
		ID: folderID,
	})

	return errors.Wrap(err, "deleting folder")
}

// SendTyping sends a typing indicator.
func (w *Wrapper) SendTyping(ctx context.Context, peer InputPeer, action string) error {
	tgAction := typingAction(action)

	_, err := w.api.MessagesSetTyping(ctx, &tg.MessagesSetTypingRequest{
		Peer:   InputPeerToTG(peer),
		Action: tgAction,
	})

	return errors.Wrap(err, "sending typing")
}

// SetOnlineStatus sets the online/offline status.
func (w *Wrapper) SetOnlineStatus(ctx context.Context, online bool) error {
	_, err := w.api.AccountUpdateStatus(ctx, !online)

	return errors.Wrap(err, "setting online status")
}

// GetScheduledMessages returns scheduled messages for a chat.
func (w *Wrapper) GetScheduledMessages(
	ctx context.Context, peer InputPeer,
) ([]Message, error) {
	result, err := w.api.MessagesGetScheduledHistory(
		ctx,
		&tg.MessagesGetScheduledHistoryRequest{
			Peer: InputPeerToTG(peer),
		},
	)
	if err != nil {
		return nil, errors.Wrap(err, "getting scheduled messages")
	}

	msgs, _ := extractMessages(result, peer)

	return msgs, nil
}

// SearchGlobal searches messages across all chats. The peers named in
// the reply are cached so the caller can pass a result message's
// numeric peer ID back as the pagination cursor's OffsetPeer even for
// chats the account never resolved before.
func (w *Wrapper) SearchGlobal(
	ctx context.Context, query string, opts *SearchGlobalOpts,
) (SearchGlobalPage, error) {
	if opts == nil {
		opts = &SearchGlobalOpts{}
	}

	req, err := buildSearchGlobalRequest(query, opts)
	if err != nil {
		return SearchGlobalPage{}, err
	}

	result, err := w.api.MessagesSearchGlobal(ctx, req)
	if err != nil {
		return SearchGlobalPage{}, errors.Wrap(err, "searching global messages")
	}

	return w.searchGlobalPage(result), nil
}

// buildSearchGlobalRequest assembles the TL request for SearchGlobal.
// The three offset fields travel together as one compound cursor; on
// the first page all of them are zero and the peer falls back to
// inputPeerEmpty, which is what the schema expects.
func buildSearchGlobalRequest(query string, opts *SearchGlobalOpts) (*tg.MessagesSearchGlobalRequest, error) {
	filter, err := searchFilterToTG(opts.Filter)
	if err != nil {
		return nil, err
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = defaultLimit
	}

	var offsetPeer tg.InputPeerClass = &tg.InputPeerEmpty{}
	if opts.OffsetPeer != nil {
		offsetPeer = InputPeerToTG(*opts.OffsetPeer)
	}

	req := &tg.MessagesSearchGlobalRequest{
		Q:          query,
		Filter:     filter,
		Limit:      limit,
		MinDate:    opts.MinDate,
		MaxDate:    opts.MaxDate,
		OffsetRate: opts.OffsetRate,
		OffsetID:   opts.OffsetID,
		OffsetPeer: offsetPeer,
		UsersOnly:  opts.Scope == SearchScopeUsers,
		GroupsOnly: opts.Scope == SearchScopeGroups,
		// Telegram calls channels "broadcasts" in this request.
		BroadcastsOnly: opts.Scope == SearchScopeChannels,
	}

	return req, nil
}

// GetBlockedContacts returns a page of blocked users starting at offset.
func (w *Wrapper) GetBlockedContacts(
	ctx context.Context, offset, limit int,
) (ContactPage, error) {
	if limit <= 0 {
		limit = defaultLimit
	}

	result, err := w.api.ContactsGetBlocked(
		ctx,
		&tg.ContactsGetBlockedRequest{Offset: offset, Limit: limit},
	)
	if err != nil {
		return ContactPage{}, errors.Wrap(err, "getting blocked contacts")
	}

	return blockedContactPage(result, offset), nil
}

// GetReactions returns users who reacted to a message.
func (w *Wrapper) GetReactions(
	ctx context.Context, peer InputPeer, msgID int, limit int,
) ([]ReactionUser, error) {
	if limit <= 0 {
		limit = defaultLimit
	}

	err := w.checkInChat(ctx, peer, msgID)
	if err != nil {
		return nil, err
	}

	result, err := w.api.MessagesGetMessageReactionsList(
		ctx,
		&tg.MessagesGetMessageReactionsListRequest{
			Peer:  InputPeerToTG(peer),
			ID:    msgID,
			Limit: limit,
		},
	)
	if err != nil {
		return nil, errors.Wrap(err, "getting reactions")
	}

	return extractReactionUsers(result), nil
}

// GetGroupMembers returns members of a channel/supergroup.
func (w *Wrapper) GetGroupMembers(
	ctx context.Context,
	peer InputPeer,
	filter string,
	limit int,
) ([]User, error) {
	if peer.Type != PeerChannel {
		return nil, ErrChannelOnly
	}

	if limit <= 0 {
		limit = defaultLimit
	}

	result, err := w.api.ChannelsGetParticipants(
		ctx,
		&tg.ChannelsGetParticipantsRequest{
			Channel: InputChannelFromPeer(peer),
			Filter:  participantFilter(filter),
			Limit:   limit,
		},
	)
	if err != nil {
		return nil, errors.Wrap(err, "getting group members")
	}

	return w.usersFromParticipants(result), nil
}

// GetContactStatuses returns online statuses of contacts.
func (w *Wrapper) GetContactStatuses(
	ctx context.Context,
) ([]ContactStatus, error) {
	result, err := w.api.ContactsGetStatuses(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "getting contact statuses")
	}

	return convertContactStatuses(result), nil
}

// PinDialog pins or unpins a dialog.
func (w *Wrapper) PinDialog(
	ctx context.Context, peer InputPeer, pinned bool,
) error {
	_, err := w.api.MessagesToggleDialogPin(
		ctx,
		&tg.MessagesToggleDialogPinRequest{
			Peer:   &tg.InputDialogPeer{Peer: InputPeerToTG(peer)},
			Pinned: pinned,
		},
	)

	return errors.Wrap(err, "toggling dialog pin")
}

// MarkDialogUnread marks a dialog as read or unread.
func (w *Wrapper) MarkDialogUnread(
	ctx context.Context, peer InputPeer, unread bool,
) error {
	_, err := w.api.MessagesMarkDialogUnread(
		ctx,
		&tg.MessagesMarkDialogUnreadRequest{
			Peer:   &tg.InputDialogPeer{Peer: InputPeerToTG(peer)},
			Unread: unread,
		},
	)

	return errors.Wrap(err, "marking dialog unread")
}

// SetSlowMode sets slowmode delay for a channel/supergroup.
func (w *Wrapper) SetSlowMode(
	ctx context.Context, peer InputPeer, seconds int,
) error {
	if peer.Type != PeerChannel {
		return ErrChannelOnly
	}

	_, err := w.api.ChannelsToggleSlowMode(
		ctx,
		&tg.ChannelsToggleSlowModeRequest{
			Channel: InputChannelFromPeer(peer),
			Seconds: seconds,
		},
	)

	return errors.Wrap(err, "setting slow mode")
}

// CreateForumTopic creates a new forum topic.
func (w *Wrapper) CreateForumTopic(
	ctx context.Context, peer InputPeer, title string, sendAs *InputPeer,
) (*ForumTopic, error) {
	randID, err := cryptoRandID()
	if err != nil {
		return nil, err
	}

	req := &tg.MessagesCreateForumTopicRequest{
		Peer:     InputPeerToTG(peer),
		Title:    title,
		RandomID: randID,
	}

	applySendAs(sendAs, req.SetSendAs)

	result, err := w.api.MessagesCreateForumTopic(ctx, req)
	if err != nil {
		return nil, errors.Wrap(err, "creating forum topic")
	}

	return topicFromUpdates(result), nil
}

// EditForumTopic edits a forum topic's title.
func (w *Wrapper) EditForumTopic(
	ctx context.Context,
	peer InputPeer,
	topicID int,
	title string,
) error {
	err := w.checkInChat(ctx, peer, topicID)
	if err != nil {
		return err
	}

	req := &tg.MessagesEditForumTopicRequest{
		Peer:    InputPeerToTG(peer),
		TopicID: topicID,
	}
	req.SetTitle(title)

	_, err = w.api.MessagesEditForumTopic(ctx, req)

	return errors.Wrap(err, "editing forum topic")
}

// AddContact adds a user to contacts.
func (w *Wrapper) AddContact(
	ctx context.Context,
	peer InputPeer,
	firstName, lastName, phone string,
) error {
	user, err := InputUserFromPeer(peer)
	if err != nil {
		return err
	}

	_, err = w.api.ContactsAddContact(
		ctx,
		&tg.ContactsAddContactRequest{
			ID:        user,
			FirstName: firstName,
			LastName:  lastName,
			Phone:     phone,
		},
	)

	return errors.Wrap(err, "adding contact")
}

// DeleteContact removes a user from contacts.
func (w *Wrapper) DeleteContact(
	ctx context.Context, peer InputPeer,
) error {
	user, err := InputUserFromPeer(peer)
	if err != nil {
		return err
	}

	_, err = w.api.ContactsDeleteContacts(
		ctx,
		[]tg.InputUserClass{user},
	)

	return errors.Wrap(err, "deleting contact")
}

// SetAdmin sets admin rights for a user in a channel.
func (w *Wrapper) SetAdmin(
	ctx context.Context,
	group, user InputPeer,
	rights AdminRights,
	rank string,
) error {
	if group.Type != PeerChannel {
		return ErrChannelOnly
	}

	userID, err := InputUserFromPeer(user)
	if err != nil {
		return err
	}

	_, err = w.api.ChannelsEditAdmin(
		ctx,
		&tg.ChannelsEditAdminRequest{
			Channel:     InputChannelFromPeer(group),
			UserID:      userID,
			AdminRights: convertAdminRights(rights),
			Rank:        rank,
		},
	)

	return errors.Wrap(err, "setting admin rights")
}

// maxDeleteHistoryRounds bounds DeleteHistory. The server deletes in
// batches and reports a positive offset while more remain; the bound ends
// one call, and repeating the call resumes the deletion. Only the sign of
// the offset is read, as TDLib and Telegram Desktop do: stopping on an
// offset that did not decrease would end every long deletion early if the
// server answers a constant one.
const maxDeleteHistoryRounds = 1000

// ErrDeleteHistoryIncomplete is returned when the server still reports
// messages to delete after maxDeleteHistoryRounds batches.
var ErrDeleteHistoryIncomplete = errors.New(
	"telegram still reported messages left to delete, so the history may be only partly deleted; " +
		"check what remains before repeating the call",
)

// ErrPartlyDone marks a batched operation that failed after its first round.
var ErrPartlyDone = errors.New(
	"earlier rounds succeeded, so this may be only partly done; check what remains before repeating the call")

// RoundError wraps the failure of a batched operation's zero-based round.
func RoundError(err error, round int, operation string) error {
	if round > 0 {
		//nolint:wrapcheck // Mark adds the sentinel category; Wrapf supplies the context.
		return errors.Mark(errors.Wrapf(err, "%s: %s", operation, ErrPartlyDone), ErrPartlyDone)
	}

	return errors.Wrap(err, operation)
}

// DeleteHistory deletes all messages in a chat.
// Only users and basic groups are supported; channels
// must use different API methods.
func (w *Wrapper) DeleteHistory(
	ctx context.Context, peer InputPeer, revoke bool,
) error {
	if peer.Type == PeerChannel {
		return ErrChannelHistory
	}

	req := &tg.MessagesDeleteHistoryRequest{
		Peer:   InputPeerToTG(peer),
		MaxID:  math.MaxInt32,
		Revoke: revoke,
	}

	for round := range maxDeleteHistoryRounds {
		result, err := w.api.MessagesDeleteHistory(ctx, req)
		if err != nil {
			return RoundError(err, round, "deleting history")
		}

		if result.Offset <= 0 {
			return nil
		}
	}

	return ErrDeleteHistoryIncomplete
}

// ClearAllDrafts clears all message drafts.
func (w *Wrapper) ClearAllDrafts(ctx context.Context) error {
	_, err := w.api.MessagesClearAllDrafts(ctx)

	return errors.Wrap(err, "clearing all drafts")
}

// dialogPageRead is one raw page of the dialog list: more says a page
// follows from next; stalled says the page was full but gave no cursor that
// advances, so the walk stops without having reached the end.
type dialogPageRead struct {
	dialogs []Dialog
	next    dialogOffset
	more    bool
	stalled bool
	// pinned says the last place on a full page is a pinned dialog.
	pinned bool
}

// afterPinnedDate is newer than any message: a request from it, which leaves
// pinned dialogs out, starts at the first unpinned one.
const afterPinnedDate = math.MaxInt32

// readDialogsPage reads the page at cursor. Without a date that is the first
// page, cut after the cursor's chat if it names one (see continueAfter).
//
// A first page whose last place is a pinned dialog (see lastDialogPlace) may
// not hold all of them, and the date of the last one says nothing about where
// the unpinned ones start. It is replaced by the whole pinned list, and the
// next page starts after that.
func (w *Wrapper) readDialogsPage(
	ctx context.Context, cursor dialogOffset, pageSize int, archived bool,
) (dialogPageRead, error) {
	if cursor.date != 0 {
		return w.requestDialogsPage(ctx, cursor, pageSize, archived)
	}

	read, err := w.requestDialogsPage(ctx, dialogOffset{peer: &tg.InputPeerEmpty{}}, pageSize, archived)
	if err != nil {
		return dialogPageRead{}, err
	}

	if read.pinned {
		pinned, pinnedErr := w.pinnedDialogs(ctx, archived)
		if pinnedErr != nil {
			return dialogPageRead{}, pinnedErr
		}

		read = dialogPageRead{
			dialogs: pinned, more: true,
			next: afterPinned(),
		}
	}

	if cursor.ref.ID != 0 {
		read.dialogs, err = afterPinnedPeer(read.dialogs, cursor.ref)
	}

	return read, err
}

// afterPinned is the cursor of the first unpinned dialog.
func afterPinned() dialogOffset {
	return dialogOffset{date: afterPinnedDate, peer: &tg.InputPeerEmpty{}}
}

// pinnedDialogs returns every pinned dialog of the main list or the archive.
func (w *Wrapper) pinnedDialogs(ctx context.Context, archived bool) ([]Dialog, error) {
	folderID := 0
	if archived {
		folderID = warmArchiveFolderID
	}

	result, err := w.api.MessagesGetPinnedDialogs(ctx, folderID)
	if err != nil {
		return nil, errors.Wrap(err, "getting pinned dialogs")
	}

	dialogs := buildDialogs(result.Dialogs, result.Messages, result.Chats, result.Users)
	w.cacheDialogPeers(dialogs)

	return inFolder(dialogs, archived), nil
}

// afterPinnedPeer returns the dialogs after peer's, which must be pinned: the
// place of an unpinned one would skip the newer dialogs above it.
func afterPinnedPeer(dialogs []Dialog, peer InputPeer) ([]Dialog, error) {
	idx := slices.IndexFunc(dialogs, func(dlg Dialog) bool {
		return dlg.Pinned && dlg.Peer.Type == peer.Type && dlg.Peer.ID == peer.ID
	})
	if idx < 0 {
		return nil, ErrDialogCursorLost
	}

	return dialogs[idx+1:], nil
}

// requestDialogsPage sends one messages.getDialogs from cursor and returns the
// converted dialogs of the folder asked for and where the list goes from there.
//
// The main list is named by an explicit folder 0, as TDLib does. Whether the
// server then leaves the archive out is not verified, so the reply is filtered
// either way.
//
// The walk ends on the RAW page, never on what survived the conversion or
// the folder filter: an archive page can hold only the main list's pinned
// dialogs and filter to nothing while archived ones follow. A reply that is
// not a slice, or a slice shorter than asked for, is the end of the list. A
// dialog without a date (its top message missing from the reply) gives no
// usable cursor, since a zero offset_date is what the first page is requested
// with (whether the server then starts over is not verified), so the next
// page starts after the last dialog that has one and repeats those behind it.
// A page with no such dialog, a cursor that did not move, which would fetch
// the same page again, and a place among the pinned dialogs are reported as
// stalled, not as the end of the list.
func (w *Wrapper) requestDialogsPage(
	ctx context.Context, cursor dialogOffset, pageSize int, archived bool,
) (dialogPageRead, error) {
	req := dialogsRequest(cursor, pageSize, archived)
	if !archived {
		req.SetFolderID(0)
	}

	result, err := w.api.MessagesGetDialogs(ctx, req)
	if err != nil {
		return dialogPageRead{}, errors.Wrap(err, "getting dialogs")
	}

	page := extractDialogs(result)
	w.cacheDialogPeers(page)
	page = inFolder(page, archived)

	slice, ok := result.(*tg.MessagesDialogsSlice)
	if !ok || len(slice.Dialogs) < pageSize {
		return dialogPageRead{dialogs: page}, nil
	}

	next := w.lastDialogPlace(slice)
	if !next.advancesFrom(cursor) {
		return dialogPageRead{dialogs: page, stalled: true, pinned: next.pinned}, nil
	}

	return dialogPageRead{dialogs: page, next: next, more: true}, nil
}

// dialogOffsetOf returns the cursor opts carries.
func (w *Wrapper) dialogOffsetOf(opts *DialogOpts) dialogOffset {
	cursor := dialogOffset{date: opts.OffsetDate, id: opts.OffsetID, peer: w.dialogsOffsetPeer(opts.OffsetPeer)}
	if opts.OffsetPeer != nil {
		cursor.ref = *opts.OffsetPeer
	}

	return cursor
}

// dialogsOffsetPeer turns the cursor peer into the request's offset_peer,
// taking a missing access hash from the cache, the way nextDialogOffset
// builds it: a user or channel with no hash anywhere is InputPeerEmpty. No
// peer is InputPeerEmpty too, the first page.
func (w *Wrapper) dialogsOffsetPeer(peer *InputPeer) tg.InputPeerClass {
	if peer == nil {
		return &tg.InputPeerEmpty{}
	}

	if peer.AccessHash == 0 && peer.Type != PeerChat {
		if cached, hit := w.cache.Lookup(peer.Type, peer.ID); hit {
			return InputPeerToTG(cached)
		}

		return &tg.InputPeerEmpty{}
	}

	return InputPeerToTG(*peer)
}

// finalizeAlbumMedia uploads one album item and finalizes it through
// messages.uploadMedia, returning referenced InputMedia usable inside
// messages.sendMultiMedia. Freshly-uploaded media passed straight to
// sendMultiMedia is rejected with MEDIA_INVALID, so each item must be
// finalized first.
func (w *Wrapper) finalizeAlbumMedia(
	ctx context.Context, peer tg.InputPeerClass, path string, visual bool, progress TransferProgress,
) (tg.InputMediaClass, error) {
	file, err := w.uploaderFor(progress).FromPath(ctx, path)
	if err != nil {
		return nil, errors.Wrap(err, "uploading file")
	}

	res, err := w.api.MessagesUploadMedia(ctx, &tg.MessagesUploadMediaRequest{
		Peer:  peer,
		Media: uploadedAlbumMedia(file, path, visual),
	})
	if err != nil {
		return nil, errors.Wrap(err, "finalizing media")
	}

	return inputMediaFromUploaded(res)
}

// uploadProgress adapts a TransferProgress callback to the gotd uploader's
// Progress interface.
type uploadProgress struct {
	cb TransferProgress
}

func (p uploadProgress) Chunk(ctx context.Context, state uploader.ProgressState) error {
	p.cb(ctx, state.Uploaded, state.Total)

	return nil
}

// uploaderFor returns an uploader that reports byte-level progress through cb.
// With no callback it returns the shared uploader; otherwise it builds a fresh
// one, since uploader.WithProgress mutates its receiver and the shared uploader
// must stay callback-free for concurrent uploads.
func (w *Wrapper) uploaderFor(cb TransferProgress) *uploader.Uploader {
	if cb == nil {
		return w.up
	}

	return uploader.NewUploader(w.api).WithProgress(uploadProgress{cb: cb})
}

// albumSizing holds per-item byte sizes and their sum for aggregate progress.
type albumSizing struct {
	sizes []int64
	total int64
}

// albumSizes stats each path, returning per-item sizes and their sum, used to
// report aggregate album upload progress. Files that cannot be stat'd count as
// zero.
func albumSizes(paths []string) albumSizing {
	out := albumSizing{sizes: make([]int64, len(paths))}

	for idx, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}

		out.sizes[idx] = info.Size()
		out.total += info.Size()
	}

	return out
}

// albumItemProgress wraps the album-level callback so a single item reports its
// bytes offset by the bytes already uploaded by earlier items, against the
// album's grand total. Returns nil when there is no callback.
func albumItemProgress(callback TransferProgress, base, grand int64) TransferProgress {
	if callback == nil {
		return nil
	}

	return func(ctx context.Context, uploaded, _ int64) {
		// Clamp to the grand total: a file that could not be stat'd counts as
		// zero bytes in `grand` yet still uploads real bytes, which would
		// otherwise push the reported progress past 100%.
		callback(ctx, min(base+uploaded, grand), grand)
	}
}

// serverConfig returns the cached help.getConfig snapshot, fetching once on
// first need. After the first successful fetch the cache is read lock-free
// via atomic.Pointer. Concurrent first callers are deduped via singleflight,
// so the wire call happens at most once even under thundering-herd. Errors
// are not cached: transient API failures retry on the next call.
func (w *Wrapper) serverConfig(ctx context.Context) (*cachedServerConfig, error) {
	if cached := w.cfg.Load(); cached != nil {
		return cached, nil
	}

	val, err, _ := w.cfgSF.Do("config", func() (any, error) {
		if cached := w.cfg.Load(); cached != nil {
			return cached, nil
		}

		raw, err := w.api.HelpGetConfig(ctx)
		if err != nil {
			return nil, errors.Wrap(err, "fetching help.getConfig")
		}

		snapshot := &cachedServerConfig{
			messageLengthMax: raw.MessageLengthMax,
			captionLengthMax: raw.CaptionLengthMax,
		}
		w.cfg.Store(snapshot)

		return snapshot, nil
	})
	if err != nil {
		return nil, errors.Wrap(err, "loading server config")
	}

	return val.(*cachedServerConfig), nil //nolint:forcetypeassert // Do() callback always returns *cachedServerConfig.
}

// resolveByID fetches the access hash for a numeric peer ID the cache does
// not know, straight from the server.
//
// Channels have a direct lookup: channels.getChannels accepts
// access_hash=0 and answers with the real object for any channel this
// account may address — one round trip, and authoritative in a way no
// local cache is.
//
// Users other than the account itself have none. users.getUsers rejects a
// zero access hash (PEER_ID_INVALID) even for a user this account has an
// open dialog with, and so does messages.getPeerDialogs, so the dialog list
// is the only client-side source of their hash. It costs a full paginated scan,
// hence the throttle inside warmDialogsCache; a miss unlatches it so the
// next call rescans rather than answering from a stale scan.
//
// A lookup failure normally reads as "no hash for this ID" and leaves the
// caller with the hash-0 fallback, but an operational failure must NOT: a
// cancelled context or an exhausted FLOOD_WAIT says nothing about the peer,
// and swallowing it would hide the actionable error behind a second doomed
// request. Those propagate.
func (w *Wrapper) resolveByID(ctx context.Context, peer InputPeer) (InputPeer, bool, error) {
	switch peer.Type {
	case PeerChannel:
		err := w.fetchChannelByID(ctx, peer.ID)
		if err != nil {
			return InputPeer{}, false, err
		}

	case PeerUser:
		return w.resolveUserByID(ctx, peer.ID)

	case PeerChat:
		// Basic groups carry no access hash by design.
		return InputPeer{}, false, nil
	}

	cached, hit := w.cache.Lookup(peer.Type, peer.ID)

	return cached, hit, nil
}

func (w *Wrapper) resolveUserByID(ctx context.Context, userID int64) (InputPeer, bool, error) {
	self, err := w.selfPeer(ctx)
	if err != nil {
		return InputPeer{}, false, err
	}

	if self.ID == userID && self.AccessHash != 0 {
		return self, true, nil
	}

	// Whether the answer below rests on a scan this call did NOT run.
	stale := w.warmThrottled()

	// Whatever pages did land are cached, so a failed scan matters only when
	// the user is not among them.
	err = w.warmDialogsCache(ctx)
	if _, hit := w.cache.Lookup(PeerUser, userID); !hit && operational(ctx, err) {
		return InputPeer{}, false, err
	}

	cached, hit := w.cache.Lookup(PeerUser, userID)

	// A miss drawn from a scan the throttle skipped proves nothing — a user
	// first messaged on another device since would stay unresolvable for the
	// rest of the window — so unlatch and let the retry rescan. A miss from
	// a scan that DID run this call is as good an answer as the dialog list
	// can give, and unlatching there would make every repeat of the same
	// unknown ID pay for a full scan.
	if !hit && stale {
		w.warmedAt.Store(0)
	}

	return cached, hit, nil
}

// selfPeer returns the account's own user, keeping the first answer that
// holds it. inputUserSelf needs no access hash, so naming the own ID needs no
// dialog scan. It returns the zero peer when the answer holds none, and an error
// only for an operational failure.
func (w *Wrapper) selfPeer(ctx context.Context) (InputPeer, error) {
	if self := w.self.Load(); self != nil {
		return *self, nil
	}

	users, err := w.api.UsersGetUsers(ctx, []tg.InputUserClass{&tg.InputUserSelf{}})
	if operational(ctx, err) {
		return InputPeer{}, errors.Wrap(err, "identifying the account")
	}

	for _, entry := range users {
		if user, ok := entry.(*tg.User); ok && user.Self {
			self := peerOfUser(user)
			w.self.Store(&self)

			return self, nil
		}
	}

	return InputPeer{}, nil
}

// fetchChannelByID caches the channel's access hash, asking the server for
// it by ID alone. Racing callers collapse onto one request: without that,
// every concurrent cold miss on the same channel issues its own, and the
// dialog warm this replaced was singleflighted for exactly that reason.
func (w *Wrapper) fetchChannelByID(ctx context.Context, channelID int64) error {
	fetch := func(ctx context.Context) error {
		// A caller that queued behind a lookup which has since finished
		// would otherwise repeat it — the same redundancy the warm avoids
		// by rechecking its throttle here.
		if _, hit := w.cache.Lookup(PeerChannel, channelID); hit {
			return nil
		}

		chats, err := w.api.ChannelsGetChannels(ctx, []tg.InputChannelClass{
			&tg.InputChannel{ChannelID: channelID},
		})
		if err != nil {
			return err //nolint:wrapcheck // classified by the caller, not surfaced raw.
		}

		w.cachePeersOf(chats.GetChats(), nil)

		return nil
	}

	err := w.shared(ctx, "channel:"+strconv.FormatInt(channelID, 10), fetch)
	if operational(ctx, err) {
		return errors.Wrap(err, "resolving channel")
	}

	return nil
}

// shared is sharedCall over the wrapper's own lookups.
func (w *Wrapper) shared(ctx context.Context, key string, call func(context.Context) error) error {
	return sharedCall(ctx, &w.warmSF, key, call)
}

// sharedCall collapses racing callers of the same key onto one call while
// keeping each caller's OWN context authoritative. singleflight hands the
// leader's context to the shared call and its error to every waiter, which
// crosses two callers' lifetimes in both directions: a waiter whose request
// was abandoned would keep waiting on a leader that may be slow (a full
// dialog warm), and a waiter that is still very much alive would inherit
// the leader's cancellation as if the SERVER had refused it — the exact
// false verdict this resolver exists to stop giving. So a dead context
// stops waiting, and a leader's cancellation is retried on the waiter's own
// context rather than reported as an answer about the peer.
func sharedCall(ctx context.Context, group *singleflight.Group, key string, call func(context.Context) error) error {
	var err error

	// Two attempts: ours, plus one more for a leader cancelled under us.
	// The retry goes back THROUGH the singleflight rather than around it,
	// so several waiters orphaned by the same leader collapse onto one
	// retry instead of each issuing its own. Only Canceled reads as that:
	// tool calls carry no deadline, so DeadlineExceeded under a live
	// context is one of gotd's own timeouts (the request deadline, a DC
	// migration), and a retry would wait it out a second time.
	for range 2 {
		result := group.DoChan(key, func() (any, error) {
			return nil, call(ctx)
		})

		select {
		case <-ctx.Done():
			return ctx.Err() //nolint:wrapcheck // the caller classifies it.
		case shared := <-result:
			err = shared.Err
		}

		if err == nil || ctx.Err() != nil || !errors.Is(err, context.Canceled) {
			return err
		}
	}

	return err
}

func isContextError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// operational reports whether a resolution failure describes the CONNECTION
// rather than the peer. A refusal ("this account cannot address that ID") is
// the answer to the lookup and leaves the hash-0 fallback in place; a dead
// context or a FLOOD_WAIT that outlived its retries is not, and hiding it
// would cost the caller a second request that fails the same way with a
// vaguer message.
//
// A cancellation counts whether it is the CALLER's or one inherited from a
// shared call whose own caller went away: `shared` retries the latter once,
// and if that retry is cancelled too, reporting it as a peer refusal would
// blame the peer for a lifetime problem.
func operational(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}

	if ctx.Err() != nil || isContextError(err) {
		return true
	}

	_, flood := tgerr.AsFloodWait(err)

	return flood
}

// warmDialogsCache paginates the full dialog list once per throttle window
// to populate the peer cache with access hashes for all joined chats. It is
// the only client-side source of a USER's access hash, so a cold numeric
// user lookup goes through it. Peers cached by pages that did succeed still
// help — ResolvePeer consults the cache afterwards either way, so a partial
// scan never loses ground and a failed one needs no report.
//
// Concurrency: `shared` collapses racing callers onto ONE warm, so a caller
// that arrives while a warm is in flight WAITS for it and then observes the
// same populated cache rather than a premature miss — but only for as long
// as its own context lives, since a warm is the slowest call here and an
// abandoned request must not ride it. The completion stamp is written only
// AFTER a warm succeeds (like serverConfig); a failed or capped warm is held
// by recordWarm instead, and lookups get its error until the retry is due.
func (w *Wrapper) warmDialogsCache(ctx context.Context) error {
	if settled, err := w.warmSettled(); settled {
		return errors.Wrap(err, "warming dialog cache")
	}

	err := w.shared(ctx, "dialogs", func(ctx context.Context) error {
		// A warm that a racing caller just finished makes ours redundant.
		if settled, err := w.warmSettled(); settled {
			return err
		}

		capped, err := w.paginateWarmDialogs(ctx)
		w.recordWarm(ctx, capped, err)

		return err
	})

	return errors.Wrap(err, "warming dialog cache")
}

// warmSettled reports whether no scan is due: the last one completed within
// the throttle window, or it failed and its retry is not due, in which case
// the error is that failure.
func (w *Wrapper) warmSettled() (bool, error) {
	if w.warmThrottled() {
		return true, nil
	}

	now, failure := time.Now(), w.warmFailure.Load()
	if failure == nil || !now.Before(failure.retryAt) {
		return false, nil
	}

	return true, failure.answer(now)
}

// recordWarm stamps a completed warm or schedules the retry of a failed one.
// Its hold is separate from warmedAt because resolveUserByID clears that stamp
// on a throttled miss, which would let every second lookup repeat a scan that
// fails each time. A capped scan waits the whole throttle window at once: the
// next one stops at the same cap. A cancellation schedules nothing, since it
// says nothing about the dialog list.
func (w *Wrapper) recordWarm(ctx context.Context, capped bool, err error) {
	if err == nil {
		w.warmedAt.Store(time.Now().UnixNano())
		w.warmFailure.Store(nil)

		return
	}

	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return
	}

	wait := warmRetryFirst
	if last := w.warmFailure.Load(); last != nil {
		wait = min(2*last.wait, warmDialogsThrottle)
	}

	if capped {
		wait = warmDialogsThrottle
	}

	failure := holdFailure(err, wait)
	w.warmFailure.Store(&failure)
}

// warmThrottled reports whether a warm completed within the throttle
// window. The stamp is set only on success, so a set-and-recent stamp
// always follows a warm that finished.
func (w *Wrapper) warmThrottled() bool {
	prev := w.warmedAt.Load()

	return prev != 0 && time.Now().UnixNano()-prev < int64(warmDialogsThrottle)
}

// paginateWarmDialogs scans both folders. It reports whether either hit the
// scan cap apart from the error, which may be the other folder's.
func (w *Wrapper) paginateWarmDialogs(ctx context.Context) (bool, error) {
	// Scan the main list (folder 0, left implicit: the cache wants whatever
	// the server returns, archived or not) AND the archive — always both,
	// even if one fails. Only folder 1 is sure to list the archive, so a
	// main-folder failure (a page error, or the scan cap on a huge list)
	// must not skip the archive; the target may be cached there and
	// ResolvePeer's cache check would then still succeed. The first error
	// is reported unless the other folder drew a longer FLOOD_WAIT, which
	// the next scan has to wait out.
	var (
		warmErr error
		longest time.Duration
		capped  bool
	)

	for _, folderID := range []int{0, warmArchiveFolderID} {
		err := w.warmFolder(ctx, folderID)
		capped = capped || errors.Is(err, ErrDialogScanLimit)

		flood, _ := tgerr.AsFloodWait(err)
		if warmErr == nil || flood > longest {
			warmErr, longest = err, flood
		}
	}

	return capped, warmErr
}

// warmFolder paginates one peer folder into the cache. It succeeds (nil)
// only when the folder is scanned to exhaustion — the server returns a
// complete *tg.MessagesDialogs, or a page shorter than asked for with no
// place to go on from. Every other exit is an error: a page fetch that
// fails, a full page with no such place (ErrDialogScanStalled), or the
// safety bound reached with the folder still not exhausted
// (ErrDialogScanLimit) leaves the scan incomplete, and only a completed
// scan may latch the throttle — otherwise a partial view of the dialog
// list would be treated as the whole one for the rest of the window. Peers
// cached by earlier pages still help; ResolvePeer consults the cache either
// way.
func (w *Wrapper) warmFolder(ctx context.Context, folderID int) error {
	archived := folderID == warmArchiveFolderID
	cursor := dialogOffset{peer: &tg.InputPeerEmpty{}}

	for range warmDialogsMaxPages {
		result, err := w.api.MessagesGetDialogs(ctx, dialogsRequest(cursor, warmDialogsPageLimit, archived))
		if err != nil {
			return errors.Wrap(err, "fetching dialog page")
		}

		w.cacheDialogPeers(extractDialogs(result))

		slice, ok := result.(*tg.MessagesDialogsSlice)
		if !ok {
			return nil
		}

		next := w.lastDialogPlace(slice)
		if next.pinned && cursor.date == 0 {
			_, err = w.pinnedDialogs(ctx, archived)
			if err != nil {
				return err
			}

			next = afterPinned()
		}

		if next.advancesFrom(cursor) {
			cursor = next

			continue
		}

		if len(slice.Dialogs) < warmDialogsPageLimit {
			return nil
		}

		return errors.Wrapf(ErrDialogScanStalled, "folder %d", folderID)
	}

	return errors.Wrapf(ErrDialogScanLimit, "folder %d", folderID)
}

// lastDialogPlace returns the offset of the last dialog on the page that is
// dated or pinned, or a zero one. The next page repeats the dialogs after it.
func (w *Wrapper) lastDialogPlace(slice *tg.MessagesDialogsSlice) dialogOffset {
	for end := len(slice.Dialogs); end > 0; end-- {
		offset, ok := w.nextDialogOffset(&tg.MessagesDialogsSlice{Dialogs: slice.Dialogs[:end], Messages: slice.Messages})
		if ok && (offset.date != 0 || offset.pinned) {
			return offset
		}
	}

	return dialogOffset{}
}

type dialogOffset struct {
	date int
	id   int
	peer tg.InputPeerClass
	// ref is the same peer as a domain InputPeer, with the cached access
	// hash when there is one, for a cursor handed back to the caller.
	ref InputPeer
	// pinned says the cursor's dialog is one of the pinned ones.
	pinned bool
}

// advancesFrom reports whether next can be paged from and differs from cursor.
func (next dialogOffset) advancesFrom(cursor dialogOffset) bool {
	if next.date == 0 || next.pinned {
		return false
	}

	return next.date != cursor.date || next.id != cursor.id || next.peer.String() != cursor.peer.String()
}

func (w *Wrapper) nextDialogOffset(slice *tg.MessagesDialogsSlice) (dialogOffset, bool) {
	if len(slice.Dialogs) == 0 {
		return dialogOffset{}, false
	}

	last, ok := slice.Dialogs[len(slice.Dialogs)-1].(*tg.Dialog)
	if !ok || last.Peer == nil {
		return dialogOffset{}, false
	}

	peerType, peerID, typOK := peerClassTypeID(last.Peer)
	if !typOK {
		return dialogOffset{}, false
	}

	var (
		inputPeer tg.InputPeerClass = &tg.InputPeerEmpty{}
		ref                         = InputPeer{Type: peerType, ID: peerID}
	)

	if cached, hit := w.cache.Lookup(peerType, peerID); hit {
		inputPeer = InputPeerToTG(cached)
		ref = cached
	} else if peerType == PeerChat {
		inputPeer = &tg.InputPeerChat{ChatID: peerID}
	}

	return dialogOffset{
		id:     last.TopMessage,
		date:   findMessageDate(slice.Messages, last.Peer, last.TopMessage),
		peer:   inputPeer,
		ref:    ref,
		pinned: last.Pinned,
	}, true
}

func peerClassTypeID(p tg.PeerClass) (PeerType, int64, bool) {
	switch typed := p.(type) {
	case *tg.PeerUser:
		return PeerUser, typed.UserID, true
	case *tg.PeerChat:
		return PeerChat, typed.ChatID, true
	case *tg.PeerChannel:
		return PeerChannel, typed.ChannelID, true
	default:
		return 0, 0, false
	}
}

// findMessageDate returns the date of a dialog's top message. Message
// IDs are numbered per chat, so the match is on the chat as well as the
// ID, and service messages (a member joined, the group was created) count:
// they are often a quiet chat's newest message.
func findMessageDate(messages []tg.MessageClass, peer tg.PeerClass, messageID int) int {
	for _, raw := range messages {
		msg, ok := raw.AsNotEmpty()
		if ok && msg.GetID() == messageID && sameTGPeer(msg.GetPeerID(), peer) {
			return msg.GetDate()
		}
	}

	return 0
}

func sameTGPeer(left, right tg.PeerClass) bool {
	leftType, leftID, leftOK := peerClassTypeID(left)
	rightType, rightID, rightOK := peerClassTypeID(right)

	return leftOK && rightOK && leftType == rightType && leftID == rightID
}

// searchGlobalPage converts an MTProto search response into one result
// page, keeping the next_rate cursor and seeding the peer cache with
// every peer the reply names.
func (w *Wrapper) searchGlobalPage(result tg.MessagesMessagesClass) SearchGlobalPage {
	msgs, total := extractMessages(result, InputPeer{})
	page := SearchGlobalPage{Messages: msgs, Total: total}

	switch res := result.(type) {
	case *tg.MessagesMessagesSlice:
		// The documented cursor contract: when the slice carries no
		// next_rate, the next call's offset_rate is the date of the
		// last returned message.
		rate, ok := res.GetNextRate()
		if !ok && len(msgs) > 0 {
			rate = msgs[len(msgs)-1].Date
		}

		page.NextRate = rate

		w.cachePeersOf(res.Chats, res.Users)
	case *tg.MessagesMessages:
		w.cachePeersOf(res.Chats, res.Users)
	case *tg.MessagesChannelMessages:
		// The schema reserves this constructor for peer-scoped
		// requests, but seeding the cache keeps the symmetry with
		// extractMessages should the server ever answer with it.
		w.cachePeersOf(res.Chats, res.Users)
	}

	return page
}

// cacheDialogPeers stores all dialog peers with valid access hashes.
func (w *Wrapper) cacheDialogPeers(dialogs []Dialog) {
	peers := make([]InputPeer, 0, len(dialogs))

	for _, dlg := range dialogs {
		peers = append(peers, dlg.Peer)
	}

	w.cache.StoreAll(peers)
}

// sendText is SendMessage for a caller that has already read the message
// opts replies to from peer.
func (w *Wrapper) sendText(ctx context.Context, peer InputPeer, text string, opts SendOpts) (*Message, error) {
	plain, entities, err := w.formatText(ctx, text, opts.ParseMode)
	if err != nil {
		return nil, err
	}

	randID, err := cryptoRandID()
	if err != nil {
		return nil, err
	}

	req := &tg.MessagesSendMessageRequest{
		Peer:     InputPeerToTG(peer),
		Message:  plain,
		Entities: entities,
		RandomID: randID,
	}

	validErr := validateMessageLength(ctx, req.Message, w.MessageLengthMax)
	if validErr != nil {
		return nil, validErr
	}

	if reply := buildReplyTo(&opts); reply != nil {
		req.ReplyTo = reply
	}

	req.Silent = opts.Silent
	req.NoWebpage = opts.NoWebpage

	if opts.ScheduleDate > 0 {
		req.SetScheduleDate(opts.ScheduleDate)
	}

	applySendAs(opts.SendAs, req.SetSendAs)

	result, err := w.api.MessagesSendMessage(ctx, req)
	if err != nil {
		return nil, errors.Wrap(err, "sending message")
	}

	return echoOrSubmitted(messageFromUpdate(result, peer, randID, req.Entities), 0, req.Entities), nil
}

func (w *Wrapper) getRawMessage(ctx context.Context, peer InputPeer, msgID int) (*tg.Message, error) {
	found, err := w.getAnyMessage(ctx, peer, msgID)
	if err != nil {
		return nil, err
	}

	msg, ok := found.(*tg.Message)
	if !ok {
		return nil, errMessageNotFound
	}

	return msg, nil
}

// getMessageMedia is what the media tools read from a message.
func (w *Wrapper) getMessageMedia(ctx context.Context, peer InputPeer, msgID int) (tg.MessageMediaClass, error) {
	found, err := w.getAnyMessage(ctx, peer, msgID)
	if err != nil {
		return nil, err
	}

	return messageMedia(found), nil
}

// getAnyMessage reads one message of peer, a service message included.
func (w *Wrapper) getAnyMessage(ctx context.Context, peer InputPeer, msgID int) (tg.NotEmptyMessage, error) {
	inputIDs := []tg.InputMessageClass{&tg.InputMessageID{ID: msgID}}

	var (
		result tg.MessagesMessagesClass
		err    error
	)

	if peer.Type == PeerChannel {
		result, err = w.api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
			Channel: InputChannelFromPeer(peer),
			ID:      inputIDs,
		})
	} else {
		result, err = w.api.MessagesGetMessages(ctx, inputIDs)
	}

	if err != nil {
		return nil, errors.Wrap(err, "fetching message")
	}

	return firstRawMessage(result, peer)
}

// captionBeforeUpload formats a caption, and refuses a media send that cannot
// succeed while nothing has been uploaded for it yet.
func (w *Wrapper) captionBeforeUpload(
	ctx context.Context, peer InputPeer, caption string, opts SendOpts,
) (string, []tg.MessageEntityClass, error) {
	plain, entities, err := w.formatText(ctx, caption, opts.ParseMode)
	if err != nil {
		return "", nil, err
	}

	err = validateCaptionLength(ctx, plain, w.CaptionLengthMax)
	if err != nil {
		return "", nil, err
	}

	return plain, entities, w.checkInChat(ctx, peer, opts.TopicID, opts.ReplyTo)
}

// checkInChat refuses with ErrMessageNotInChat if one of the IDs names a
// message of another chat, at the cost of one request for the lot. Naming the
// peer in the request is not enough: outside channels Telegram has been seen
// to act on the ID alone. An ID that names no message passes, for Telegram to
// answer; one that is not positive names nothing and is not asked about.
func (w *Wrapper) checkInChat(ctx context.Context, peer InputPeer, ids ...int) error {
	ids = slices.DeleteFunc(ids, func(id int) bool { return id <= 0 })
	if peer.Type == PeerChannel || len(ids) == 0 {
		return nil
	}

	_, err := w.idsInChat(ctx, peer, ids)

	return err
}

// refuseForeignPage is checkInChat for a thread read, which it judges by the
// messages that came back instead of asking first: a polling caller reads in
// a loop, and each read would cost a second request. A page
// with no messages passes, so the total Telegram reports beside it can still
// be that of a thread in another chat. A channel post's comments do come from
// another peer, the linked discussion group.
func refuseForeignPage(result tg.MessagesMessagesClass, peer InputPeer) error {
	if peer.Type == PeerChannel {
		return nil
	}

	return refuseForeign(rawHistoryMessages(result), peer)
}

func refuseForeign(raw []tg.MessageClass, peer InputPeer) error {
	for _, entry := range raw {
		msg, ok := entry.AsNotEmpty()
		if ok && !isPeer(extractPeerID(msg.GetPeerID()), peer) {
			return errors.Wrapf(ErrMessageNotInChat, "message %d", msg.GetID())
		}
	}

	return nil
}

// idsInChat returns the IDs that name a message of peer, service messages
// included, leaving out those that name no message at all, and refuses the
// lot with ErrMessageNotInChat if one names a message of another chat.
// Checking before acting does not race: a message never changes chats.
func (w *Wrapper) idsInChat(ctx context.Context, peer InputPeer, ids []int) ([]int, error) {
	inputIDs := make([]tg.InputMessageClass, len(ids))
	for idx, msgID := range ids {
		inputIDs[idx] = &tg.InputMessageID{ID: msgID}
	}

	result, err := w.api.MessagesGetMessages(ctx, inputIDs)
	if err != nil {
		return nil, errors.Wrap(err, "reading the messages by ID")
	}

	raw := rawHistoryMessages(result)

	err = refuseForeign(raw, peer)
	if err != nil {
		return nil, err
	}

	kept := make([]int, 0, len(ids))

	for _, entry := range raw {
		if msg, ok := entry.AsNotEmpty(); ok {
			kept = append(kept, msg.GetID())
		}
	}

	return kept, nil
}
