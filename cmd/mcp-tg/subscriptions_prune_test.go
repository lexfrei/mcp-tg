package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/gotd/td/tg"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	tgclient "github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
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

// postStateless sends one request the way a client without a session does.
// The handler is stateless, so the request runs in a session of its own.
func postStateless(ctx context.Context, handler http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	return rec
}

// TestSubscribe_RequestSessionIsPruned pins that the temporary session of a
// resources/subscribe request takes its watch with it. The SDK closes that
// session without calling UnsubscribeHandler, so only the prune removes the
// broker entry. The SDK logs "resource subscribed" once the handler returned
// without error, which is what shows the watch was registered at all.
func TestSubscribe_RequestSessionIsPruned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		events := make(chan string, 16)
		logger := slog.New(sdkEventHandler{uri: pruneTestURI, events: events})
		handler, broker, updater := newPruneTestHandler(resolvingClient{peer: pruneTestPeer}, logger)

		if rec := postStateless(t.Context(), handler, subscribeBody(1)); rec.Code != http.StatusOK {
			t.Fatalf("subscribe: status %d, want 200: %s", rec.Code, rec.Body)
		}

		synctest.Wait()
		waitForSDKEvent(t, events, "resource subscribed")
		fireAtPruneTestPeer(t, broker)

		if got := updater.pushes(); got != 0 {
			t.Fatalf("pushes after the request ended = %d, want 0", got)
		}

		if n := sessionWaiters(); n != 0 {
			t.Fatalf("%d waiter(s) left after the request ended, want 0", n)
		}
	})
}

// TestSubscribe_InFlightWhenTheRequestIsAbortedIsPruned pins the race the
// prune must survive: a subscribe still resolving its peer when its client
// goes away registers the watch only after the session began closing. The
// SDK's Close waits for that request to finish, and ServerSession.Wait
// returns only after it, so the watch is pruned and not left behind.
func TestSubscribe_InFlightWhenTheRequestIsAbortedIsPruned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		events := make(chan string, 16)
		logger := slog.New(sdkEventHandler{uri: pruneTestURI, events: events})
		handler, broker, updater := newPruneTestHandler(blockingResolver{release: release}, logger)

		ctx, abort := context.WithCancel(t.Context())
		done := make(chan struct{})

		go func() {
			postStateless(ctx, handler, subscribeBody(1))
			close(done)
		}()

		synctest.Wait()
		abort()
		synctest.Wait()
		close(release)
		<-done
		synctest.Wait()

		waitForSDKEvent(t, events, "resource subscribed")
		fireAtPruneTestPeer(t, broker)

		if got := updater.pushes(); got != 0 {
			t.Fatalf("pushes after the request was aborted = %d, want 0", got)
		}

		if n := sessionWaiters(); n != 0 {
			t.Fatalf("%d waiter(s) left after the request was aborted, want 0", n)
		}
	})
}

// TestSubscribe_OneWaiterPerSession pins that a session gets one prune waiter
// however often it subscribes, none before it does, and none once it closed.
func TestSubscribe_OneWaiterPerSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		server := mcp.NewServer(
			&mcp.Implementation{Name: "mcp-tg", Version: "test"},
			newServerOptions(resolvingClient{peer: pruneTestPeer}, tgclient.NewSubscriptionBroker(), tools.ToolPolicy{}, discardLogger()),
		)
		clientTransport, serverTransport := mcp.NewInMemoryTransports()

		serverSession, err := server.Connect(ctx, serverTransport, nil)
		if err != nil {
			t.Fatalf("server connect: %v", err)
		}

		// resources/subscribe exists only before 2026-07-28.
		session, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil).Connect(
			ctx, clientTransport, &mcp.ClientSessionOptions{ProtocolVersion: legacyProtocol},
		)
		if err != nil {
			t.Fatalf("client connect: %v", err)
		}

		synctest.Wait()

		if n := sessionWaiters(); n != 0 {
			t.Fatalf("a session that never subscribed has %d waiter(s), want 0", n)
		}

		for range 3 {
			if subErr := session.Subscribe(ctx, &mcp.SubscribeParams{URI: pruneTestURI}); subErr != nil {
				t.Fatalf("subscribe: %v", subErr)
			}
		}

		synctest.Wait()

		if n := sessionWaiters(); n != 1 {
			t.Fatalf("three subscribes from one session started %d waiter(s), want 1", n)
		}

		_ = session.Close()
		_ = serverSession.Wait()
		synctest.Wait()

		if n := sessionWaiters(); n != 0 {
			t.Fatalf("%d waiter(s) left after the session closed, want 0", n)
		}
	})
}
