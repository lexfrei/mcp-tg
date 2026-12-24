package tools

import (
	"context"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/tgerr"
	"github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

// The whole message of every kind of failure a batched deletion or unpin can
// end with, in its first round and in a later one.
func TestTelegramErr_BatchedOperationFailure(t *testing.T) {
	t.Parallel()

	const (
		first  = "failed: "
		round  = "deleting history: "
		partly = round + "earlier rounds succeeded, so this may be only partly done; " +
			"check what remains before repeating the call: "
		server = "telegram reported an internal server error and the automatic retries did not clear it"
		lost   = "the connection to telegram closed while this call was in flight and the automatic resend was lost too"
		late   = "telegram did not answer this call in time"
		admin  = "this action needs administrator rights this account does not have: "
	)

	for _, tc := range []struct {
		name         string
		cause        error
		mark         error
		first, later string
	}{
		{
			name: "flood wait keeps its delay", cause: tgerr.New(420, "FLOOD_WAIT_42"), mark: ErrFloodWait,
			first: first + "flood wait: retry after 42s: " + round + "rpc error code 420: FLOOD_WAIT (42)",
			later: first + "flood wait: retry after 42s: " + partly + "rpc error code 420: FLOOD_WAIT (42)",
		},
		{
			name: "server error loses only the retry advice", cause: tgerr.New(500, "RPC_CALL_FAIL"), mark: ErrServerError,
			first: first + server + "; retry the same call in a few seconds: " + round + "rpc error code 500: RPC_CALL_FAIL",
			later: first + server + ": " + partly + "rpc error code 500: RPC_CALL_FAIL",
		},
		{
			name: "lost connection loses only the retry advice", cause: telegram.ErrLostInFlight, mark: ErrConnectionLost,
			first: first + lost + "; retry the same call: " + round + telegram.ErrLostInFlight.Error(),
			later: first + lost + ": " + partly + telegram.ErrLostInFlight.Error(),
		},
		{
			name: "deadline leaves the checking to the partly done text", cause: context.DeadlineExceeded, mark: ErrConnectionLost,
			first: first + late + ", so check whether it took effect before repeating it: " + round + "context deadline exceeded",
			later: first + late + ": " + partly + "context deadline exceeded",
		},
		{
			name: "refusal keeps its explanation", cause: tgerr.New(400, "CHAT_ADMIN_REQUIRED"),
			first: first + admin + round + "rpc error code 400: CHAT_ADMIN_REQUIRED",
			later: first + admin + partly + "rpc error code 400: CHAT_ADMIN_REQUIRED",
		},
		{
			name: "unexplained code is passed through", cause: tgerr.New(400, "SOMETHING_NEW"),
			first: first + round + "rpc error code 400: SOMETHING_NEW",
			later: first + partly + "rpc error code 400: SOMETHING_NEW",
		},
		{
			name: "non-RPC error is passed through", cause: errors.New("broken pipe"),
			first: first + round + "broken pipe",
			later: first + partly + "broken pipe",
		},
		{
			name: "cancellation is passed through", cause: context.Canceled,
			first: first + round + "context canceled",
			later: first + partly + "context canceled",
		},
	} {
		for index, want := range []string{tc.first, tc.later} {
			err := telegramErr("failed", telegram.RoundError(tc.cause, index, "deleting history"))
			if err.Error() != want {
				t.Errorf("%s, round %d:\n got %q\nwant %q", tc.name, index+1, err, want)
			}

			if !errors.Is(err, tc.cause) || (tc.mark != nil && !errors.Is(err, tc.mark)) {
				t.Errorf("%s, round %d: cause or mark lost: %v", tc.name, index+1, err)
			}
		}
	}
}
