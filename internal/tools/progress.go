package tools

import (
	"cmp"
	"context"
	"sync"
	"time"

	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// progressInterval is the shortest gap between two reports of one transfer.
const progressInterval = time.Second

// progressForwarder sends every progress notification of one tool call, so that
// each carries a higher value than the one before, as MCP requires. It is
// created only when the caller supplied a progress token; without one
// newProgressForwarder returns nil, on which every method is a no-op.
type progressForwarder struct {
	session *mcp.ServerSession
	token   any
	message string // of a transfer's reports

	mu         sync.Mutex
	sent       float64 // last value notified, below 0 before the first
	lastTotal  float64 // last transfer total seen, 0 while unknown
	lastDone   float64 // furthest byte count seen
	lastReport time.Time
}

func newProgressForwarder(session *mcp.ServerSession, token any, message string) *progressForwarder {
	if token == nil {
		return nil
	}

	return &progressForwarder{session: session, token: token, message: message, sent: -1}
}

// send notifies the client of value, or of nothing when value is not higher
// than the last one sent. A total of 0 means unknown.
func (fwd *progressForwarder) send(ctx context.Context, value, total float64, message string) {
	if fwd == nil {
		return
	}

	fwd.mu.Lock()
	defer fwd.mu.Unlock()

	fwd.sendLocked(ctx, value, total, message)
}

// sendLocked is send for a caller that holds mu. The lock covers the write too,
// or two notifications could change places on the way to the client.
func (fwd *progressForwarder) sendLocked(ctx context.Context, value, total float64, message string) bool {
	if value <= fwd.sent {
		return false
	}

	fwd.sent = value

	if fwd.session != nil {
		_ = fwd.session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
			ProgressToken: fwd.token,
			Progress:      value,
			Total:         total,
			Message:       message,
		})
	}

	return true
}

// callback returns the TransferProgress to hand to the telegram layer, or nil
// when there is no progress token to report against.
func (fwd *progressForwarder) callback() telegram.TransferProgress {
	if fwd == nil {
		return nil
	}

	return fwd.report
}

// report forwards byte-level progress, the first update at once and then at
// most one per progressInterval. The uploader's workers call it concurrently
// and can be late, so it sends the furthest count seen, not its own. Reaching
// the total is left to done(): the transfer is not the whole of the call.
func (fwd *progressForwarder) report(ctx context.Context, done, total int64) {
	fwd.mu.Lock()
	defer fwd.mu.Unlock()

	fwd.lastTotal = float64(total)
	fwd.lastDone = max(fwd.lastDone, float64(done))

	if total > 0 && fwd.lastDone >= fwd.lastTotal {
		return
	}

	now := time.Now()
	if !fwd.lastReport.IsZero() && now.Sub(fwd.lastReport) < progressInterval {
		return
	}

	if fwd.sendLocked(ctx, fwd.lastDone, fwd.lastTotal, fwd.message) {
		fwd.lastReport = now
	}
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

// done emits the terminal 100% notification once the transfer completes. A
// transfer of unknown size may have had its last byte count notified already;
// then there is nothing higher to send.
func (fwd *progressForwarder) done(ctx context.Context, message string) {
	if fwd == nil {
		return
	}

	total := fwd.terminalTotal()
	fwd.send(ctx, total, total, message)
}
