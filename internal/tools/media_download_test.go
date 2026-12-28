package tools

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// simulatedDownload reports parts progress updates, one every interval.
func simulatedDownload(
	parts int, interval time.Duration, total int64,
) func(context.Context, telegram.TransferProgress) {
	return func(ctx context.Context, progress telegram.TransferProgress) {
		for part := range parts {
			time.Sleep(interval)

			if progress != nil {
				progress(ctx, int64(part+1), total)
			}
		}
	}
}

// downloadNotifications downloads through a real session, inside a synctest
// bubble, and returns what the client was notified of.
func downloadNotifications(t *testing.T, mock *mockClient, token any) []*mcp.ProgressNotificationParams {
	t.Helper()

	return notificationsOf(t, token, map[string]any{"peer": "@x", "messageId": 1},
		MediaDownloadTool(), NewMediaDownloadHandler(mock, t.TempDir(), nil))
}

func TestMediaDownload_ProgressIsThrottledAndEndsAtTheTotal(t *testing.T) {
	for name, tc := range map[string]struct {
		parts    int
		interval time.Duration
		total    int64
		want     int
	}{
		// One at the first part, one per second after it, one at the end.
		"fast":          {parts: 1000, interval: 10 * time.Millisecond, total: 1000, want: 11},
		"slow":          {parts: 5, interval: 50 * time.Second, total: 5, want: 5},
		"single part":   {parts: 1, interval: time.Millisecond, total: 1, want: 1},
		"unknown total": {parts: 5, interval: 50 * time.Second, total: 0, want: 5},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mock := &mockClient{transferFn: simulatedDownload(tc.parts, tc.interval, tc.total)}

				notes := downloadNotifications(t, mock, "tok")
				if len(notes) != tc.want {
					t.Fatalf("got %d notifications, want %d", len(notes), tc.want)
				}

				assertIncreasing(t, notes)

				last := notes[len(notes)-1]
				if last.Progress != float64(tc.parts) || last.Total != float64(tc.total) {
					t.Errorf("last = %v of %v, want %d of %d", last.Progress, last.Total, tc.parts, tc.total)
				}
			})
		})
	}
}

func TestMediaDownload_NoProgressWithoutToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mock := &mockClient{transferFn: simulatedDownload(5, time.Minute, 5)}

		if notes := downloadNotifications(t, mock, nil); len(notes) != 0 {
			t.Errorf("got %d notifications without a token", len(notes))
		}

		if mock.lastDownloadOpts.Progress != nil {
			t.Error("Progress callback must be nil without a progress token")
		}
	})
}

func TestMediaDownload_FailureReportsNoCompletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mock := &mockClient{
			err:           errors.New("boom"),
			resolvePeerFn: func(string) (telegram.InputPeer, error) { return telegram.InputPeer{ID: 1}, nil },
			transferFn:    simulatedDownload(2, time.Minute, 5),
		}

		notes := downloadNotifications(t, mock, "tok")
		if len(notes) != 2 {
			t.Errorf("got %d notifications, want 2", len(notes))
		}

		for _, note := range notes {
			if note.Progress >= note.Total {
				t.Errorf("a failed download reported %v of %v", note.Progress, note.Total)
			}
		}
	})
}
