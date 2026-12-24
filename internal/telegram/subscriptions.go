package telegram

import (
	"context"
	"sync"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tg"
)

// ResourceUpdater is the minimal slice of the MCP server the subscription
// broker needs to push a resource-updated notification. Keeping it local means
// internal/telegram carries no dependency on the MCP SDK; the daemon wires an
// adapter over *mcp.Server.
type ResourceUpdater interface {
	ResourceUpdated(ctx context.Context, uri string) error
}

// subscriptionKey identifies a watched chat by peer identity. Access hash is
// deliberately excluded: an incoming update's peer and the subscribed peer are
// the same chat iff their (type, id) match, regardless of which access hash
// each was resolved through.
type subscriptionKey struct {
	peerType PeerType
	peerID   int64
}

// subscription is what one session holds on one URI: a resources/subscribe,
// any number of open subscriptions/listen requests, or both.
type subscription struct {
	plain   bool
	listens int
}

// SubscriptionBroker maps incoming Telegram messages to the MCP resource URIs
// that watch their chat, and pushes a resources/updated notification for each
// match. It is process-global shared state — the headless daemon serves many
// MCP sessions from one update goroutine — so every method is safe for
// concurrent use.
//
// Bookkeeping mirrors the MCP SDK, which gates delivery by the LITERAL URI a
// client subscribed with (not by peer) and tracks a SET of sessions per URI. So
// the broker tracks the same: the set of subscribing sessions per URI, which
// peer currently triggers each URI, and a peer→URIs reverse index for message
// lookup. Keying by URI (not peer) keeps it correct when several URI spellings
// resolve to one chat and when a URI's @username is reassigned to a different
// chat. Keying subscribers by SESSION (not a plain count) makes Watch and
// Unwatch idempotent per session: the SDK calls the handlers before checking its
// own registry, so a duplicate subscribe or an unmatched unsubscribe from
// another session must not skew a shared watch.
//
// A session that ends while still subscribed is removed with UnwatchSession,
// which the caller runs: only the caller can tell that a session has ended.
type SubscriptionBroker struct {
	mu sync.Mutex
	// subscribers holds each session's subscription per exact URI, mirroring the
	// SDK's own per-URI session registry. A URI is watched while its set is
	// non-empty. Session identity is an opaque comparable token (the daemon
	// passes *mcp.ServerSession); the broker only ever compares it.
	subscribers map[string]map[any]subscription
	// owner records which peer's messages currently trigger each URI. The latest
	// resolution wins, so a URI whose @username was reassigned to another chat
	// fires for the new peer only.
	owner map[string]subscriptionKey
	// peerURIs is the reverse index — the set of URIs a given peer triggers —
	// used to find the watchers when a message arrives.
	peerURIs map[subscriptionKey]map[string]struct{}
	// sessions holds every session that has watched anything since
	// UnwatchSession last forgot it, whether or not it still watches.
	sessions map[any]struct{}
	notifier ResourceUpdater
	// listeners are in-process waiters (tg_messages_wait) woken by a new
	// message in a peer. Each channel has a one-slot buffer and is signalled
	// without blocking, so a waiter that has not yet drained a wake-up loses
	// nothing: one pending signal already means "look again".
	listeners map[subscriptionKey]map[chan struct{}]struct{}
}

// NewSubscriptionBroker creates an empty broker with no notifier wired yet.
func NewSubscriptionBroker() *SubscriptionBroker {
	return &SubscriptionBroker{
		subscribers: make(map[string]map[any]subscription),
		owner:       make(map[string]subscriptionKey),
		peerURIs:    make(map[subscriptionKey]map[string]struct{}),
		sessions:    make(map[any]struct{}),
		listeners:   make(map[subscriptionKey]map[chan struct{}]struct{}),
	}
}

// SetNotifier wires the sink that receives resource-updated URIs. The server is
// built after the update dispatcher is registered, so the notifier arrives after
// construction rather than in NewSubscriptionBroker.
func (b *SubscriptionBroker) SetNotifier(notifier ResourceUpdater) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.notifier = notifier
}

