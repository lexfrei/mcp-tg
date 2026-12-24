package telegram

import (
	"context"
	"log/slog"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// LoginStep names the input a login is waiting for.
type LoginStep string

// The inputs Telegram can ask a user for. The email steps come in when it
// wants a login email set up, or sends the login code to the one the account has.
const (
	LoginStepPhone LoginStep = "phone"
	// LoginStepEmail asks for the address to set up, and LoginStepEmailSetupCode
	// for the code that verifies it.
	LoginStepEmail          LoginStep = "email"
	LoginStepEmailSetupCode LoginStep = "email_setup_code"
	// LoginStepEmailCode asks for a login code sent to the login email. It is a
	// step apart from the setup code because one can follow the other.
	LoginStepEmailCode LoginStep = "email_code"
	LoginStepCode      LoginStep = "code"
	LoginStepPassword  LoginStep = "password"
)

// Prompt is a request for one input from whoever can supply it.
type Prompt struct {
	Step    LoginStep
	Message string
}

// Credentials are the values the environment supplied at startup. Each is
// tried once: a login code is single-use, a rejected password will not become
// right by being resent, and a phone that took the flow to a dead end is not
// worth sending another code to.
type Credentials struct {
	Phone    string
	Code     string
	Password string
}

// LoginAPI is what the flow asks of Telegram. NewLoginAPI returns the real one;
// tests script it.
type LoginAPI interface {
	Status(ctx context.Context) (*auth.Status, error)
	SendCode(ctx context.Context, phone string, options auth.SendCodeOptions) (tg.AuthSentCodeClass, error)
	ResendCode(ctx context.Context, phone, phoneCodeHash string) (tg.AuthSentCodeClass, error)
	SignIn(ctx context.Context, phone, code, phoneCodeHash string) (*tg.AuthAuthorization, error)
	Password(ctx context.Context, password string) (*tg.AuthAuthorization, error)
	// SendEmailCode sends a code to the address to be set up as the login email.
	SendEmailCode(ctx context.Context, phone, phoneCodeHash, email string) (*tg.AccountSentEmailCode, error)
	// VerifyEmail finishes the setup; Telegram answers with the login code it sent next.
	VerifyEmail(ctx context.Context, phone, phoneCodeHash, code string) (tg.AuthSentCodeClass, error)
	// SignInWithEmail signs in with a login code sent to the login email.
	SignInWithEmail(ctx context.Context, phone, phoneCodeHash, code string) (*tg.AuthAuthorization, error)
}

// ErrSignUpNotSupported means the phone has no Telegram account. Creating one
// is a different flow with its own terms of service, and this server does not
// offer it.
var ErrSignUpNotSupported = errors.New("this phone number has no telegram account; sign-up is not supported here")

// ErrLoginInputRequired means the flow reached a step nothing configured can
// answer; a human has to.
var ErrLoginInputRequired = errors.New("telegram login needs input")

// ErrTooManyLoginAttempts is returned once a step has been answered wrongly
// maxLoginAttempts times; the flow starts over from the phone.
var ErrTooManyLoginAttempts = errors.New("too many failed telegram login attempts, starting over")

// ErrLoginInProgress is returned to a call that finds the login held by
// another caller: the login the server runs at startup, or another tool call.
var ErrLoginInProgress = errors.New("a telegram login is already in progress, retry once it finishes")

// ErrNotConnected is returned to a request made before the server's first
// connection to Telegram is up.
var ErrNotConnected = errors.New("not connected to telegram yet, retry in a few seconds; " +
	"if this goes on, check the network and TELEGRAM_PROXY")

// loginWait is how long a tool call waits for a login another caller is
// running. It has to outlast the session probe at startup, or a client that
// calls a tool as soon as it connects is refused on every start.
const loginWait = 10 * time.Second

// maxLoginAttempts bounds wrong answers per step before the flow resets, so a
// caller retrying in a loop stops short of Telegram's flood limits.
const maxLoginAttempts = 3

// Login is a process-wide, step-wise Telegram login: SendCode → SignIn →
// Password, with the email steps where Telegram asks for them, driven one answer at a time. It exists because MCP 2026-07-28
// removed server-initiated elicitation — a tool handler can only ask for one
// input per round trip and must resume from remembered state on the retry —
// and gotd's Flow.Run is a single blocking call with no such seam.
type Login struct {
	api    LoginAPI
	env    Credentials
	logger *slog.Logger
	onDone func()

	// busy holds a value while a caller drives the flow. It is a channel and
	// not a mutex because a login RPC can sleep out any delay Telegram names,
	// and a waiter has to be able to give up.
	busy chan struct{}
	// reserved is set while busy is held by Reserve rather than by a caller
	// driving the flow.
	reserved atomic.Bool

	step LoginStep
	// reason is why step is being asked again. It is kept until step gets an
	// answer: the caller that got it may be the startup login, which asks nobody.
	reason   string
	probed   bool
	phone    string
	codeHash string
	// emailPattern is the masked address the current email code went to.
	emailPattern string
	envUsed      map[LoginStep]bool
	attempts     map[LoginStep]int
	// corrections counts the addresses given in place of the one first
	// entered. It is apart from attempts so that accepted ones do not use up
	// the code's tries.
	corrections int

	// limitedUntil is when the rate limit reported by RateLimited ends.
	limitedUntil atomic.Pointer[time.Time]

	done     atomic.Bool
	doneOnce sync.Once
}

// NewLogin starts at the phone step. onDone runs exactly once, after the
// account is authorized, whichever path got it there.
func NewLogin(api LoginAPI, env Credentials, logger *slog.Logger, onDone func()) *Login {
	return &Login{
		api:      api,
		env:      env,
		logger:   logger,
		onDone:   onDone,
		busy:     make(chan struct{}, 1),
		step:     LoginStepPhone,
		envUsed:  make(map[LoginStep]bool),
		attempts: make(map[LoginStep]int),
	}
}

// Done reports whether the account is authorized. Lock-free, since every tool
// call reads it.
func (login *Login) Done() bool {
	return login.done.Load()
}

// RateLimited records that the running login is sleeping out a delay Telegram
// named, so a tool call that meets it can say when to come back.
func (login *Login) RateLimited(wait time.Duration) {
	until := time.Now().Add(wait)
	login.limitedUntil.Store(&until)
}

// Reserve takes the login before Telegram is connected, for the RunUnattended
// that follows once it is, so that a call served in between neither reaches
// for the connection nor spends the environment's credentials. Calling it
// again before that RunUnattended blocks.
func (login *Login) Reserve() {
	login.busy <- struct{}{}

	login.reserved.Store(true)
}

// Await holds a request back while the login is taken, no longer than Next
// does. It returns nil whether or not the login that finished succeeded.
func (login *Login) Await(ctx context.Context) error {
	if login.done.Load() {
		return nil
	}

	err := login.acquireForCall(ctx)
	if err != nil {
		return err
	}

	login.release()

	return nil
}

// Guard returns next with Await in front of every request. The login's own
// requests must not go through it: they are made with the login taken.
func (login *Login) Guard(next tg.Invoker) tg.Invoker {
	return guardedInvoker{login: login, next: next}
}

type guardedInvoker struct {
	login *Login
	next  tg.Invoker
}

func (guarded guardedInvoker) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	err := guarded.login.Await(ctx)
	if err != nil {
		return err
	}

	return guarded.next.Invoke(ctx, input, output) //nolint:wrapcheck // pass-through of the API error.
}

