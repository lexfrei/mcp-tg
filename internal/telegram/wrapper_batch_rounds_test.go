package telegram

import (
	"context"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

var errRound = errors.New("round failed")

func batchedOperations() map[string]func(*Wrapper) error {
	ctx := context.Background()
	user := InputPeer{Type: PeerUser, ID: 1, AccessHash: 2}

	return map[string]func(*Wrapper) error{
		"delete history": func(w *Wrapper) error { return w.DeleteHistory(ctx, user, false) },
		"delete topic":   func(w *Wrapper) error { return w.DeleteForumTopic(ctx, adminGroup, 5) },
		"unpin all":      func(w *Wrapper) error { return w.UnpinAllMessages(ctx, user, 0) },
	}
}

func TestBatchedOperations_MarkPartlyDoneOnlyAfterTheFirstRound(t *testing.T) {
	for name, run := range batchedOperations() {
		for _, failAt := range []int{1, 2} {
			invoker := &scriptedInvoker{reply: func(call int, _ bin.Encoder) (bin.Encoder, error) {
				if call == failAt {
					return nil, errRound
				}

				return &tg.MessagesAffectedHistory{Offset: 1}, nil
			}}

			err := run(newWrapperWithInvoker(invoker))
			if !errors.Is(err, errRound) {
				t.Fatalf("%s, round %d: err = %v, want the round's error", name, failAt, err)
			}

			if got := errors.Is(err, ErrPartlyDone); got != (failAt > 1) {
				t.Errorf("%s, round %d: marked ErrPartlyDone = %v", name, failAt, got)
			}
		}
	}
}

func TestBatchedOperations_ANegativeOffsetEndsThem(t *testing.T) {
	for name, run := range batchedOperations() {
		invoker := &scriptedInvoker{reply: func(int, bin.Encoder) (bin.Encoder, error) {
			return &tg.MessagesAffectedHistory{Offset: -1}, nil
		}}

		err := run(newWrapperWithInvoker(invoker))
		if err != nil || invoker.calls != 1 {
			t.Errorf("%s: err = %v after %d requests, want nil after 1", name, err, invoker.calls)
		}
	}
}
