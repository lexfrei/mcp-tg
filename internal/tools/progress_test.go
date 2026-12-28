package tools

import (
	"context"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestProgressForwarder_GatesOnToken(t *testing.T) {
	if newProgressForwarder(nil, nil, "msg") != nil {
		t.Error("nil token must yield a nil forwarder")
	}

	fwd := newProgressForwarder(nil, "tok", "msg")
	if fwd == nil || fwd.callback() == nil {
		t.Fatal("a progress token must yield a forwarder with a non-nil callback")
	}

	// A nil session must make report/done no-ops, not panics.
	fwd.callback()(t.Context(), 5, 10)
	fwd.done(t.Context(), "done")
}

func TestProgressForwarder_NilReceiverSafe(t *testing.T) {
	var fwd *progressForwarder

	if fwd.callback() != nil {
		t.Error("nil forwarder must yield a nil callback")
	}

	fwd.done(t.Context(), "done") // must not panic
}

func TestProgressForwarder_TerminalTotal(t *testing.T) {
	fwd := newProgressForwarder(nil, "tok", "msg")

	// No chunk ever fired (e.g. an empty upload): fall back to 1 so the
	// terminal notification reads as 100%, not 0/0.
	if got := fwd.terminalTotal(); got != 1 {
		t.Errorf("terminalTotal with no report = %v, want 1", got)
	}

	fwd.report(t.Context(), 500, 1000)

	if got := fwd.terminalTotal(); got != 1000 {
		t.Errorf("terminalTotal after report = %v, want 1000", got)
	}
}

func requestWithToken(token any) *mcp.CallToolRequest {
	params := &mcp.CallToolParamsRaw{}
	if token != nil {
		params.SetProgressToken(token)
	}

	return &mcp.CallToolRequest{Params: params}
}

func TestSendFileHandler_WiresProgressWhenTokenPresent(t *testing.T) {
	mock := &mockClient{message: &telegram.Message{ID: 1}}
	handler := NewMessagesSendFileHandler(mock, nil)

	_, _, err := handler(context.Background(), requestWithToken("tok"),
		MessagesSendFileParams{ParseMode: "plain", Peer: "@x", Path: "/tmp/x"})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}

	if mock.lastSendOpts.Progress == nil {
		t.Error("Progress callback must be wired when a progress token is present")
	}
}

func TestSendFileHandler_NoProgressWithoutToken(t *testing.T) {
	mock := &mockClient{message: &telegram.Message{ID: 1}}
	handler := NewMessagesSendFileHandler(mock, nil)

	_, _, err := handler(context.Background(), requestWithToken(nil),
		MessagesSendFileParams{ParseMode: "plain", Peer: "@x", Path: "/tmp/x"})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}

	if mock.lastSendOpts.Progress != nil {
		t.Error("Progress callback must be nil without a progress token")
	}
}

func TestMediaSendAlbumHandler_WiresProgressWhenTokenPresent(t *testing.T) {
	mock := &mockClient{messages: []telegram.Message{{ID: 1}}}
	handler := NewMediaSendAlbumHandler(mock, nil)

	_, _, err := handler(context.Background(), requestWithToken("tok"),
		MediaSendAlbumParams{ParseMode: "plain", Peer: "@x", Paths: []string{"/tmp/x"}})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}

	if mock.lastSendOpts.Progress == nil {
		t.Error("Progress callback must be wired when a progress token is present")
	}
}

func TestMediaSendAlbumHandler_NoProgressWithoutToken(t *testing.T) {
	mock := &mockClient{messages: []telegram.Message{{ID: 1}}}
	handler := NewMediaSendAlbumHandler(mock, nil)

	_, _, err := handler(context.Background(), requestWithToken(nil),
		MediaSendAlbumParams{ParseMode: "plain", Peer: "@x", Paths: []string{"/tmp/x"}})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}

	if mock.lastSendOpts.Progress != nil {
		t.Error("Progress callback must be nil without a progress token")
	}
}

func TestMediaUploadHandler_WiresProgressWhenTokenPresent(t *testing.T) {
	mock := &mockClient{uploaded: &telegram.UploadedFile{Name: "x", Size: 1}}
	handler := NewMediaUploadHandler(mock, nil)

	_, _, err := handler(context.Background(), requestWithToken("tok"),
		MediaUploadParams{Path: "/tmp/x"})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}

	if mock.lastUploadOpts.Progress == nil {
		t.Error("Progress callback must be wired when a progress token is present")
	}
}

