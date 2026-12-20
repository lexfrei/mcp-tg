package telegram

import (
	"context"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
)

var errPastTheBound = errors.New("deleteHistory sent past maxDeleteHistoryRounds")

// deleteHistoryInvoker answers deleteHistory round n (from 1) with
// offsetAt(n). A request past the bound fails, so a loop without one ends
// the test instead of hanging it.
type deleteHistoryInvoker struct {
	offsetAt func(round int) int
	requests int
}

func (d *deleteHistoryInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	if _, ok := input.(*tg.MessagesDeleteHistoryRequest); !ok {
		return errors.Wrapf(errUnexpectedRequest, "%T", input)
	}

	d.requests++
	if d.requests > maxDeleteHistoryRounds {
		return errPastTheBound
	}

	return encodeAndDecode(&tg.MessagesAffectedHistory{Offset: d.offsetAt(d.requests)}, output)
}

func deleteHistoryOf(invoker *deleteHistoryInvoker) error {
	return newWrapperWithInvoker(invoker).DeleteHistory(context.Background(), InputPeer{Type: PeerUser, ID: 1, AccessHash: 2}, true)
}

func TestDeleteHistory_RepeatsUntilTheOffsetIsZero(t *testing.T) {
	offsets := []int{5, 3, 0}
	invoker := &deleteHistoryInvoker{offsetAt: func(round int) int { return offsets[round-1] }}

	err := deleteHistoryOf(invoker)
	if err != nil || invoker.requests != len(offsets) {
		t.Errorf("err = %v after %d requests, want nil after %d", err, invoker.requests, len(offsets))
	}
}

func TestDeleteHistory_ANegativeOffsetEndsIt(t *testing.T) {
	invoker := &deleteHistoryInvoker{offsetAt: func(int) int { return -1 }}

	err := deleteHistoryOf(invoker)
	if err != nil || invoker.requests != 1 {
		t.Errorf("err = %v after %d requests, want nil after 1", err, invoker.requests)
	}
}

func TestDeleteHistory_AZeroOnTheLastRoundEndsIt(t *testing.T) {
	invoker := &deleteHistoryInvoker{offsetAt: func(round int) int {
		if round == maxDeleteHistoryRounds {
			return 0
		}

		return 7
	}}

	err := deleteHistoryOf(invoker)
	if err != nil || invoker.requests != maxDeleteHistoryRounds {
		t.Errorf("err = %v after %d requests, want nil after %d", err, invoker.requests, maxDeleteHistoryRounds)
	}
}

func TestDeleteHistory_RepeatsAConstantOffsetUpToTheBound(t *testing.T) {
	invoker := &deleteHistoryInvoker{offsetAt: func(int) int { return 7 }}

	err := deleteHistoryOf(invoker)
	if !errors.Is(err, ErrDeleteHistoryIncomplete) || invoker.requests != maxDeleteHistoryRounds {
		t.Errorf("err = %v after %d requests, want ErrDeleteHistoryIncomplete after %d",
			err, invoker.requests, maxDeleteHistoryRounds)
	}
}
