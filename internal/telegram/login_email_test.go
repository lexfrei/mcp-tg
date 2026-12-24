package telegram

import (
	"context"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

const emailPattern = "a***@example.com"

func emailSetupRequired(hash string) (tg.AuthSentCodeClass, error) {
	return &tg.AuthSentCode{PhoneCodeHash: hash, Type: &tg.AuthSentCodeTypeSetUpEmailRequired{}}, nil
}

func emailCodeSent(hash string) (tg.AuthSentCodeClass, error) {
	return &tg.AuthSentCode{
		PhoneCodeHash: hash, Type: &tg.AuthSentCodeTypeEmailCode{EmailPattern: emailPattern, Length: 6},
	}, nil
}

// emailSetupAPI is an account Telegram asks to set up a login email.
func emailSetupAPI() *fakeLoginAPI {
	return &fakeLoginAPI{
		sendCode:  func(string) (tg.AuthSentCodeClass, error) { return emailSetupRequired("h1") },
		sendEmail: func(string) (*tg.AccountSentEmailCode, error) { return sentEmail(), nil },
		verify:    func(string) (tg.AuthSentCodeClass, error) { return sentCode("h2") },
		signIn: func(string, string, string) (*tg.AuthAuthorization, error) {
			return &tg.AuthAuthorization{}, nil
		},
	}
}

func sentEmail() *tg.AccountSentEmailCode {
	return &tg.AccountSentEmailCode{EmailPattern: emailPattern, Length: 6}
}

// loginAt returns a login that has reached step by the given answers.
func loginAt(t *testing.T, api *fakeLoginAPI, step LoginStep, answers ...string) *Login {
	t.Helper()

	login, _ := newTestLogin(api, Credentials{Phone: "+15550100"})

	p, err := login.Next(t.Context(), "", "")
	for _, answer := range answers {
		if err != nil {
			t.Fatalf("on the way to %s: %v", step, err)
		}

		p, err = login.Next(t.Context(), p.Step, answer)
	}

	mustPrompt(t, p, err, step)

	return login
}

func TestLogin_EmailSetupGoesOnToTheLoginCode(t *testing.T) {
	api := emailSetupAPI()
	login, _ := newTestLogin(api, Credentials{Phone: "+15550100", Code: "12345"})

	p, err := login.Next(t.Context(), "", "")
	mustPrompt(t, p, err, LoginStepEmail)

	p, err = login.Next(t.Context(), LoginStepEmail, " a@example.com ")
	p = mustPrompt(t, p, err, LoginStepEmailSetupCode)

	if !strings.Contains(p.Message, emailPattern) {
		t.Errorf("the prompt must name the address the code went to, got %q", p.Message)
	}

	// The configured code answers the login code, never the emailed one.
	p, err = login.Next(t.Context(), LoginStepEmailSetupCode, "777")
	mustDone(t, login, p, err)

	want := "status sendCode:+15550100 sendEmail:a@example.com@h1 verify:777@h1 signIn:12345@h2"
	if got := strings.Join(api.calls, " "); got != want {
		t.Errorf("calls:\n got %s\nwant %s", got, want)
	}
}

func TestLogin_EmailedLoginCodeSignsInAsAnEmailVerification(t *testing.T) {
	api := &fakeLoginAPI{
		sendCode: func(string) (tg.AuthSentCodeClass, error) { return emailCodeSent("h1") },
		signInEmail: func(code string) (*tg.AuthAuthorization, error) {
			if code != "ok" {
				return nil, tgerr.New(400, "PHONE_CODE_INVALID")
			}

			return nil, auth.ErrPasswordAuthNeeded
		},
		password: func(string) (*tg.AuthAuthorization, error) { return &tg.AuthAuthorization{}, nil },
	}
	login := loginAt(t, api, LoginStepEmailCode)

	p, err := login.Next(t.Context(), LoginStepEmailCode, "bad")
	p = mustPrompt(t, p, err, LoginStepEmailCode)

	if !strings.Contains(p.Message, "rejected") || !strings.Contains(p.Message, emailPattern) {
		t.Errorf("the re-ask must say why and where the code went, got %q", p.Message)
	}

	p, err = login.Next(t.Context(), LoginStepEmailCode, "ok")
	mustPrompt(t, p, err, LoginStepPassword)

	p, err = login.Next(t.Context(), LoginStepPassword, "secret")
	mustDone(t, login, p, err)
}

// Telegram may mail the login code to the address it has just verified. The two
// emailed codes are then asked for in a row and must not be taken for each other.
func TestLogin_LoginCodeCanGoToTheEmailJustSetUp(t *testing.T) {
	api := emailSetupAPI()
	api.verify = func(code string) (tg.AuthSentCodeClass, error) {
		if code != "setup" {
			return nil, tgerr.New(400, "CODE_INVALID")
		}

		return emailCodeSent("h2")
	}
	api.signInEmail = func(code string) (*tg.AuthAuthorization, error) {
		if code != "login" {
			return nil, tgerr.New(400, "PHONE_CODE_INVALID")
		}

		return &tg.AuthAuthorization{}, nil
	}
	login := loginAt(t, api, LoginStepEmailSetupCode, "a@example.com")

	for range maxLoginAttempts - 1 {
		p, err := login.Next(t.Context(), LoginStepEmailSetupCode, "bad")
		mustPrompt(t, p, err, LoginStepEmailSetupCode)
	}

	p, err := login.Next(t.Context(), LoginStepEmailSetupCode, "setup")
	p = mustPrompt(t, p, err, LoginStepEmailCode)

	if p.Message == promptMessage(LoginStepEmailSetupCode, emailPattern, "") {
		t.Errorf("both emailed codes are asked for in the same words: %q", p.Message)
	}

	p, err = login.Next(t.Context(), LoginStepEmailSetupCode, "setup")
	mustPrompt(t, p, err, LoginStepEmailCode)

	if last := api.calls[len(api.calls)-1]; last != "verify:setup@h1" {
		t.Errorf("a repeated setup answer must be dropped, but it was sent as %s", last)
	}

	p, err = login.Next(t.Context(), LoginStepEmailCode, "bad")
	mustPrompt(t, p, err, LoginStepEmailCode)

	p, err = login.Next(t.Context(), LoginStepEmailCode, "login")
	mustDone(t, login, p, err)
}

func TestLogin_EmailStepRejections(t *testing.T) {
	cases := map[string]struct {
		step   LoginStep
		code   string
		landed LoginStep
	}{
		"bad address":              {LoginStepEmail, "EMAIL_INVALID", LoginStepEmail},
		"refused address":          {LoginStepEmail, "EMAIL_NOT_ALLOWED", LoginStepEmail},
		"login expired":            {LoginStepEmail, "PHONE_HASH_EXPIRED", LoginStepPhone},
		"password wanted":          {LoginStepEmail, "SESSION_PASSWORD_NEEDED", LoginStepPassword},
		"bad code":                 {LoginStepEmailSetupCode, "CODE_INVALID", LoginStepEmailSetupCode},
		"expired code":             {LoginStepEmailSetupCode, "EMAIL_VERIFY_EXPIRED", LoginStepEmail},
		"address refused late":     {LoginStepEmailSetupCode, "EMAIL_NOT_ALLOWED", LoginStepEmail},
		"login expired with code":  {LoginStepEmailSetupCode, "PHONE_CODE_EXPIRED", LoginStepPhone},
		"telegram asks to restart": {LoginStepEmailSetupCode, "AUTH_RESTART", LoginStepPhone},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			api := emailSetupAPI()
			answers := []string{}

			if tc.step == LoginStepEmailSetupCode {
				answers = []string{"a@example.com"}
				api.verify = func(string) (tg.AuthSentCodeClass, error) { return nil, tgerr.New(400, tc.code) }
			} else {
				api.sendEmail = func(string) (*tg.AccountSentEmailCode, error) { return nil, tgerr.New(400, tc.code) }
			}

			login := loginAt(t, api, tc.step, answers...)

			p, err := login.Next(t.Context(), tc.step, "answer")
			p = mustPrompt(t, p, err, tc.landed)

			if tc.landed != LoginStepPassword && p.Message == promptMessage(tc.landed, emailPattern, "") {
				t.Errorf("the prompt must say why it is asked again, got %q", p.Message)
			}
		})
	}
}

