package tools

import (
	"cmp"
	"context"
	"sync"
	"time"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// notifyProgress sends a progress notification if a session and progress token are available.
func notifyProgress(ctx context.Context, session *mcp.ServerSession, token any, current, total float64, message string) {
	if session == nil || token == nil {
		return
	}

	_ = session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
		ProgressToken: token,
		Progress:      current,
		Total:         total,
		Message:       message,
	})
}

// progressInterval is the shortest gap between two reports of one transfer.
const progressInterval = time.Second

// progressForwarder adapts byte-level transfer progress to MCP progress
// notifications and emits a terminal 100% once the transfer completes. It is
// created only when the caller supplied a progress token; without one
// newProgressForwarder returns nil and callback() yields nil, so the wrapper
// reports nothing.
type progressForwarder struct {
	session   *mcp.ServerSession
	token     any
	message   string
	mu        sync.Mutex
	lastTotal float64 // last total seen, 0 while unknown
	lastDone  float64 // furthest byte count seen
	sent      float64 // furthest byte count notified
	lastSent  time.Time
}

func newProgressForwarder(session *mcp.ServerSession, token any, message string) *progressForwarder {
	if token == nil {
		return nil
	}

	return &progressForwarder{session: session, token: token, message: message}
}

// callback returns the TransferProgress to hand to the telegram layer, or nil
// when there is no progress token to report against.
func (fwd *progressForwarder) callback() telegram.TransferProgress {
	if fwd == nil {
		return nil
	}

	return fwd.report
}

// report forwards one byte-level progress update, the first one at once and
// then at most one per progressInterval. Safe for concurrent calls from the
// uploader's worker pool. Mid-stream monotonicity is intentionally NOT
// enforced — callbacks from different workers on a multi-part upload can arrive
// out of order — only done() guarantees a clean terminal 100%.
func (fwd *progressForwarder) report(ctx context.Context, done, total int64) {
	if !fwd.admit(float64(done), float64(total)) {
		return
	}

	notifyProgress(ctx, fwd.session, fwd.token, float64(done), float64(total), fwd.message)
}

// admit records an update and reports whether it is to be notified. Reaching
// the total is not: done() announces that, and MCP requires each
// notification of a call to carry a higher value than the one before.
func (fwd *progressForwarder) admit(done, total float64) bool {
	fwd.mu.Lock()
	defer fwd.mu.Unlock()

	fwd.lastTotal = total
	fwd.lastDone = max(fwd.lastDone, done)

	if total > 0 && done >= total {
		return false
	}

	now := time.Now()
	if !fwd.lastSent.IsZero() && now.Sub(fwd.lastSent) < progressInterval {
		return false
	}

	fwd.lastSent = now
	fwd.sent = max(fwd.sent, done)

	return true
}

// terminalTotal returns the total to report at completion: the last total seen,
// else the bytes seen when Telegram stated no total, else 1 when no chunk ever
// fired (e.g. an empty upload, where gotd returns on EOF before calling Chunk)
// so completion still reads as 100% rather than 0/0.
func (fwd *progressForwarder) terminalTotal() float64 {
	fwd.mu.Lock()
	defer fwd.mu.Unlock()

	return cmp.Or(fwd.lastTotal, fwd.lastDone, 1)
}

// done emits a terminal 100% notification once the transfer completes, unless
// that byte count has already been notified, which only a transfer of unknown
// size can do. No-op on a nil forwarder (no progress token was supplied).
func (fwd *progressForwarder) done(ctx context.Context, message string) {
	if fwd == nil {
		return
	}

	total := fwd.terminalTotal()

	fwd.mu.Lock()
	repeated := total <= fwd.sent
	fwd.mu.Unlock()

	if repeated {
		return
	}

	notifyProgress(ctx, fwd.session, fwd.token, total, total, message)
}
