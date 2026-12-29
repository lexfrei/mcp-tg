package telegram

import (
	"context"
	"sync"

	"github.com/gotd/td/tg"
)

// maxCacheEntries bounds each generation of each budget of the peer cache.
// On overflow a budget ROTATES rather than clears: the current generation is
// demoted to a fallback and a fresh generation starts, so entries written just
// before the overflow survive one more generation instead of being wiped.
// A single dialog warm inserts at most warmDialogsMaxPages *
// warmDialogsPageLimit * 2 folders = 10000 peers, well under this bound, so a
// warm triggers at most one rotation and its freshly-cached target is always
// still readable (in the fresh generation or the fallback) when ResolvePeer
// looks it up. Memory is bounded to two generations per budget.
const maxCacheEntries = 30000

// peerKey uniquely identifies a peer by type and ID.
// Necessary because User ID=123 and Channel ID=123 are different entities.
type peerKey struct {
	typ PeerType
	id  int64
}

// PeerCache stores resolved peers with their access hashes for reuse.
//
// It keeps two budgets. Store and StoreAll take what a lookup went out to
// find: the dialog list, the contacts, a username. StoreSeen takes peers that
// merely came along in a reply or an update. A busy account sees far more of
// the second kind, and a dialog they pushed out would stay unresolvable until
// the next full scan.
type PeerCache struct {
	mut   sync.RWMutex
	found peerGenerations
	seen  peerGenerations
}

// NewPeerCache creates an empty peer cache.
func NewPeerCache() *PeerCache {
	return &PeerCache{found: newPeerGenerations(), seen: newPeerGenerations()}
}

// Store saves a peer in the cache. Peers with AccessHash=0 are ignored
// to prevent overwriting previously cached valid access hashes.
func (cache *PeerCache) Store(peer InputPeer) {
	cache.StoreAll([]InputPeer{peer})
}

// StoreAll saves multiple peers in the cache, skipping those
// with AccessHash=0.
func (cache *PeerCache) StoreAll(peers []InputPeer) {
	cache.mut.Lock()
	defer cache.mut.Unlock()

	for _, peer := range peers {
		if peer.AccessHash != 0 {
			cache.found.entries[keyOf(peer)] = peer
		}
	}

	cache.found.rotateIfNeeded()
}

// StoreSeen saves peers a reply or an update mentioned, skipping those with
// AccessHash=0. It never evicts what Store and StoreAll saved.
func (cache *PeerCache) StoreSeen(peers []InputPeer) {
	cache.mut.Lock()
	defer cache.mut.Unlock()

	for _, peer := range peers {
		if peer.AccessHash != 0 && !cache.found.replace(peer) {
			cache.seen.entries[keyOf(peer)] = peer
		}
	}

	cache.seen.rotateIfNeeded()
}

// HandleUpdate satisfies tg.BeforeHandler: it saves the users and channels an
// update came with. A private message can arrive in a short form that names its
// sender by ID alone, and then there is nothing to save.
func (cache *PeerCache) HandleUpdate(_ context.Context, entities tg.Entities, _ tg.UpdateClass) error {
	peers := make([]InputPeer, 0, len(entities.Users)+len(entities.Channels))

	for _, user := range entities.Users {
		peers = append(peers, peerOfUser(user))
	}

	for _, channel := range entities.Channels {
		peers = append(peers, peerOfChannel(channel))
	}

	cache.StoreSeen(peers)

	return nil
}

// Lookup returns a cached peer by type and ID if available.
func (cache *PeerCache) Lookup(typ PeerType, peerID int64) (InputPeer, bool) {
	key := peerKey{typ: typ, id: peerID}

	cache.mut.RLock()
	defer cache.mut.RUnlock()

	if peer, found := cache.found.lookup(key); found {
		return peer, true
	}

	return cache.seen.lookup(key)
}

func keyOf(peer InputPeer) peerKey {
	return peerKey{typ: peer.Type, id: peer.ID}
}

// peerGenerations bounds memory with a two-generation scheme: when the
// current generation exceeds maxCacheEntries it is demoted to a
// fallback and a fresh one starts, so a burst of inserts (a dialog warm)
// never evicts the very entries it just wrote.
type peerGenerations struct {
	entries map[peerKey]InputPeer
	prev    map[peerKey]InputPeer
}

func newPeerGenerations() peerGenerations {
	return peerGenerations{entries: make(map[peerKey]InputPeer)}
}

// lookup checks the current generation first, then the fallback, so an entry
// a recent rotation demoted is still found.
func (gens *peerGenerations) lookup(key peerKey) (InputPeer, bool) {
	if peer, found := gens.entries[key]; found {
		return peer, true
	}

	peer, found := gens.prev[key]

	return peer, found
}

// replace updates a peer already held, in the generation that holds it:
// moving it to the current one could cause a rotation.
func (gens *peerGenerations) replace(peer InputPeer) bool {
	key := keyOf(peer)

	for _, gen := range []map[peerKey]InputPeer{gens.entries, gens.prev} {
		if _, found := gen[key]; found {
			gen[key] = peer

			return true
		}
	}

	return false
}

func (gens *peerGenerations) rotateIfNeeded() {
	if len(gens.entries) <= maxCacheEntries {
		return
	}

	gens.prev = gens.entries
	gens.entries = make(map[peerKey]InputPeer)
}
