package main

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lexfrei/mcp-tg/v2/internal/middleware"
	tgclient "github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
)

const (
	newestProtocol = "2026-07-28"
	legacyProtocol = "2025-11-25"
)

// TestNewHTTPHandler_ServesEveryProtocolRevision connects a real client over
// HTTP on the newest revision and on a legacy one. The SDK serves 2026-07-28
// over HTTP only from a stateless handler, so a client asking for it must not
// be negotiated down, and a legacy client must keep working request by request.
func TestNewHTTPHandler_ServesEveryProtocolRevision(t *testing.T) {
	authDone := make(chan struct{})
	close(authDone)

	server, err := buildServer(
		testutil.NoopClient{}, t.TempDir(), nil,
		tgclient.NewSubscriptionBroker(), authDone, middleware.NewSessionHealth(), nil, tools.ToolPolicy{}, discardLogger(),
	)
	if err != nil {
		t.Fatalf("build server: %v", err)
	}

	httpServer := httptest.NewServer(newHTTPHandler(server))
	defer httpServer.Close()

	for _, protocol := range []string{newestProtocol, legacyProtocol} {
		t.Run(protocol, func(t *testing.T) {
			ctx := context.Background()
			client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)

			session, connErr := client.Connect(
				ctx, &mcp.StreamableClientTransport{Endpoint: httpServer.URL},
				&mcp.ClientSessionOptions{ProtocolVersion: protocol},
			)
			if connErr != nil {
				t.Fatalf("connect: %v", connErr)
			}

			defer func() { _ = session.Close() }()

			if got := session.InitializeResult().ProtocolVersion; got != protocol {
				t.Errorf("negotiated %q, want %q", got, protocol)
			}

			result, callErr := session.CallTool(ctx, &mcp.CallToolParams{Name: tools.ServerVersionToolName})
			if callErr != nil {
				t.Fatalf("call tool: %v", callErr)
			}

			if result.IsError {
				t.Errorf("%s answered an error: %+v", tools.ServerVersionToolName, result.Content)
			}
		})
	}
}

// TestNewHTTPHandler_ListenCarriesResourceUpdates pins how a subscription
// works with no HTTP session to hold it: a 2026-07-28 client's Subscribe is a
// subscriptions/listen request, the update arrives on that request, and
// closing it ends the subscription.
func TestNewHTTPHandler_ListenCarriesResourceUpdates(t *testing.T) {
	ctx := context.Background()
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

	httpServer := httptest.NewServer(newHTTPHandler(server))
	defer httpServer.Close()

	updates := make(chan string, 1)
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, &mcp.ClientOptions{
		ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
			select {
			case updates <- req.Params.URI:
			default:
			}
		},
	})

	session, connErr := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: httpServer.URL}, nil)
	if connErr != nil {
		t.Fatalf("connect: %v", connErr)
	}

	if subErr := session.Subscribe(ctx, &mcp.SubscribeParams{URI: pruneTestURI}); subErr != nil {
		t.Fatalf("subscribe: %v", subErr)
	}

	waitForSDKEvent(t, events, "resource subscribed")
	fireAtPruneTestPeer(t, broker)

	select {
	case got := <-updates:
		if got != pruneTestURI {
			t.Fatalf("resources/updated URI = %q, want %q", got, pruneTestURI)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no resources/updated arrived on the listen request")
	}

	if closeErr := session.Close(); closeErr != nil {
		t.Fatalf("close: %v", closeErr)
	}

	waitForSDKEvent(t, events, "resource unsubscribed")
}

var errResolveStopped = errors.New("resolve stopped")

// ctxResolver holds ResolvePeer until its request is cancelled and reports
// it. release lets a failing test shut its HTTP server down.
type ctxResolver struct {
	testutil.NoopClient

	entered   chan<- struct{}
	cancelled chan<- struct{}
	release   <-chan struct{}
}