// Probe asks Telegram whether the stored session is authorized. Only
// "authorized" is latched: an unauthorized answer leaves the flow pending, and
// any other error is returned with the state unchanged, because a network
// failure says nothing about the session.
func (login *Login) Probe(ctx context.Context) error {
	err := login.acquire(ctx)
	if err != nil {
		return err
	}
	defer login.release()

	_, err = login.probeLocked(ctx)

	return err
}

// RunUnattended probes the session and drives the flow as far as the
// environment carries it, holding the flow throughout: a tool call let in
// between the two would spend the environment's credentials itself. It ends
// authorized, with ErrLoginInputRequired naming the first step nobody
// configured, or with the error that stopped it.
func (login *Login) RunUnattended(ctx context.Context) error {
	if !login.reserved.CompareAndSwap(true, false) {
		err := login.acquire(ctx)
		if err != nil {
			return err
		}
	}
	defer login.release()

	prompt, err := login.next(ctx, "", "")
	if err != nil {
		return err
	}

	if prompt != nil {
		//nolint:wrapcheck // Mark adds the sentinel; the message names the missing step.
		return errors.Mark(errors.Newf("telegram login needs the %s and nothing configured supplies it", prompt.Step),
			ErrLoginInputRequired)
	}

	return nil
}

// Next feeds one answer to the flow and returns the next prompt, or nil once
// the account is authorized. An empty step means "whatever the flow is waiting
// for"; a step the flow has already left is stale and its answer is dropped.
// An empty answer takes the step's value from the environment if that value
// has not been tried yet, otherwise the prompt comes back unchanged. Steps
// the environment can answer are consumed in a row, so a human is only ever
// asked for what nothing else supplied. While another caller holds the flow it
// waits briefly and then answers ErrLoginInProgress.
func (login *Login) Next(ctx context.Context, step LoginStep, answer string) (*Prompt, error) {
	err := login.acquireForCall(ctx)
	if err != nil {
		return nil, err
	}
	defer login.release()

	return login.next(ctx, step, answer)
}