// Watch registers one session's subscription to a chat under a specific exact
// URI. A peer may be watched under several distinct URIs at once, and each is
// notified, because the SDK fans out by the literal subscribed string. Repeated
// Watches by the same session under the same URI are idempotent. A peer with no
// ID (the absent sentinel) is ignored.
//
// If the URI currently triggers a different peer — a mapping from an earlier
// subscribe, now that the same @username resolves elsewhere — the trigger is
// moved to the new peer so old-peer messages no longer fire it; the URI's
// subscriber set is preserved across the move.
//
// Watch reports whether this is the session's first watch since UnwatchSession
// last forgot it: the caller's cue to run UnwatchSession once the session ends.
// A Watch that lands after that prune reports true again, so it cannot leave an
// entry nothing removes.
func (b *SubscriptionBroker) Watch(session any, peer InputPeer, uri string) bool {
	return b.watch(session, peer, uri, false)
}

// WatchListen is Watch for one subscriptions/listen request. A session may hold
// several on a URI, and each is ended by its own UnwatchListen.
func (b *SubscriptionBroker) WatchListen(session any, peer InputPeer, uri string) bool {
	return b.watch(session, peer, uri, true)
}

// Unwatch drops one session's subscription to a URI, listens included, as an
// unsubscribe does in the SDK's registry. It removes the watch when its
// last subscriber leaves. It is keyed by URI alone — the SDK tracks sessions per
// URI, so unsubscribe needs no peer and never resolves one. An Unwatch from a
// session that never subscribed to this URI (an unmatched unsubscribe) is a
// no-op, so one client cannot drop another's watch.
func (b *SubscriptionBroker) Unwatch(session any, uri string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.drop(session, uri)
}

// UnwatchListen ends one of a session's listens on a URI. The watch stays while
// the session holds another listen or a resources/subscribe on it.
func (b *SubscriptionBroker) UnwatchListen(session any, uri string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	held, ok := b.subscribers[uri][session]
	if !ok {
		return
	}

	held.listens--
	if held.plain || held.listens > 0 {
		b.subscribers[uri][session] = held

		return
	}

	b.drop(session, uri)
}

// UnwatchSession drops every watch a session holds and forgets the session, for
// a session that has ended.
func (b *SubscriptionBroker) UnwatchSession(session any) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for uri := range b.subscribers {
		b.drop(session, uri)
	}

	delete(b.sessions, session)
}

// HandleNewMessage satisfies tg.NewMessageHandler: it routes a DM/basic-group
// update to any watching resource. updateShortMessage/updateShortChatMessage
// upconvert to this update WITH a proper PeerID.
func (b *SubscriptionBroker) HandleNewMessage(
	ctx context.Context, _ tg.Entities, update *tg.UpdateNewMessage,
) error {
	if b == nil || update == nil {
		return nil
	}

	return b.dispatch(ctx, update.Message)
}

// HandleNewChannelMessage satisfies tg.NewChannelMessageHandler: it routes a
// channel/supergroup update to any watching resource.
func (b *SubscriptionBroker) HandleNewChannelMessage(
	ctx context.Context, _ tg.Entities, update *tg.UpdateNewChannelMessage,
) error {
	if b == nil || update == nil {
		return nil
	}

	return b.dispatch(ctx, update.Message)
}

// Listener is one in-process waiter on a peer: Signal receives a value
// whenever a new message arrives there, and Stop releases it. Signal is never
// closed.
type Listener struct {
	Signal <-chan struct{}
	Stop   func()
}

// Listen starts listening for new messages in peer. A peer with no ID never
// signals.
//
// The self-send echo carries no peer (see messagePeer), so a message this
// server sends does not wake its own listeners; one sent from another device
// does.
func (b *SubscriptionBroker) Listen(peer InputPeer) Listener {
	wake := make(chan struct{}, 1)
	key := subscriptionKey{peerType: peer.Type, peerID: peer.ID}

	b.mu.Lock()
	defer b.mu.Unlock()

	set := b.listeners[key]
	if set == nil {
		set = make(map[chan struct{}]struct{})
		b.listeners[key] = set
	}

	set[wake] = struct{}{}

	return Listener{Signal: wake, Stop: func() { b.stopListening(key, wake) }}
}