func (c ctxResolver) ResolvePeer(ctx context.Context, _ string) (tgclient.InputPeer, error) {
	close(c.entered)

	select {
	case <-ctx.Done():
		close(c.cancelled)
	case <-c.release:
	}

	return tgclient.InputPeer{}, errResolveStopped
}

// TestNewHTTPHandler_ClosedRequestCancelsTheToolCall pins that a 2026-07-28
// client giving up on a tool call stops the handler. Its cancellation is the
// closed request: a notifications/cancelled would land in another temporary
// session and reach nothing.
func TestNewHTTPHandler_ClosedRequestCancelsTheToolCall(t *testing.T) {
	authDone := make(chan struct{})
	close(authDone)

	entered := make(chan struct{})
	cancelled := make(chan struct{})
	release := make(chan struct{})

	server, err := buildServer(
		ctxResolver{entered: entered, cancelled: cancelled, release: release}, t.TempDir(), nil, tgclient.NewSubscriptionBroker(),
		authDone, middleware.NewSessionHealth(), nil, tools.ToolPolicy{}, discardLogger(),
	)
	if err != nil {
		t.Fatalf("build server: %v", err)
	}

	httpServer := httptest.NewServer(newHTTPHandler(server))
	defer httpServer.Close()
	defer close(release)

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)

	session, connErr := client.Connect(
		context.Background(), &mcp.StreamableClientTransport{Endpoint: httpServer.URL}, nil,
	)
	if connErr != nil {
		t.Fatalf("connect: %v", connErr)
	}

	defer func() { _ = session.Close() }()

	callCtx, giveUp := context.WithCancel(context.Background())
	defer giveUp()

	go func() {
		_, _ = session.CallTool(callCtx, &mcp.CallToolParams{
			Name: "tg_dialogs_get_info", Arguments: map[string]any{"peer": "@someone"},
		})
	}()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the tool call never reached the handler")
	}

	giveUp()

	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler kept running after its client gave up")
	}
}

// TestNewHTTPHandler_OlderRevisionCannotBePromptedForTheLogin pins what the
// docs promise a client before 2026-07-28 over HTTP: a stateless session
// cannot be sent an elicitation, so the tool call fails naming `mcp-tg login`.
func TestNewHTTPHandler_OlderRevisionCannotBePromptedForTheLogin(t *testing.T) {
	ctx := context.Background()
	authDone := make(chan struct{})
	health := middleware.NewSessionHealth()
	login := tgclient.NewLogin(&scriptedAuth{}, tgclient.Credentials{}, discardLogger(), func() {
		health.Arm()
		close(authDone)
	})

	server, err := buildServer(
		testutil.NoopClient{}, t.TempDir(), nil,
		tgclient.NewSubscriptionBroker(), authDone, health, login, tools.ToolPolicy{}, discardLogger(),
	)
	if err != nil {
		t.Fatalf("build server: %v", err)
	}

	httpServer := httptest.NewServer(newHTTPHandler(server))
	defer httpServer.Close()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, &mcp.ClientOptions{
		ElicitationHandler: answerLoginPrompt,
	})

	session, connErr := client.Connect(
		ctx, &mcp.StreamableClientTransport{Endpoint: httpServer.URL},
		&mcp.ClientSessionOptions{ProtocolVersion: legacyProtocol},
	)
	if connErr != nil {
		t.Fatalf("connect: %v", connErr)
	}

	defer func() { _ = session.Close() }()

	result, callErr := session.CallTool(ctx, &mcp.CallToolParams{Name: "tg_dialogs_list"})
	if callErr != nil {
		t.Fatalf("call tool: %v", callErr)
	}

	text := ""
	for _, content := range result.Content {
		if part, ok := content.(*mcp.TextContent); ok {
			text += part.Text
		}
	}

	if !result.IsError || !strings.Contains(text, "mcp-tg login") {
		t.Errorf("want an error result naming `mcp-tg login`, got IsError=%v: %s", result.IsError, text)
	}
}