func TestLogin_RepeatedEmailRejectionsGiveUp(t *testing.T) {
	api := emailSetupAPI()
	api.verify = func(string) (tg.AuthSentCodeClass, error) { return nil, tgerr.New(400, "EMAIL_VERIFY_EXPIRED") }
	login := loginAt(t, api, LoginStepEmail)

	var err error

	for range maxLoginAttempts {
		_, err = login.Next(t.Context(), LoginStepEmail, "a@example.com")
		if err != nil {
			t.Fatalf("email: %v", err)
		}

		_, err = login.Next(t.Context(), LoginStepEmailSetupCode, "777")
	}

	if !errors.Is(err, ErrTooManyLoginAttempts) {
		t.Errorf("got %v, want ErrTooManyLoginAttempts", err)
	}
}

// auth.resendCode is for a code sent to the phone; an expired emailed one
// starts the login over.
func TestLogin_ExpiredEmailedLoginCodeStartsOver(t *testing.T) {
	api := &fakeLoginAPI{
		sendCode: func(string) (tg.AuthSentCodeClass, error) { return emailCodeSent("h1") },
		signInEmail: func(string) (*tg.AuthAuthorization, error) {
			return nil, tgerr.New(400, "PHONE_CODE_EXPIRED")
		},
	}
	login := loginAt(t, api, LoginStepEmailCode)

	p, err := login.Next(t.Context(), LoginStepEmailCode, "old")
	mustPrompt(t, p, err, LoginStepPhone)
}