// watch records the hold listen selects: one more listen, or the plain one.
func (b *SubscriptionBroker) watch(session any, peer InputPeer, uri string, listen bool) bool {
	if peer.ID == 0 {
		return false
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	key := subscriptionKey{peerType: peer.Type, peerID: peer.ID}

	if prev, ok := b.owner[uri]; ok && prev != key {
		b.detach(prev, uri)
	}

	b.attach(key, uri)
	b.owner[uri] = key

	subs := b.subscribers[uri]
	if subs == nil {
		subs = make(map[any]subscription)
		b.subscribers[uri] = subs
	}

	held := subs[session]
	if listen {
		held.listens++
	} else {
		held.plain = true
	}

	subs[session] = held

	if _, seen := b.sessions[session]; seen {
		return false
	}

	b.sessions[session] = struct{}{}

	return true
}

// drop removes a session from a URI's subscribers, and the URI's watch with its
// last subscriber. The caller must hold b.mu.
func (b *SubscriptionBroker) drop(session any, uri string) {
	subs, ok := b.subscribers[uri]
	if !ok {
		return
	}

	if _, ok := subs[session]; !ok {
		return
	}

	delete(subs, session)

	if len(subs) > 0 {
		return
	}

	delete(b.subscribers, uri)

	if key, ok := b.owner[uri]; ok {
		b.detach(key, uri)
		delete(b.owner, uri)
	}
}

// attach adds a URI to a peer's trigger set. The caller must hold b.mu.
func (b *SubscriptionBroker) attach(key subscriptionKey, uri string) {
	uris := b.peerURIs[key]
	if uris == nil {
		uris = make(map[string]struct{})
		b.peerURIs[key] = uris
	}

	uris[uri] = struct{}{}
}

// detach removes a URI from a peer's trigger set, dropping the peer entry when
// its last URI goes. The caller must hold b.mu.
func (b *SubscriptionBroker) detach(key subscriptionKey, uri string) {
	uris := b.peerURIs[key]
	delete(uris, uri)

	if len(uris) == 0 {
		delete(b.peerURIs, key)
	}
}

// dispatch resolves the message's peer to the URIs watching it and calls the
// notifier for each, OUTSIDE the lock so concurrent Watch/Unwatch calls are not
// blocked. This does NOT protect the caller's goroutine: dispatch runs on the
// caller's stack (in the daemon, gotd's single update-read loop), so the notifier
// itself must be non-blocking or a slow client would stall update processing for
// everyone — the daemon's resourceUpdater hands each push to a goroutine for
// exactly that reason. Every watching URI is notified because the SDK fans out by
// the literal subscribed string. The first push error is returned after all URIs
// are attempted, so one bad URI does not skip the rest (inert in the daemon,
// where the async notifier always returns nil).
func (b *SubscriptionBroker) dispatch(ctx context.Context, msg tg.MessageClass) error {
	b.wake(messagePeer(msg))

	uris, notifier := b.lookup(msg)
	if notifier == nil {
		return nil
	}

	var firstErr error

	for _, uri := range uris {
		err := notifier.ResourceUpdated(ctx, uri)
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	return errors.Wrap(firstErr, "pushing resource update")
}

// lookup snapshots the watching URIs and the notifier for a message's peer under
// the lock. It returns a nil notifier when the message carries no resolvable
// peer, no resource watches that peer, or no notifier is wired yet.
func (b *SubscriptionBroker) lookup(msg tg.MessageClass) ([]string, ResourceUpdater) {
	peer := messagePeer(msg)
	if peer.ID == 0 {
		return nil, nil
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	uris, ok := b.peerURIs[subscriptionKey{peerType: peer.Type, peerID: peer.ID}]
	if !ok || len(uris) == 0 {
		return nil, nil
	}

	out := make([]string, 0, len(uris))
	for uri := range uris {
		out = append(out, uri)
	}

	return out, b.notifier
}

// messagePeer extracts the destination peer of a message update. A MessageEmpty
// (AsNotEmpty reports ok=false) or a message with a nil/unknown PeerID yields the
// absent-sentinel {ID: 0} — the self-send echo shape, which carries no peer.
func messagePeer(msg tg.MessageClass) InputPeer {
	if msg == nil {
		return InputPeer{}
	}

	notEmpty, ok := msg.AsNotEmpty()
	if !ok {
		return InputPeer{}
	}

	return extractPeerID(notEmpty.GetPeerID())
}

func (b *SubscriptionBroker) stopListening(key subscriptionKey, signal chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()

	set := b.listeners[key]
	delete(set, signal)

	if len(set) == 0 {
		delete(b.listeners, key)
	}
}

// wake signals every listener of peer without blocking.
func (b *SubscriptionBroker) wake(peer InputPeer) {
	if peer.ID == 0 {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	for signal := range b.listeners[subscriptionKey{peerType: peer.Type, peerID: peer.ID}] {
		select {
		case signal <- struct{}{}:
		default:
		}
	}
}