func (login *Login) limitLeft() time.Duration {
	until := login.limitedUntil.Load()
	if until == nil {
		return 0
	}

	return time.Until(*until)
}

func (login *Login) release() {
	<-login.busy
}

// acquire waits for the flow for as long as ctx lives.
func (login *Login) acquire(ctx context.Context) error {
	select {
	case login.busy <- struct{}{}:
		return nil
	case <-ctx.Done():
		return errors.Wrap(ctx.Err(), "waiting for the telegram login")
	}
}

// acquireForCall waits for the flow no longer than loginWait, and not at all
// when a reported rate limit is known to outlast that.
func (login *Login) acquireForCall(ctx context.Context) error {
	if login.limitLeft() > loginWait {
		return login.inProgress()
	}

	waitCtx, cancel := context.WithTimeout(ctx, loginWait)
	defer cancel()

	err := login.acquire(waitCtx)
	if err != nil && ctx.Err() == nil {
		return login.inProgress()
	}

	return err
}

func (login *Login) inProgress() error {
	if login.reserved.Load() {
		return ErrNotConnected
	}

	left := login.limitLeft()
	if left <= 0 {
		return ErrLoginInProgress
	}

	return errors.Wrapf(ErrLoginInProgress, "telegram rate-limited the login, retry after %ds",
		int(math.Ceil(left.Seconds())))
}

// next is Next for a caller that holds the flow.
func (login *Login) next(ctx context.Context, step LoginStep, answer string) (*Prompt, error) {
	if login.done.Load() {
		return nil, nil //nolint:nilnil // nil prompt with nil error is the "authorized" answer by contract.
	}

	// A pending flow re-checks the session before asking anyone: the startup
	// probe may have failed on a network error rather than on a real 401.
	if !login.probed {
		authorized, err := login.probeLocked(ctx)
		if err != nil || authorized {
			return nil, err
		}
	}

	if step == "" {
		step = login.step
	}

	if step != login.step {
		login.logger.Warn("telegram login answer for a step the flow already left",
			"answered", step, "current", login.step)

		return login.prompt(""), nil
	}

	return login.drive(ctx, step, answer)
}

// drive applies the answer and keeps going while the environment can answer
// the step the flow moved to, so a human is only asked for what nothing else
// supplies. Caller holds the flow.
func (login *Login) drive(ctx context.Context, step LoginStep, answer string) (*Prompt, error) {
	for {
		if answer == "" {
			answer = login.takeEnv()
			if answer == "" {
				return login.prompt(""), nil
			}
		}

		prompt, err := login.advance(ctx, answer)
		if err != nil || prompt == nil || prompt.Step == step {
			return prompt, err
		}

		step, answer = prompt.Step, ""
	}
}