func TestMediaUploadHandler_NoProgressWithoutToken(t *testing.T) {
	mock := &mockClient{uploaded: &telegram.UploadedFile{Name: "x", Size: 1}}
	handler := NewMediaUploadHandler(mock, nil)

	_, _, err := handler(context.Background(), requestWithToken(nil),
		MediaUploadParams{Path: "/tmp/x"})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}

	if mock.lastUploadOpts.Progress != nil {
		t.Error("Progress callback must be nil without a progress token")
	}
}

func TestMediaSendVoiceHandler_WiresProgressWhenTokenPresent(t *testing.T) {
	mock := &mockClient{message: &telegram.Message{ID: 1}}
	handler := NewMediaSendVoiceHandler(mock, nil)

	_, _, err := handler(context.Background(), requestWithToken("tok"),
		MediaSendVoiceParams{Peer: "@x", Path: "/tmp/x.ogg"})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}

	if mock.lastVoiceOpts.Send.Progress == nil {
		t.Error("Progress callback must be wired when a progress token is present")
	}
}

func TestMediaSendVoiceHandler_NoProgressWithoutToken(t *testing.T) {
	mock := &mockClient{message: &telegram.Message{ID: 1}}
	handler := NewMediaSendVoiceHandler(mock, nil)

	_, _, err := handler(context.Background(), requestWithToken(nil),
		MediaSendVoiceParams{Peer: "@x", Path: "/tmp/x.ogg"})
	if err != nil {
		t.Fatalf("handler: %v", err)
	}

	if mock.lastVoiceOpts.Send.Progress != nil {
		t.Error("Progress callback must be nil without a progress token")
	}
}

// notificationsOf calls one tool through a real session, inside a synctest
// bubble, and returns the progress the client was notified of.
func notificationsOf[In, Out any](
	t *testing.T, token any, args map[string]any, tool *mcp.Tool, handler mcp.ToolHandlerFor[In, Out],
) []*mcp.ProgressNotificationParams {
	t.Helper()

	server := mcp.NewServer(&mcp.Implementation{Name: "progress", Version: "0"}, nil)
	AddTool(server, NewRegistry(ToolPolicy{}), nil, tool, handler)

	clientSide, serverSide := mcp.NewInMemoryTransports()

	serverSession, err := server.Connect(t.Context(), serverSide, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}

	var got []*mcp.ProgressNotificationParams

	client := mcp.NewClient(&mcp.Implementation{Name: "progress", Version: "0"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
			got = append(got, req.Params)
		},
	})

	session, err := client.Connect(t.Context(), clientSide, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}

	params := &mcp.CallToolParams{Name: tool.Name, Arguments: args}
	if token != nil {
		params.SetProgressToken(token)
	}

	_, err = session.CallTool(t.Context(), params)
	if err != nil {
		t.Fatalf("call: %v", err)
	}

	synctest.Wait()

	_ = session.Close()
	_ = serverSession.Wait()

	return got
}

func assertIncreasing(t *testing.T, notes []*mcp.ProgressNotificationParams) {
	t.Helper()

	for idx := 1; idx < len(notes); idx++ {
		if notes[idx].Progress <= notes[idx-1].Progress {
			t.Errorf("progress %v follows %v, want an increase", notes[idx].Progress, notes[idx-1].Progress)
		}
	}
}

func progressValues(notes []*mcp.ProgressNotificationParams) []float64 {
	values := make([]float64, len(notes))
	for idx, note := range notes {
		values[idx] = note.Progress
	}

	return values
}

// partsOutOfOrder is a transfer whose workers report late, repeat a count and
// go on after the total was reached, each far enough apart to be sent.
func partsOutOfOrder(ctx context.Context, progress telegram.TransferProgress) {
	for _, done := range []int64{20, 50, 30, 50, 80, 100, 90, 100} {
		time.Sleep(2 * progressInterval)
		progress(ctx, done, 100)
	}
}

