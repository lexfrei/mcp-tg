package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lexfrei/mcp-tg/v2/internal/events"
	"github.com/lexfrei/mcp-tg/v2/internal/middleware"
	tgclient "github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
)

const eventsTestArguments = `{"peer":"@chat"}`

var everyEvent = []string{events.MessageReceived, events.ServiceMessageReceived}

// eventsChat is one chat whose history the test grows between polls.
type eventsChat struct {
	testutil.NoopClient

	history []tgclient.Message
}

func (*eventsChat) ResolvePeer(context.Context, string) (tgclient.InputPeer, error) {
	return tgclient.InputPeer{Type: tgclient.PeerUser, ID: 7, AccessHash: 1}, nil
}

func (c *eventsChat) GetNewestPage(context.Context, tgclient.InputPeer, int) (tgclient.NewestPage, error) {
	page := tgclient.NewestPage{Messages: c.history}
	if len(c.history) > 0 {
		page.Newest, page.Oldest = c.history[0].ID, c.history[len(c.history)-1].ID
	}

	return page, nil
}

func (c *eventsChat) GetPageAfter(ctx context.Context, peer tgclient.InputPeer, topicID, _ int) (tgclient.PageAfter, error) {
	page, err := c.GetNewestPage(ctx, peer, topicID)

	return tgclient.PageAfter{Messages: page.Messages, Oldest: page.Oldest, Newest: page.Newest}, err
}

func eventsServer(t *testing.T, client tgclient.Client, authDone chan struct{}) *mcp.Server {
	t.Helper()

	server, err := buildServer(
		client, t.TempDir(), nil, tgclient.NewSubscriptionBroker(), authDone,
		middleware.NewSessionHealth(), nil, tools.ToolPolicy{}, discardLogger(),
	)
	if err != nil {
		t.Fatalf("build server: %v", err)
	}

	return server
}

func loggedIn() chan struct{} {
	authDone := make(chan struct{})
	close(authDone)

	return authDone
}

func connectEvents(t *testing.T, transport mcp.Transport, protocol string) *mcp.ClientSession {
	t.Helper()

	client := mcp.NewClient(&mcp.Implementation{Name: "events", Version: "0"}, nil)

	err := errors.Join(
		mcp.AddSendingCustomMethod[*events.ListParams, *events.ListResult](client, events.MethodList),
		mcp.AddSendingCustomMethod[*events.PollParams, *events.PollResult](client, events.MethodPoll),
		mcp.AddSendingCustomMethod[*events.PollParams, *events.PollResult](client, "events/stream"),
	)
	if err != nil {
		t.Fatalf("register the client methods: %v", err)
	}

	session, err := client.Connect(context.Background(), transport, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}

	t.Cleanup(func() { _ = session.Close() })

	return session
}

func connectEventsInMemory(t *testing.T, server *mcp.Server, protocol string) *mcp.ClientSession {
	t.Helper()

	clientTransport, serverTransport := mcp.NewInMemoryTransports()

	_, err := server.Connect(context.Background(), serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}

	return connectEvents(t, clientTransport, protocol)
}

func pollEvents(session *mcp.ClientSession, method string, cursor *string) (*events.PollResult, error) {
	return pollEventsNamed(session, method, events.MessageReceived, cursor)
}

func pollEventsNamed(session *mcp.ClientSession, method, name string, cursor *string) (*events.PollResult, error) {
	return mcp.CallCustomMethod[*events.PollParams, *events.PollResult](context.Background(), session, method, &events.PollParams{
		Name: name, Arguments: json.RawMessage(eventsTestArguments), Cursor: cursor,
	})
}

// eventField reads one payload field as a client sees it after decoding JSON.
func eventField(t *testing.T, event events.Occurrence, field string) any {
	t.Helper()

	data, ok := event.Data.(map[string]any)
	if !ok {
		t.Fatalf("event %s carries %T, want an object", event.EventID, event.Data)
	}

	return data[field]
}

func eventNames(types []events.Type) []string {
	names := make([]string, len(types))
	for idx := range types {
		names[idx] = types[idx].Name
	}

	return names
}

func listEvents(t *testing.T, session *mcp.ClientSession) []events.Type {
	t.Helper()

	result, err := mcp.CallCustomMethod[*events.ListParams, *events.ListResult](
		context.Background(), session, events.MethodList, &events.ListParams{},
	)
	if err != nil {
		t.Fatalf("events/list: %v", err)
	}

	return result.Events
}

func checkEventsError(t *testing.T, err error, want int64) {
	t.Helper()

	var wire *jsonrpc.Error
	if !errors.As(err, &wire) || wire.Code != want {
		t.Errorf("got %v, want JSON-RPC error %d", err, want)
	}
}

// eventNameHeader sets Mcp-Name on events/poll, which the extension requires
// of a client and the SDK's client does not do for a custom method.
type eventNameHeader struct {
	name string
}

func (header *eventNameHeader) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Mcp-Method") == events.MethodPoll {
		req = req.Clone(req.Context())
		req.Header.Set("Mcp-Name", header.name)
	}

	return http.DefaultTransport.RoundTrip(req) //nolint:wrapcheck // a test transport adds no context
}