func (login *Login) takeEnv() string {
	if login.envUsed[login.step] {
		return ""
	}

	var value string

	switch login.step {
	case LoginStepPhone:
		value = login.env.Phone
	case LoginStepCode:
		value = login.env.Code
	case LoginStepPassword:
		value = login.env.Password
	case LoginStepEmail, LoginStepEmailSetupCode, LoginStepEmailCode:
		return ""
	}

	if value != "" {
		login.envUsed[login.step] = true
	}

	return value
}

func (login *Login) advance(ctx context.Context, answer string) (*Prompt, error) {
	login.reason = ""

	switch login.step {
	case LoginStepPhone:
		return login.sendCode(ctx, strings.TrimSpace(answer))
	case LoginStepEmail:
		return login.sendEmailCode(ctx, strings.TrimSpace(answer))
	case LoginStepEmailSetupCode:
		return login.answerEmailSetup(ctx, strings.TrimSpace(answer))
	case LoginStepEmailCode:
		return login.signInWithEmail(ctx, strings.TrimSpace(answer))
	case LoginStepCode:
		return login.signIn(ctx, strings.TrimSpace(answer))
	case LoginStepPassword:
		// Verbatim: a 2FA password may legitimately begin or end with spaces.
		return login.checkPassword(ctx, answer)
	default:
		//nolint:wrapcheck // a programming error in this file, not a wrapped cause.
		return nil, errors.Newf("telegram login: unknown step %q", login.step)
	}
}

func (login *Login) sendCode(ctx context.Context, phone string) (*Prompt, error) {
	sent, err := login.api.SendCode(ctx, phone, auth.SendCodeOptions{})
	if err != nil {
		return login.stepFailed(err, "that phone number was rejected", "PHONE_NUMBER_INVALID")
	}

	return login.codeSent(phone, sent)
}

func (login *Login) codeSent(phone string, sent tg.AuthSentCodeClass) (*Prompt, error) {
	switch code := sent.(type) {
	case *tg.AuthSentCode:
		login.phone, login.codeHash = phone, code.PhoneCodeHash

		switch sentTo := code.Type.(type) {
		case *tg.AuthSentCodeTypeSetUpEmailRequired:
			login.step = LoginStepEmail
		case *tg.AuthSentCodeTypeEmailCode:
			login.step, login.emailPattern = LoginStepEmailCode, sentTo.EmailPattern
		default:
			login.step = LoginStepCode
		}

		login.logger.Info("telegram login code sent", "via", code.Type.TypeName(), "timeout", code.Timeout)

		return login.prompt(""), nil
	case *tg.AuthSentCodeSuccess:
		// The success carries an authorization, and one of its two shapes says
		// the phone has no account. Latching that as a login would arm the
		// revocation guard, and the first real call would then be reported as
		// a revoked session rather than a missing account.
		if _, ok := code.Authorization.(*tg.AuthAuthorization); !ok {
			login.reset()

			return nil, ErrSignUpNotSupported
		}

		login.finish()

		return nil, nil //nolint:nilnil // authorized without a code step.
	default:
		//nolint:wrapcheck // a shape Telegram is not documented to return; nothing to wrap.
		return nil, errors.Newf("telegram login: unexpected sent code type %T", sent)
	}
}

func (login *Login) signIn(ctx context.Context, code string) (*Prompt, error) {
	_, err := login.api.SignIn(ctx, login.phone, code, login.codeHash)
	if tgerr.Is(err, "PHONE_CODE_EXPIRED") {
		return login.resendCode(ctx)
	}

	return login.signedIn(err)
}