func TestProgress_ATransferOnlyEverIncreases(t *testing.T) {
	message := &telegram.Message{ID: 1}
	mock := &mockClient{
		message: message, messages: []telegram.Message{*message},
		uploaded: &telegram.UploadedFile{Name: "x", Size: 1}, transferFn: partsOutOfOrder,
	}

	for name, tc := range map[string]struct {
		call func(*testing.T) []*mcp.ProgressNotificationParams
		want []float64
	}{
		"tg_media_upload": {func(t *testing.T) []*mcp.ProgressNotificationParams {
			t.Helper()

			return notificationsOf(t, "tok", map[string]any{"path": "/x"},
				MediaUploadTool(), NewMediaUploadHandler(mock, nil))
		}, []float64{20, 50, 80, 100}},
		"tg_media_send_voice": {func(t *testing.T) []*mcp.ProgressNotificationParams {
			t.Helper()

			return notificationsOf(t, "tok", map[string]any{"peer": "@x", "path": "/x"},
				MediaSendVoiceTool(), NewMediaSendVoiceHandler(mock, nil))
		}, []float64{20, 50, 80, 100}},
		"tg_messages_send_file": {func(t *testing.T) []*mcp.ProgressNotificationParams {
			t.Helper()

			return notificationsOf(t, "tok", map[string]any{"peer": "@x", "path": "/x", "parseMode": "plain"},
				MessagesSendFileTool(), NewMessagesSendFileHandler(mock, nil))
		}, []float64{0, 20, 50, 80, 100}},
		"tg_media_send_album": {func(t *testing.T) []*mcp.ProgressNotificationParams {
			t.Helper()

			return notificationsOf(t, "tok", map[string]any{"peer": "@x", "paths": []string{"/x", "/y"}, "parseMode": "plain"},
				MediaSendAlbumTool(), NewMediaSendAlbumHandler(mock, nil))
		}, []float64{0, 20, 50, 80, 100}},
		"tg_media_download": {func(t *testing.T) []*mcp.ProgressNotificationParams {
			t.Helper()

			return downloadNotifications(t, mock, "tok")
		}, []float64{20, 50, 80, 100}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				notes := tc.call(t)
				if got := progressValues(notes); !slices.Equal(got, tc.want) {
					t.Errorf("progress = %v, want %v", got, tc.want)
				}

				assertIncreasing(t, notes)
			})
		})
	}
}

// An update held back by the throttle is not lost to a lower one after it.
func TestProgress_ALateUpdateReportsTheFurthestCount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mock := &mockClient{
			uploaded: &telegram.UploadedFile{Name: "x", Size: 1},
			transferFn: func(ctx context.Context, progress telegram.TransferProgress) {
				progress(ctx, 20, 100)
				progress(ctx, 50, 100)
				time.Sleep(2 * progressInterval)
				progress(ctx, 40, 100)
			},
		}

		notes := notificationsOf(t, "tok", map[string]any{"path": "/x"}, MediaUploadTool(), NewMediaUploadHandler(mock, nil))
		if got := progressValues(notes); !slices.Equal(got, []float64{20, 50, 100}) {
			t.Errorf("progress = %v, want 20, 50, 100", got)
		}
	})
}

func TestProgress_ASearchIncreases(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		notes := notificationsOf(t, "tok", map[string]any{"peer": "@x", "query": "q"},
			MessagesSearchTool(), NewMessagesSearchHandler(&mockClient{}))
		if len(notes) != 2 {
			t.Errorf("got %d notifications, want one for each step", len(notes))
		}

		assertIncreasing(t, notes)
	})
}

func TestProgressForwarder_SendsOnlyHigherValues(t *testing.T) {
	fwd := newProgressForwarder(nil, "tok", "msg")

	fwd.mu.Lock()
	defer fwd.mu.Unlock()

	for _, tc := range []struct {
		value float64
		want  bool
	}{{0, true}, {0, false}, {2, true}, {1, false}, {2, false}, {2.5, true}} {
		if got := fwd.sendLocked(t.Context(), tc.value, 0, "msg"); got != tc.want {
			t.Errorf("sending %v = %v, want %v", tc.value, got, tc.want)
		}
	}
}

// The first notification is held up on its way out; a higher one sent meanwhile
// must not overtake it.
func TestProgressForwarder_KeepsTheOrderOnTheWire(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})

	var (
		mu   sync.Mutex
		wire []float64
	)

	server := mcp.NewServer(&mcp.Implementation{Name: "order", Version: "0"}, nil)
	server.AddSendingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			params, ok := req.GetParams().(*mcp.ProgressNotificationParams)
			if !ok {
				return next(ctx, method, req)
			}

			if params.Progress == 1 {
				close(entered)
				<-release
			}

			mu.Lock()
			defer mu.Unlock()

			wire = append(wire, params.Progress)

			return nil, nil
		}
	})

	_, serverSide := mcp.NewInMemoryTransports()

	session, err := server.Connect(t.Context(), serverSide, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}

	fwd := newProgressForwarder(session, "tok", "msg")

	var sending sync.WaitGroup

	sending.Go(func() { fwd.send(t.Context(), 1, 0, "msg") })
	<-entered
	sending.Go(func() { fwd.send(t.Context(), 2, 0, "msg") })
	time.Sleep(50 * time.Millisecond)
	close(release)
	sending.Wait()

	if !slices.Equal(wire, []float64{1, 2}) {
		t.Errorf("sent in the order %v, want 1, 2", wire)
	}
}