// TestEvents_PollOverEachTransport walks what a client does: discover the
// extension, list the event types, take a cursor, and poll with it.
func TestEvents_PollOverEachTransport(t *testing.T) {
	header := &eventNameHeader{}
	transports := map[string]func(*testing.T, *mcp.Server) *mcp.ClientSession{
		"in memory": func(t *testing.T, server *mcp.Server) *mcp.ClientSession {
			t.Helper()

			return connectEventsInMemory(t, server, newestProtocol)
		},
		"http": func(t *testing.T, server *mcp.Server) *mcp.ClientSession {
			t.Helper()

			httpServer := httptest.NewServer(newHTTPHandler(server))
			t.Cleanup(httpServer.Close)

			return connectEvents(t, &mcp.StreamableClientTransport{
				Endpoint: httpServer.URL, HTTPClient: &http.Client{Transport: header},
			}, newestProtocol)
		},
	}

	for name, connect := range transports {
		t.Run(name, func(t *testing.T) {
			header.name = events.MessageReceived
			chat := &eventsChat{history: []tgclient.Message{{ID: 10, FromID: 7}}}
			session := connect(t, eventsServer(t, chat, loggedIn()))

			capabilities := session.InitializeResult().Capabilities
			if _, offered := capabilities.Extensions[events.ExtensionID]; !offered {
				t.Errorf("server/discover does not advertise the extension: %+v", capabilities)
			}

			if names := eventNames(listEvents(t, session)); !slices.Equal(names, everyEvent) {
				t.Errorf("events/list = %v, want %v", names, everyEvent)
			}

			first, err := pollEvents(session, events.MethodPoll, nil)
			if err != nil {
				t.Fatalf("first poll: %v", err)
			}

			if len(first.Events) != 0 || first.Truncated {
				t.Errorf("a null cursor must start from now, got %+v", first)
			}

			chat.history = append([]tgclient.Message{
				{ID: 12, FromID: 7, Service: &tgclient.ServiceAction{Action: tgclient.ServiceMessagePinned}},
				{ID: 11, FromID: 7, Text: "hi"},
			}, chat.history...)

			second, err := pollEvents(session, events.MethodPoll, &first.Cursor)
			if err != nil {
				t.Fatalf("second poll: %v", err)
			}

			if len(second.Events) != 1 || eventField(t, second.Events[0], "text") != "hi" || second.ResultType != "complete" {
				t.Errorf("want exactly the new message, got %+v", second)
			}

			header.name = events.ServiceMessageReceived

			service, err := pollEventsNamed(session, events.MethodPoll, events.ServiceMessageReceived, &first.Cursor)
			if err != nil {
				t.Fatalf("service poll: %v", err)
			}

			if len(service.Events) != 1 || eventField(t, service.Events[0], "action") != tgclient.ServiceMessagePinned {
				t.Errorf("want exactly the pin, got %+v", service)
			}

			_, err = pollEvents(session, "events/stream", nil)
			checkEventsError(t, err, jsonrpc.CodeMethodNotFound)
		})
	}
}

func TestEvents_HTTPPollWithoutTheNameHeaderIsRefused(t *testing.T) {
	httpServer := httptest.NewServer(newHTTPHandler(eventsServer(t, &eventsChat{}, loggedIn())))
	defer httpServer.Close()

	session := connectEvents(t, &mcp.StreamableClientTransport{Endpoint: httpServer.URL}, newestProtocol)

	_, err := pollEvents(session, events.MethodPoll, nil)
	checkEventsError(t, err, mcp.CodeHeaderMismatch)
}

func TestEvents_OlderRevisionIsNotOfferedThem(t *testing.T) {
	session := connectEventsInMemory(t, eventsServer(t, &eventsChat{}, loggedIn()), legacyProtocol)

	if extensions := session.InitializeResult().Capabilities.Extensions; len(extensions) != 0 {
		t.Errorf("initialize advertises %v to a revision without events", extensions)
	}

	_, err := pollEvents(session, events.MethodPoll, nil)
	checkEventsError(t, err, jsonrpc.CodeMethodNotFound)
}

// Everything else the SDK advertises must survive the extension being added.
func TestEvents_DiscoverAddsOnlyTheExtension(t *testing.T) {
	server := eventsServer(t, &eventsChat{}, loggedIn())
	discovered := connectEventsInMemory(t, server, newestProtocol).InitializeResult().Capabilities
	initialized := connectEventsInMemory(t, server, legacyProtocol).InitializeResult().Capabilities

	if initialized.Tools == nil || initialized.Resources == nil {
		t.Fatalf("nothing to compare with: %+v", initialized)
	}

	if len(discovered.Extensions) != 1 {
		t.Errorf("extensions = %v, want only %s", discovered.Extensions, events.ExtensionID)
	}

	discovered.Extensions = initialized.Extensions

	if !reflect.DeepEqual(discovered, initialized) {
		t.Errorf("discover advertises %+v, initialize %+v", discovered, initialized)
	}
}

func TestEvents_ListIsOpenAndPollWaitsForTheLogin(t *testing.T) {
	session := connectEventsInMemory(t, eventsServer(t, &eventsChat{}, make(chan struct{})), newestProtocol)

	if names := eventNames(listEvents(t, session)); !slices.Equal(names, everyEvent) {
		t.Errorf("events/list before the login = %v, want %v", names, everyEvent)
	}

	_, err := pollEvents(session, events.MethodPoll, nil)
	if err == nil || !strings.Contains(err.Error(), middleware.ErrNotAuthenticated.Error()) {
		t.Errorf("poll before the login: got %v, want ErrNotAuthenticated", err)
	}
}