func TestLogin_ResentCodeCanGoToTheEmail(t *testing.T) {
	api := &fakeLoginAPI{
		sendCode: func(string) (tg.AuthSentCodeClass, error) { return sentCode("h1") },
		resend:   func(string, string) (tg.AuthSentCodeClass, error) { return emailCodeSent("h2") },
		signIn: func(string, string, string) (*tg.AuthAuthorization, error) {
			return nil, tgerr.New(400, "PHONE_CODE_EXPIRED")
		},
	}
	login := loginAt(t, api, LoginStepCode)

	p, err := login.Next(t.Context(), LoginStepCode, "old")
	mustPrompt(t, p, err, LoginStepEmailCode)
}

// loginInvoker answers requests from a function and records them.
type loginInvoker struct {
	sent   []bin.Encoder
	answer func(input bin.Encoder) (bin.Encoder, error)
}

func (s *loginInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	s.sent = append(s.sent, input)

	reply, err := s.answer(input)
	if err != nil {
		return err
	}

	var buf bin.Buffer

	return errors.Wrap(errors.CombineErrors(reply.Encode(&buf), output.Decode(&buf)), "scripted answer")
}

func newScriptedLoginAPI(answer func(input bin.Encoder) (bin.Encoder, error)) (LoginAPI, *loginInvoker) {
	invoker := &loginInvoker{answer: answer}
	api := tg.NewClient(invoker)

	return NewLoginAPI(auth.NewClient(api, nil, 1, "hash"), api), invoker
}

func TestLoginAPI_EmailRequestsNameTheLogin(t *testing.T) {
	api, invoker := newScriptedLoginAPI(func(input bin.Encoder) (bin.Encoder, error) {
		if _, ok := input.(*tg.AccountSendVerifyEmailCodeRequest); ok {
			return sentEmail(), nil
		}

		sent, _ := sentCode("h2")

		return &tg.AccountEmailVerifiedLogin{Email: "a@example.com", SentCode: sent}, nil
	})

	_, err := api.SendEmailCode(t.Context(), "+15550100", "h1", "a@example.com")
	if err != nil {
		t.Fatalf("send: %v", err)
	}

	sent, err := api.VerifyEmail(t.Context(), "+15550100", "h1", "777")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}

	if code, ok := sent.(*tg.AuthSentCode); !ok || code.PhoneCodeHash != "h2" {
		t.Errorf("verification must return the sent code Telegram answers with, got %v", sent)
	}

	send, sendOK := invoker.sent[0].(*tg.AccountSendVerifyEmailCodeRequest)
	verify, verifyOK := invoker.sent[1].(*tg.AccountVerifyEmailRequest)

	if !sendOK || !verifyOK {
		t.Fatalf("sent %T and %T", invoker.sent[0], invoker.sent[1])
	}

	for _, purpose := range []tg.EmailVerifyPurposeClass{send.Purpose, verify.Purpose} {
		setup, ok := purpose.(*tg.EmailVerifyPurposeLoginSetup)
		if !ok || setup.PhoneNumber != "+15550100" || setup.PhoneCodeHash != "h1" {
			t.Errorf("purpose is %v, want the login setup of this phone", purpose)
		}
	}

	if code, ok := verify.Verification.(*tg.EmailVerificationCode); !ok || code.Code != "777" {
		t.Errorf("verification is %v, want the emailed code", verify.Verification)
	}
}

