package telegram

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// slowStartup starts a startup login whose auth.sendCode takes delay, and
// returns once that request is in flight. The channel carries its result.
func slowStartup(t *testing.T, delay time.Duration) (*Login, <-chan error) {
	t.Helper()

	api := &fakeLoginAPI{
		sendCode: func(string) (tg.AuthSentCodeClass, error) {
			time.Sleep(delay)

			return sentCode("h1")
		},
	}
	login, _ := newTestLogin(api, Credentials{Phone: "+15550100"})
	finished := make(chan error, 1)

	go func() { finished <- login.RunUnattended(t.Context()) }()

	synctest.Wait()

	return login, finished
}

func TestLogin_CallDuringALongStartupLoginIsAnswered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		login, finished := slowStartup(t, time.Hour)
		start := time.Now()

		_, err := login.Next(t.Context(), "", "")
		if !errors.Is(err, ErrLoginInProgress) {
			t.Fatalf("got %v, want ErrLoginInProgress", err)
		}

		if waited := time.Since(start); waited != loginWait {
			t.Errorf("the call waited %s, want %s", waited, loginWait)
		}

		err = <-finished
		if !errors.Is(err, ErrLoginInputRequired) {
			t.Errorf("the startup login must run on undisturbed, got %v", err)
		}
	})
}

func TestLogin_CallDuringAReportedRateLimitIsAnsweredAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		login, finished := slowStartup(t, time.Hour)
		login.RateLimited(time.Hour)
		time.Sleep(time.Minute)

		start := time.Now()

		_, err := login.Next(t.Context(), "", "")
		if !errors.Is(err, ErrLoginInProgress) {
			t.Fatalf("got %v, want ErrLoginInProgress", err)
		}

		if waited := time.Since(start); waited != 0 {
			t.Errorf("the call waited %s, want an answer at once", waited)
		}

		if !strings.Contains(err.Error(), "retry after 3540s") {
			t.Errorf("the error must carry the remaining delay, got: %v", err)
		}

		<-finished
	})
}

// A saved session's probe holds the login too, so a client that calls a tool
// right after connecting has to be held for it rather than refused.
func TestLogin_CallDuringAShortStartupLoginWaitsForIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := &fakeLoginAPI{status: func() (*auth.Status, error) {
			time.Sleep(time.Second)

			return &auth.Status{Authorized: true}, nil
		}}
		login, _ := newTestLogin(api, Credentials{})

		go func() { _ = login.RunUnattended(t.Context()) }()

		synctest.Wait()

		p, err := login.Next(t.Context(), "", "")
		mustDone(t, login, p, err)

		if len(api.calls) != 1 {
			t.Errorf("the waiting call must reuse the finished login, calls: %v", api.calls)
		}
	})
}

func TestLogin_CancelledCallStopsWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		login, finished := slowStartup(t, time.Hour)
		start := time.Now()

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()

		_, err := login.Next(ctx, "", "")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v, want the caller's own context error", err)
		}

		if waited := time.Since(start); waited != time.Second {
			t.Errorf("the call waited %s after its context died at 1s", waited)
		}

		<-finished
	})
}

// The startup login outwaits a tool call that got to the login first: an
// ErrLoginInProgress there would fail the start of the server.
func TestLogin_StartupWaitsForACallHoweverLong(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := &fakeLoginAPI{status: func() (*auth.Status, error) {
			time.Sleep(6 * loginWait)

			return &auth.Status{Authorized: true}, nil
		}}
		login, _ := newTestLogin(api, Credentials{})

		go func() { _, _ = login.Next(t.Context(), "", "") }()

		synctest.Wait()

		err := login.RunUnattended(t.Context())
		if err != nil {
			t.Fatalf("the startup login must wait for the call, got %v", err)
		}
	})
}

// recordedInvoker counts the requests that reach Telegram.
type recordedInvoker int

func (sent *recordedInvoker) Invoke(context.Context, bin.Encoder, bin.Decoder) error {
	*sent++

	return nil
}

func TestLogin_ReservedAnswersThatTelegramIsNotConnected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sent recordedInvoker

		login, _ := newTestLogin(&fakeLoginAPI{}, Credentials{Phone: "+15550100"})
		login.Reserve()

		start := time.Now()

		_, err := login.Next(t.Context(), "", "")
		if !errors.Is(err, ErrNotConnected) || time.Since(start) != loginWait {
			t.Errorf("got %v after %s, want ErrNotConnected after %s", err, time.Since(start), loginWait)
		}

		err = login.Guard(&sent).Invoke(t.Context(), nil, nil)
		if !errors.Is(err, ErrNotConnected) || sent != 0 {
			t.Errorf("a request before the connection: got %v with %d sent, want ErrNotConnected and none", err, sent)
		}
	})
}

// The credentials belong to the startup login even when a call arrived first.
func TestLogin_ReservedIsHandedToRunUnattended(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sent recordedInvoker

		api := &fakeLoginAPI{
			sendCode: func(string) (tg.AuthSentCodeClass, error) { return sentCode("h1") },
			signIn: func(string, string, string) (*tg.AuthAuthorization, error) {
				return nil, tgerr.New(400, "PHONE_CODE_INVALID")
			},
		}
		login, _ := newTestLogin(api, Credentials{Phone: "+15550100", Code: "11111"})
		login.Reserve()

		prompts := make(chan *Prompt, 1)

		go func() {
			prompt, _ := login.Next(t.Context(), "", "")
			prompts <- prompt
		}()

		synctest.Wait()

		if len(api.calls) != 0 {
			t.Fatalf("a call before the connection reached the login: %v", api.calls)
		}

		err := login.RunUnattended(t.Context())
		if !errors.Is(err, ErrLoginInputRequired) {
			t.Fatalf("got %v, want ErrLoginInputRequired", err)
		}

		prompt := <-prompts
		mustPrompt(t, prompt, nil, LoginStepCode)

		if !strings.Contains(prompt.Message, "That code was rejected") {
			t.Errorf("the prompt must say why the configured code did not do, got %q", prompt.Message)
		}

		err = login.Guard(&sent).Invoke(t.Context(), nil, nil)
		if err != nil || sent != 1 {
			t.Errorf("a request after the startup login must go through, got %v with %d sent", err, sent)
		}
	})
}