// signedIn moves the flow by the outcome of a sign-in with either kind of code.
// auth.signIn documents only PHONE_CODE_INVALID for a wrong one; CODE_INVALID is
// account.verifyEmail's answer to a wrong emailed code, taken here in case an
// emailed login code gets it too.
func (login *Login) signedIn(err error) (*Prompt, error) {
	if err == nil {
		login.finish()

		return nil, nil //nolint:nilnil // authorized.
	}

	var signUp *auth.SignUpRequired
	if errors.As(err, &signUp) {
		login.reset()

		return nil, ErrSignUpNotSupported
	}

	return login.stepFailed(err, "that code was rejected", "PHONE_CODE_INVALID", "CODE_INVALID")
}

func (login *Login) sendEmailCode(ctx context.Context, email string) (*Prompt, error) {
	sent, err := login.api.SendEmailCode(ctx, login.phone, login.codeHash, email)
	if err != nil {
		return login.stepFailed(err, "that email address was rejected", "EMAIL_INVALID", "EMAIL_NOT_ALLOWED")
	}

	login.step, login.emailPattern = LoginStepEmailSetupCode, sent.EmailPattern
	login.logger.Info("telegram login email code sent")

	return login.prompt(""), nil
}

func (login *Login) signInWithEmail(ctx context.Context, code string) (*Prompt, error) {
	_, err := login.api.SignInWithEmail(ctx, login.phone, login.codeHash, code)

	return login.signedIn(err)
}

// answerEmailSetup takes the emailed code, or an address to send one to in
// place of a mistyped one.
func (login *Login) answerEmailSetup(ctx context.Context, answer string) (*Prompt, error) {
	if !strings.Contains(answer, "@") {
		return login.verifyEmail(ctx, answer)
	}

	if login.corrections == maxLoginAttempts {
		login.reset()

		return nil, ErrTooManyLoginAttempts
	}

	login.corrections++

	return login.sendEmailCode(ctx, answer)
}

func (login *Login) verifyEmail(ctx context.Context, code string) (*Prompt, error) {
	sent, err := login.api.VerifyEmail(ctx, login.phone, login.codeHash, code)

	switch {
	case err == nil:
		return login.codeSent(login.phone, sent)
	case tgerr.Is(err, "EMAIL_VERIFY_EXPIRED"):
		login.step = LoginStepEmail

		return login.countAttempt("the code sent to the email expired")
	case tgerr.Is(err, "EMAIL_INVALID", "EMAIL_NOT_ALLOWED"):
		login.step = LoginStepEmail

		return login.countAttempt("that email address was rejected")
	default:
		return login.stepFailed(err, "that code was rejected", "CODE_INVALID")
	}
}

func (login *Login) resendCode(ctx context.Context) (*Prompt, error) {
	sent, err := login.api.ResendCode(ctx, login.phone, login.codeHash)
	if err != nil {
		return login.stepFailed(errors.Wrap(err, "resending the expired code"), "")
	}

	prompt, err := login.codeSent(login.phone, sent)
	if err != nil || prompt == nil || prompt.Step == LoginStepEmail {
		return prompt, err
	}

	login.logger.Warn("telegram login code expired, a new one was sent")

	return login.countAttempt("the code expired, a new one was sent")
}

func (login *Login) checkPassword(ctx context.Context, password string) (*Prompt, error) {
	_, err := login.api.Password(ctx, password)
	if err == nil {
		login.finish()

		return nil, nil //nolint:nilnil // authorized.
	}

	if errors.Is(err, auth.ErrPasswordInvalid) {
		return login.countAttempt("that password was rejected")
	}

	return login.stepFailed(err, "")
}

// stepFailed sorts a step's error: one of the rejections re-asks the step for
// the given reason, a request for the 2FA password or a fresh start is obeyed
// from any step, anything else is somebody else's problem.
func (login *Login) stepFailed(err error, reason string, rejections ...string) (*Prompt, error) {
	switch {
	case tgerr.Is(err, rejections...):
		return login.countAttempt(reason)
	case errors.Is(err, auth.ErrPasswordAuthNeeded), tgerr.Is(err, "SESSION_PASSWORD_NEEDED"):
		login.step = LoginStepPassword
		login.logger.Info("telegram login needs the 2FA password")

		return login.prompt(""), nil
	case tgerr.Is(err, "AUTH_RESTART"):
		return login.restart("telegram asked to start over")
	case tgerr.Is(err, "PHONE_CODE_EXPIRED", "PHONE_HASH_EXPIRED"):
		return login.restart("the login expired and has to start over")
	default:
		// The step may have gone through and only its answer been lost.
		login.probed = false

		return nil, err
	}
}

