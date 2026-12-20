package main

import (
	"context"
	"log/slog"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gotd/td/tg"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	tgclient "github.com/lexfrei/mcp-tg/internal/telegram"
	"github.com/lexfrei/mcp-tg/internal/testutil"
	"github.com/lexfrei/mcp-tg/internal/tools"
)

const (
	pruneTestPeerID = int64(777000)
	pruneTestURI    = "tg://chat/777000/messages"
)

var pruneTestPeer = tgclient.InputPeer{Type: tgclient.PeerUser, ID: pruneTestPeerID}

func subscribeBody(id int) string {
	return `{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"method":"resources/subscribe",` +
		`"params":{"uri":"` + pruneTestURI + `"}}`
}

// blockingResolver holds ResolvePeer until release is closed, keeping a
// subscribe request in flight for as long as a test needs.
type blockingResolver struct {
	testutil.NoopClient

	release <-chan struct{}
}

func (c blockingResolver) ResolvePeer(_ context.Context, _ string) (tgclient.InputPeer, error) {
	<-c.release

	return pruneTestPeer, nil
}

type countingUpdater struct {
	mu    sync.Mutex
	count int
}

func (u *countingUpdater) ResourceUpdated(_ context.Context, _ string) error {
	u.mu.Lock()
	defer u.mu.Unlock()

	u.count++

	return nil
}

func (u *countingUpdater) pushes() int {
	u.mu.Lock()
	defer u.mu.Unlock()

	return u.count
}

// newPruneTestHandler serves the real server options over the real HTTP
// handler, with the broker's pushes counted instead of sent.
func newPruneTestHandler(
	client tgclient.Client, logger *slog.Logger,
) (http.Handler, *tgclient.SubscriptionBroker, *countingUpdater) {
	broker := tgclient.NewSubscriptionBroker()
	updater := &countingUpdater{}
	broker.SetNotifier(updater)

	server := mcp.NewServer(
		&mcp.Implementation{Name: "mcp-tg", Version: "test"}, newServerOptions(client, broker, tools.ToolPolicy{}, logger),
	)

	return newHTTPHandler(server), broker, updater
}

func fireAtPruneTestPeer(t *testing.T, broker *tgclient.SubscriptionBroker) {
	t.Helper()

	update := &tg.UpdateNewMessage{Message: &tg.Message{PeerID: &tg.PeerUser{UserID: pruneTestPeerID}}}

	if err := broker.HandleNewMessage(context.Background(), tg.Entities{}, update); err != nil {
		t.Fatalf("HandleNewMessage: %v", err)
	}
}

// sessionWaiters counts the goroutines inside any synctest bubble that wait in
// pruneWhenClosed. Goroutines outside every bubble are left out, so a waiter a
// test without a bubble leaves behind cannot skew the count.
func sessionWaiters() int {
	buf := make([]byte, 1<<16)

	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]

			break
		}

		buf = make([]byte, 2*len(buf))
	}

	count := 0

	for goroutine := range strings.SplitSeq(string(buf), "\n\n") {
		if strings.Contains(goroutine, "synctest bubble") && strings.Contains(goroutine, "/cmd/mcp-tg.pruneWhenClosed(") {
			count++
		}
	}

	return count
}

// TestSubscribe_TimedOutSessionIsPruned pins that a session the HTTP session
// timeout closes takes its broker entries with it, through the real handler
// and the SDK's own session lifecycle, and that a session gets one waiter
// however often it subscribes, and none before it does.
func TestSubscribe_TimedOutSessionIsPruned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		handler, broker, updater := newPruneTestHandler(resolvingClient{peer: pruneTestPeer}, discardLogger())
		sessionID := openSession(t, handler)

		defer func() {
			deleteSession(handler, sessionID)
			synctest.Wait()
		}()

		if n := sessionWaiters(); n != 0 {
			t.Fatalf("a session that never subscribed has %d waiter(s), want 0", n)
		}

		for id := 2; id <= 4; id++ {
			if rec := postSession(handler, sessionID, subscribeBody(id)); rec.Code != http.StatusOK {
				t.Fatalf("subscribe %d: status %d, want 200", id, rec.Code)
			}
		}

		synctest.Wait()

		if n := sessionWaiters(); n != 1 {
			t.Fatalf("three subscribes from one session started %d waiter(s), want 1", n)
		}

		fireAtPruneTestPeer(t, broker)

		if got := updater.pushes(); got != 1 {
			t.Fatalf("pushes with the session subscribed = %d, want 1", got)
		}

		time.Sleep(httpSessionTimeout + time.Second)
		synctest.Wait()

		fireAtPruneTestPeer(t, broker)

		if got := updater.pushes(); got != 1 {
			t.Fatalf("pushes after the session timed out = %d, want still 1", got)
		}

		if n := sessionWaiters(); n != 0 {
			t.Fatalf("%d waiter(s) left after the session closed, want 0", n)
		}
	})
}

// TestSubscribe_InFlightWhenTheSessionClosesIsPruned pins the race the prune
// must survive: a subscribe still resolving its peer when the session is
// closed registers its watch only after the close began. The SDK's Close
// waits for that request to finish, and ServerSession.Wait returns only after
// it, so the watch is pruned rather than left behind. The SDK logs "resource
// subscribed" only once the handler has returned without error, which is what
// shows the watch was registered at all.
func TestSubscribe_InFlightWhenTheSessionClosesIsPruned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		events := make(chan string, 16)
		logger := slog.New(sdkEventHandler{uri: pruneTestURI, events: events})
		handler, broker, updater := newPruneTestHandler(blockingResolver{release: release}, logger)
		sessionID := openSession(t, handler)

		defer func() {
			unblock()
			deleteSession(handler, sessionID)
			synctest.Wait()
		}()

		go postSession(handler, sessionID, subscribeBody(2))

		synctest.Wait()

		closed := make(chan struct{})

		go func() {
			deleteSession(handler, sessionID)
			close(closed)
		}()

		synctest.Wait()

		select {
		case <-closed:
			t.Fatal("DELETE returned with a subscribe still in flight")
		default:
		}

		unblock()
		synctest.Wait()

		waitForSDKEvent(t, events, "resource subscribed")
		fireAtPruneTestPeer(t, broker)

		if got := updater.pushes(); got != 0 {
			t.Fatalf("pushes after the session closed = %d, want 0", got)
		}

		if n := sessionWaiters(); n != 0 {
			t.Fatalf("%d waiter(s) left after the session closed, want 0", n)
		}
	})
}