func TestLoginAPI_SignInWithEmailSendsNoPhoneCode(t *testing.T) {
	api, invoker := newScriptedLoginAPI(func(bin.Encoder) (bin.Encoder, error) {
		return &tg.AuthAuthorizationSignUpRequired{}, nil
	})

	_, err := api.SignInWithEmail(t.Context(), "+15550100", "h1", "777")

	var signUp *auth.SignUpRequired
	if !errors.As(err, &signUp) {
		t.Errorf("an account that does not exist must be reported, got %v", err)
	}

	request, ok := invoker.sent[0].(*tg.AuthSignInRequest)
	if !ok {
		t.Fatalf("sent %T", invoker.sent[0])
	}

	verification, ok := request.GetEmailVerification()
	if code, isCode := verification.(*tg.EmailVerificationCode); !ok || !isCode || code.Code != "777" {
		t.Errorf("email_verification is %v, want the emailed code", verification)
	}

	if _, set := request.GetPhoneCode(); set {
		t.Error("the emailed code must not travel as phone_code")
	}
}

func TestLogin_EmailSetupTakesACorrectedAddress(t *testing.T) {
	api := emailSetupAPI()
	login := loginAt(t, api, LoginStepEmailSetupCode, "a@exmaple.com")

	p, err := login.Next(t.Context(), LoginStepEmailSetupCode, " a@example.com ")
	p = mustPrompt(t, p, err, LoginStepEmailSetupCode)

	if !strings.Contains(p.Message, "another address") {
		t.Errorf("the prompt must offer the correction, got %q", p.Message)
	}

	if got := api.calls[len(api.calls)-1]; got != "sendEmail:a@example.com@h1" {
		t.Errorf("last call = %q, want a code sent to the corrected address", got)
	}
}

// A refused correction must leave the code step, where the code already sent
// can still be entered.
func TestLogin_EmailSetupRejectedCorrectionKeepsTheCodeStep(t *testing.T) {
	api := emailSetupAPI()
	login := loginAt(t, api, LoginStepEmailSetupCode, "a@example.com")
	api.sendEmail = func(string) (*tg.AccountSentEmailCode, error) {
		return nil, tgerr.New(400, "EMAIL_NOT_ALLOWED")
	}

	p, err := login.Next(t.Context(), LoginStepEmailSetupCode, "a@example.org")
	p = mustPrompt(t, p, err, LoginStepEmailSetupCode)

	if !strings.Contains(p.Message, "email address was rejected") {
		t.Errorf("the prompt must say why, got %q", p.Message)
	}
}

// Each accepted correction mails a code, and a client answering by itself
// would otherwise keep them coming within one call.
func TestLogin_EmailCorrectionsAreLimited(t *testing.T) {
	api := emailSetupAPI()
	login := loginAt(t, api, LoginStepEmailSetupCode, "a@example.com")

	for range maxLoginAttempts {
		p, err := login.Next(t.Context(), LoginStepEmailSetupCode, "b@example.com")
		mustPrompt(t, p, err, LoginStepEmailSetupCode)
	}

	sent := len(api.calls)

	_, err := login.Next(t.Context(), LoginStepEmailSetupCode, "c@example.com")
	if !errors.Is(err, ErrTooManyLoginAttempts) || len(api.calls) != sent {
		t.Errorf("err = %v after %v; want ErrTooManyLoginAttempts and no further mail", err, api.calls)
	}

	// The limit is per flow: the next one corrects again.
	p, err := login.Next(t.Context(), LoginStepPhone, "+15550100")
	p = mustPrompt(t, p, err, LoginStepEmail)

	p, err = login.Next(t.Context(), p.Step, "a@example.com")
	p = mustPrompt(t, p, err, LoginStepEmailSetupCode)

	p, err = login.Next(t.Context(), p.Step, "b@example.com")
	mustPrompt(t, p, err, LoginStepEmailSetupCode)
}
