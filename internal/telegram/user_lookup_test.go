package telegram

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// contactsInvoker answers contacts.getContacts with one user and hands every
// dialog request to dialogs.
type contactsInvoker struct {
	contact *tg.User
	err     error
	asked   atomic.Int32
	dialogs tg.Invoker
}

func (c *contactsInvoker) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	if _, ok := input.(*tg.ContactsGetContactsRequest); !ok {
		return c.dialogs.Invoke(ctx, input, output) //nolint:wrapcheck // a pass-through fake.
	}

	c.asked.Add(1)

	if c.err != nil {
		return c.err
	}

	return encodeAndDecode(&tg.ContactsContacts{Users: []tg.UserClass{c.contact}}, output)
}

func TestResolvePeer_ContactNeedsNoDialogRequest(t *testing.T) {
	dialogs := &fakeInvoker{response: &tg.MessagesDialogs{}}
	invoker := &contactsInvoker{contact: userWithHash(424242, 77), dialogs: dialogs}

	peer, err := newWrapperWithInvoker(invoker).ResolvePeer(t.Context(), "424242")
	if err != nil || peer.AccessHash != 77 {
		t.Errorf("ResolvePeer = %+v, %v; want the contact's hash", peer, err)
	}

	if got := dialogs.calls.Load(); got != 0 {
		t.Errorf("dialog requests = %d, want none", got)
	}
}

func TestResolvePeer_ContactsAreAskedOnceAMinute(t *testing.T) {
	for name, contactsErr := range map[string]error{"answered": nil, "failed": errTestBoom} {
		synctest.Test(t, func(t *testing.T) {
			invoker := &contactsInvoker{
				contact: userWithHash(1, 1), err: contactsErr, dialogs: &fakeInvoker{response: &tg.MessagesDialogs{}},
			}
			wrap := newWrapperWithInvoker(invoker)

			for step, want := range []int32{1, 1, 2} {
				_, err := wrap.ResolvePeer(t.Context(), "777001")
				if got := invoker.asked.Load(); err != nil || got != want {
					t.Errorf("%s, lookup %d: err = %v, contact requests = %d; want %d", name, step, err, got, want)
				}

				time.Sleep(contactsInterval / 2)
			}
		})
	}
}

// A rate limit on the contact list does not keep the dialogs from answering,
// and is reported only when they do not hold the user either.
func TestResolvePeer_FloodedContactsStillReachTheDialogs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		invoker := &contactsInvoker{
			err: tgerr.New(420, "FLOOD_WAIT_300"), dialogs: &warmUserInvoker{userID: 424242, userHash: 77},
		}
		wrap := newWrapperWithInvoker(invoker)

		peer, err := wrap.ResolvePeer(t.Context(), "424242")
		if err != nil || peer.AccessHash != 77 {
			t.Errorf("a user with a dialog = %+v, %v; want the dialog's hash", peer, err)
		}

		time.Sleep(200 * time.Second)

		_, err = wrap.ResolvePeer(t.Context(), "777001")
		if wait, flood := tgerr.AsFloodWait(err); !flood || wait != 100*time.Second {
			t.Errorf("an unknown user 200s into the wait: err = %v, want a FLOOD_WAIT of 100s", err)
		}

		if got := invoker.asked.Load(); got != 1 {
			t.Errorf("contact requests = %d, want none inside the FLOOD_WAIT", got-1)
		}
	})
}

// A cancelled contact request says nothing about the contacts.
func TestResolvePeer_CancelledContactsAreAskedAgain(t *testing.T) {
	invoker := &contactsInvoker{
		contact: userWithHash(424242, 77), err: context.Canceled,
		dialogs: &fakeInvoker{response: &tg.MessagesDialogs{}},
	}
	wrap := newWrapperWithInvoker(invoker)

	_, err := wrap.ResolvePeer(t.Context(), "424242")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want the cancellation", err)
	}

	invoker.err = nil

	peer, err := wrap.ResolvePeer(t.Context(), "424242")
	if err != nil || peer.AccessHash != 77 {
		t.Errorf("the next lookup = %+v, %v; want the contact", peer, err)
	}
}