// restart goes back to the phone step because Telegram said so.
func (login *Login) restart(reason string) (*Prompt, error) {
	login.logger.Warn("telegram login starts over", "reason", reason)

	// Counted, not just obeyed: a server answering this to every SendCode
	// would otherwise have the elicitation branch asking forever, since
	// that branch loops inside one call and has no round-trip budget to
	// stop it.
	// Counted on the step the reset lands on, since that is where the next
	// one will read it: counting the step being left would start from zero
	// every time and never reach the limit.
	attempts := login.attempts[LoginStepPhone] + 1
	login.reset()

	if attempts >= maxLoginAttempts {
		// Counter cleared with the rest of the state, as countAttempt does:
		// giving up starts the flow over, so the next caller gets its own
		// three tries rather than inheriting a spent budget.
		return nil, ErrTooManyLoginAttempts
	}

	login.attempts[LoginStepPhone] = attempts

	return login.prompt(reason), nil
}

func (login *Login) countAttempt(reason string) (*Prompt, error) {
	login.attempts[login.step]++
	login.logger.Warn("telegram login step rejected", "step", login.step, "attempt", login.attempts[login.step])

	if login.attempts[login.step] >= maxLoginAttempts {
		login.reset()

		return nil, ErrTooManyLoginAttempts
	}

	return login.prompt(reason), nil
}

// probeLocked reports whether the session is authorized, finishing the flow
// when it is. Caller holds the flow.
func (login *Login) probeLocked(ctx context.Context) (bool, error) {
	if login.done.Load() {
		return true, nil
	}

	status, err := login.api.Status(ctx)
	if err != nil {
		return false, errors.Wrap(err, "checking the telegram session")
	}

	if !status.Authorized {
		login.probed = true

		return false, nil
	}

	var id int64
	if status.User != nil {
		id = status.User.ID
	}

	login.logger.Info("telegram session authorized", "user_id", id)
	login.finish()

	return true, nil
}

func (login *Login) finish() {
	login.done.Store(true)
	login.doneOnce.Do(func() {
		login.logger.Info("telegram login complete")

		if login.onDone != nil {
			login.onDone()
		}
	})
}

// reset returns to the phone step. Values already taken from the environment
// stay used, including the phone: the flow reaches here because that phone led
// nowhere, so re-sending to it would repeat the dead end instead of asking
// someone for a better one.
func (login *Login) reset() {
	login.step = LoginStepPhone
	login.phone, login.codeHash = "", ""
	login.attempts = make(map[LoginStep]int)
	login.corrections = 0
}

// prompt asks for the current step. An empty reason keeps the one the step is
// already being asked again for.
func (login *Login) prompt(reason string) *Prompt {
	if reason != "" {
		login.reason = reason
	}

	return &Prompt{Step: login.step, Message: promptMessage(login.step, login.emailPattern, login.reason)}
}

func promptMessage(step LoginStep, emailPattern, reason string) string {
	var base string

	switch step {
	case LoginStepPhone:
		base = "Enter your Telegram phone number (E.164 format, e.g. +12025551234)"
	case LoginStepEmail:
		base = "Telegram requires a login email for this account before it signs in; it will send login codes there. " +
			"Enter the email address to use"
	case LoginStepEmailCode:
		base = "Enter the login code Telegram sent to the email " + emailPattern
	case LoginStepEmailSetupCode:
		base = "Enter the code Telegram sent to " + emailPattern +
			" to verify it as the login email, or enter another address"
	case LoginStepCode:
		base = "Enter the Telegram authentication code sent to your device"
	case LoginStepPassword:
		base = "Enter your Telegram 2FA password"
	}

	if reason == "" {
		return base
	}

	return strings.ToUpper(reason[:1]) + reason[1:] + ". " + base
}
