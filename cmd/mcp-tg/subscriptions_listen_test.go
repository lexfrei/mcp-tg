package main

import (
	"context"
	"log/slog"
	"strconv"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lexfrei/mcp-tg/v2/internal/middleware"
	tgclient "github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
)

func listenMessage(id int) string {
	return `{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"method":"subscriptions/listen","params":{` +
		`"notifications":{"resourceSubscriptions":["` + pruneTestURI + `"]},` +
		`"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
		`"io.modelcontextprotocol/clientInfo":{"name":"test-client","version":"0"},` +
		`"io.modelcontextprotocol/clientCapabilities":{}}}}`
}

// rawSession connects to server without the SDK's client, which opens only one
// listen per URI, and reports the method of every notification it receives.
func rawSession(t *testing.T, server *mcp.Server) (func(string), <-chan string) {
	t.Helper()

	ctx := context.Background()
	clientSide, serverSide := mcp.NewInMemoryTransports()

	_, err := server.Connect(ctx, serverSide, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}

	conn, err := clientSide.Connect(ctx)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}

	t.Cleanup(func() { _ = conn.Close() })

	methods := make(chan string, 16)

	go func() {
		for {
			msg, readErr := conn.Read(ctx)
			if readErr != nil {
				return
			}

			if req, ok := msg.(*jsonrpc.Request); ok {
				methods <- req.Method
			}
		}
	}()

	send := func(raw string) {
		msg, decodeErr := jsonrpc.DecodeMessage([]byte(raw))
		if decodeErr != nil {
			t.Fatalf("decode %s: %v", raw, decodeErr)
		}

		writeErr := conn.Write(ctx, msg)
		if writeErr != nil {
			t.Fatalf("write: %v", writeErr)
		}
	}

	return send, methods
}

// The SDK calls the UnsubscribeHandler when any listen ends, while the session's
// other listens on the URI stay subscribed.
func TestSubscribe_ClosingOneListenKeepsTheOther(t *testing.T) {
	authDone := make(chan struct{})
	close(authDone)

	broker := tgclient.NewSubscriptionBroker()
	events := make(chan string, 16)

	server, err := buildServer(
		resolvingClient{peer: pruneTestPeer}, t.TempDir(), nil, broker, authDone, middleware.NewSessionHealth(), nil,
		tools.ToolPolicy{}, slog.New(sdkEventHandler{uri: pruneTestURI, events: events}),
	)
	if err != nil {
		t.Fatalf("build server: %v", err)
	}

	send, methods := rawSession(t, server)

	for _, id := range []int{1, 2} {
		send(listenMessage(id))
		waitForSDKEvent(t, events, "resource subscribed")
	}

	send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	waitForSDKEvent(t, events, "resource unsubscribed")
	fireAtPruneTestPeer(t, broker)

	expectUpdate(t, methods)
}

// fromListen rests on what the SDK puts in the requests it hands the handlers,
// which nothing in its API promises. Drive a real client on each side of the
// split and see.
func TestSDK_OnlyADispatchedSubscribeCarriesAnID(t *testing.T) {
	ctx := context.Background()

	for protocol, dispatched := range map[string]bool{newestProtocol: false, legacyProtocol: true} {
		t.Run(protocol, func(t *testing.T) {
			seen := make(chan bool, 2)
			server := mcp.NewServer(&mcp.Implementation{Name: "probe", Version: "0"}, &mcp.ServerOptions{
				// A listen is granted resources only by a server that has some.
				Capabilities: &mcp.ServerCapabilities{Resources: &mcp.ResourceCapabilities{Subscribe: true}},
				SubscribeHandler: func(_ context.Context, req *mcp.SubscribeRequest) error {
					seen <- req.ID.IsValid()

					return nil
				},
				UnsubscribeHandler: func(_ context.Context, req *mcp.UnsubscribeRequest) error {
					seen <- req.ID.IsValid()

					return nil
				},
			})
			session := connectAt(ctx, t, server, protocol, nil)

			if err := session.Subscribe(ctx, &mcp.SubscribeParams{URI: pruneTestURI}); err != nil {
				t.Fatalf("subscribe: %v", err)
			}

			expectID(t, seen, "subscribe", dispatched)

			if err := session.Unsubscribe(ctx, &mcp.UnsubscribeParams{URI: pruneTestURI}); err != nil {
				t.Fatalf("unsubscribe: %v", err)
			}

			expectID(t, seen, "unsubscribe", dispatched)
		})
	}
}

func expectID(t *testing.T, seen <-chan bool, request string, want bool) {
	t.Helper()

	select {
	case got := <-seen:
		if got != want {
			t.Errorf("%s: request has a valid ID = %v, want %v", request, got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("%s never reached the handler", request)
	}
}

// connectAt connects a client that asks for protocol, over an in-memory pair.
func connectAt(ctx context.Context, t *testing.T, server *mcp.Server, protocol string, opts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()

	clientSide, serverSide := mcp.NewInMemoryTransports()

	_, err := server.Connect(ctx, serverSide, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, opts)

	session, err := client.Connect(ctx, clientSide, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}

	t.Cleanup(func() { _ = session.Close() })

	if got := session.InitializeResult().ProtocolVersion; got != protocol {
		t.Fatalf("negotiated %q, want %q", got, protocol)
	}

	return session
}

// Repeated resources/subscribe requests are one subscription, ended by one
// unsubscribe; counting them like listens would leave the watch behind.
func TestSubscribe_OneUnsubscribeEndsRepeatedSubscribes(t *testing.T) {
	ctx := context.Background()
	broker := tgclient.NewSubscriptionBroker()
	updater := &countingUpdater{}
	broker.SetNotifier(updater)

	server := mcp.NewServer(&mcp.Implementation{Name: "mcp-tg", Version: "test"},
		newServerOptions(resolvingClient{peer: pruneTestPeer}, broker, tools.ToolPolicy{}, discardLogger()))
	session := connectAt(ctx, t, server, legacyProtocol, nil)

	for range 2 {
		if err := session.Subscribe(ctx, &mcp.SubscribeParams{URI: pruneTestURI}); err != nil {
			t.Fatalf("subscribe: %v", err)
		}
	}

	fireAtPruneTestPeer(t, broker)

	if got := updater.pushes(); got != 1 {
		t.Fatalf("pushes while subscribed = %d, want 1", got)
	}

	if err := session.Unsubscribe(ctx, &mcp.UnsubscribeParams{URI: pruneTestURI}); err != nil {
		t.Fatalf("unsubscribe: %v", err)
	}

	fireAtPruneTestPeer(t, broker)

	if got := updater.pushes(); got != 1 {
		t.Errorf("pushes after unsubscribe = %d, want still 1", got)
	}
}

// The other half: a listen recorded as a resources/subscribe would outlive
// every listen on the URI.
func TestSubscribe_ClosingTheOnlyListenDropsTheWatch(t *testing.T) {
	authDone := make(chan struct{})
	close(authDone)

	broker := tgclient.NewSubscriptionBroker()
	events := make(chan string, 16)

	server, err := buildServer(
		resolvingClient{peer: pruneTestPeer}, t.TempDir(), nil, broker, authDone, middleware.NewSessionHealth(), nil,
		tools.ToolPolicy{}, slog.New(sdkEventHandler{uri: pruneTestURI, events: events}),
	)
	if err != nil {
		t.Fatalf("build server: %v", err)
	}

	updater := &countingUpdater{}
	broker.SetNotifier(updater)

	send, _ := rawSession(t, server)
	send(listenMessage(1))
	waitForSDKEvent(t, events, "resource subscribed")
	send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	waitForSDKEvent(t, events, "resource unsubscribed")
	fireAtPruneTestPeer(t, broker)

	if got := updater.pushes(); got != 0 {
		t.Errorf("pushes after the listen closed = %d, want 0", got)
	}
}

// A session initialized on an older revision can still send a listen, which
// names its own revision. Closing it must leave the resources/subscribe.
func TestSubscribe_ClosingAListenKeepsThePlainSubscribe(t *testing.T) {
	const (
		initialize = `{"jsonrpc":"2.0","id":10,"method":"initialize","params":{"protocolVersion":"` + legacyProtocol + `",` +
			`"capabilities":{},"clientInfo":{"name":"test-client","version":"0"}}}`
		initialized = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
		unsubscribe = `{"jsonrpc":"2.0","id":12,"method":"resources/unsubscribe",` +
			`"params":{"uri":"` + pruneTestURI + `"}}`
	)

	for name, order := range map[string][]string{
		"subscribe then listen": {subscribeBody(11), listenMessage(1)},
		"listen then subscribe": {listenMessage(1), subscribeBody(11)},
		// The unsubscribe clears the listen's hold, so only a subscribe
		// recorded as one survives the listen's end.
		"listen, unsubscribe, subscribe": {listenMessage(1), unsubscribe, subscribeBody(11)},
	} {
		t.Run(name, func(t *testing.T) {
			authDone := make(chan struct{})
			close(authDone)

			broker := tgclient.NewSubscriptionBroker()
			events := make(chan string, 16)

			server, err := buildServer(
				resolvingClient{peer: pruneTestPeer}, t.TempDir(), nil, broker, authDone, middleware.NewSessionHealth(), nil,
				tools.ToolPolicy{}, slog.New(sdkEventHandler{uri: pruneTestURI, events: events}),
			)
			if err != nil {
				t.Fatalf("build server: %v", err)
			}

			send, methods := rawSession(t, server)
			send(initialize)
			send(initialized)

			for _, message := range order {
				send(message)

				if message == unsubscribe {
					waitForSDKEvent(t, events, "resource unsubscribed")
				} else {
					waitForSDKEvent(t, events, "resource subscribed")
				}
			}

			send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
			waitForSDKEvent(t, events, "resource unsubscribed")
			fireAtPruneTestPeer(t, broker)
			expectUpdate(t, methods)
		})
	}
}

func expectUpdate(t *testing.T, methods <-chan string) {
	t.Helper()

	deadline := time.After(5 * time.Second)

	for {
		select {
		case method := <-methods:
			if method == "notifications/resources/updated" {
				return
			}
		case <-deadline:
			t.Fatal("no update arrived")
		}
	}
}
