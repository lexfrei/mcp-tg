package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

func TestLoginDisplayName(t *testing.T) {
	cases := []struct {
		name string
		user *tg.User
		want string
	}{
		{"full name", &tg.User{FirstName: "Ada", LastName: "Lovelace"}, "Ada Lovelace"},
		{"first only", &tg.User{FirstName: "Ada"}, "Ada"},
		{"username fallback", &tg.User{Username: "ada"}, "@ada"},
		{"empty fallback", &tg.User{}, loginFallbackName},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := loginDisplayName(tc.user); got != tc.want {
				t.Errorf("loginDisplayName = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLoginRequested(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{"no args", []string{"mcp-tg"}, false},
		{"login subcommand", []string{"mcp-tg", "login"}, true},
		{"login with extra", []string{"mcp-tg", "login", "--verbose"}, true},
		{"other subcommand", []string{"mcp-tg", "serve"}, false},
		{"empty", []string{}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := loginRequested(tc.args); got != tc.want {
				t.Errorf("loginRequested(%v) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestSessionDestination(t *testing.T) {
	secure := sessionDestination(false, "/home/x/.mcp-tg/session.json")
	if !strings.Contains(secure, "keychain") || strings.Contains(secure, "file ") {
		t.Errorf("secure destination = %q, want a keychain description without a file path", secure)
	}

	// The path is the keychain account key; the success line must name it so a
	// user running multiple sessions can tell which item was written.
	if !strings.Contains(secure, "/home/x/.mcp-tg/session.json") {
		t.Errorf("secure destination = %q, want the account key included", secure)
	}

	insecure := sessionDestination(true, "/home/x/.mcp-tg/session.json")
	if insecure != "file /home/x/.mcp-tg/session.json" {
		t.Errorf("insecure destination = %q, want the file path", insecure)
	}
}

func TestHasInsecureFlag(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{"absent", []string{"mcp-tg", "login"}, false},
		{"present", []string{"mcp-tg", "login", "--insecure-storage"}, true},
		{"present with other flags", []string{"mcp-tg", "login", "-x", "--insecure-storage"}, true},
		{"lookalike not matched", []string{"mcp-tg", "login", "--insecure"}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasInsecureFlag(tc.args); got != tc.want {
				t.Errorf("hasInsecureFlag(%v) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func newTestAuthenticator(input, password string) *ttyAuthenticator {
	return &ttyAuthenticator{
		in:       bufio.NewReader(strings.NewReader(input)),
		out:      &bytes.Buffer{},
		readPass: func() (string, error) { return password, nil },
	}
}

func TestTTYAuthenticator_PhoneAndCodeReadTrimmedLines(t *testing.T) {
	aut := newTestAuthenticator("  +12025550123 \n  54321 \n", "")

	phone, err := aut.Phone(t.Context())
	if err != nil {
		t.Fatalf("Phone: %v", err)
	}

	if phone != "+12025550123" {
		t.Errorf("Phone = %q, want %q", phone, "+12025550123")
	}

	code, err := aut.Code(t.Context(), nil)
	if err != nil {
		t.Fatalf("Code: %v", err)
	}

	if code != "54321" {
		t.Errorf("Code = %q, want %q", code, "54321")
	}
}

func TestTTYAuthenticator_CodePromptNamesTheDelivery(t *testing.T) {
	cases := []struct {
		name string
		typ  tg.AuthSentCodeTypeClass
		want string
	}{
		{"app", &tg.AuthSentCodeTypeApp{}, "Login code (sent to your Telegram app): "},
		{"sms", &tg.AuthSentCodeTypeSMS{}, "Login code (sent by SMS): "},
		{"sms word", &tg.AuthSentCodeTypeSMSWord{}, "Login code (sent by SMS): "},
		{"sms phrase", &tg.AuthSentCodeTypeSMSPhrase{}, "Login code (sent by SMS): "},
		{"call", &tg.AuthSentCodeTypeCall{}, "Login code (dictated in a phone call): "},
		{"fragment", &tg.AuthSentCodeTypeFragmentSMS{}, "Login code (sent via fragment.com): "},
		{"unmapped", &tg.AuthSentCodeTypeFlashCall{}, "Login code: "},
		{"no type", nil, "Login code: "},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := &bytes.Buffer{}
			aut := &ttyAuthenticator{in: bufio.NewReader(strings.NewReader("1\n")), out: out}

			if _, err := aut.Code(t.Context(), &tg.AuthSentCode{Type: tc.typ}); err != nil {
				t.Fatalf("Code: %v", err)
			}

			if out.String() != tc.want {
				t.Errorf("prompt = %q, want %q", out.String(), tc.want)
			}
		})
	}
}

func TestTTYAuthenticator_PasswordReturnedExactly(t *testing.T) {
	// A 2FA password must reach Telegram byte-for-byte: trimming would corrupt a
	// password that intentionally has leading/trailing whitespace, and
	// term.ReadPassword already returns it without the line terminator.
	const secret = "  s3 cret  "

	aut := newTestAuthenticator("", secret)

	pwd, err := aut.Password(t.Context())
	if err != nil {
		t.Fatalf("Password: %v", err)
	}

	if pwd != secret {
		t.Errorf("Password = %q, want %q (no trimming)", pwd, secret)
	}
}

func TestTTYAuthenticator_SignUpUnsupported(t *testing.T) {
	aut := newTestAuthenticator("", "")

	_, err := aut.SignUp(t.Context())
	if err == nil {
		t.Error("SignUp should be unsupported (existing accounts only)")
	}
}

// errReader fails every Read, to drive the non-EOF read-error branch of line().
type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestTTYAuthenticator_PasswordReadErrorWrapped(t *testing.T) {
	errBoom := errors.New("tty read failed")
	aut := &ttyAuthenticator{
		in:       bufio.NewReader(strings.NewReader("")),
		out:      &bytes.Buffer{},
		readPass: func() (string, error) { return "", errBoom },
	}

	_, err := aut.Password(t.Context())
	if !errors.Is(err, errBoom) {
		t.Errorf("Password error = %v, want wrapped %v", err, errBoom)
	}
}

func TestTTYAuthenticator_LineReadErrorWrapped(t *testing.T) {
	errBoom := errors.New("stdin broke")
	aut := &ttyAuthenticator{
		in:       bufio.NewReader(errReader{err: errBoom}),
		out:      &bytes.Buffer{},
		readPass: func() (string, error) { return "", nil },
	}

	// Phone() reads a line; a non-EOF read error must surface (EOF is tolerated).
	_, err := aut.Phone(t.Context())
	if !errors.Is(err, errBoom) {
		t.Errorf("Phone error = %v, want wrapped %v", err, errBoom)
	}
}

func TestRunLogin_RequiresTTY(t *testing.T) {
	// go test runs with stdin detached from any terminal, so runLogin must
	// bail out before touching config or the network.
	err := runLogin()
	if !errors.Is(err, errNotATTY) {
		t.Errorf("runLogin without a TTY = %v, want errNotATTY", err)
	}
}

// scriptedAPI answers each MTProto request with what its handler returns, sent
// through the wire encoding the way Telegram's reply would be.
type scriptedAPI func(req bin.Encoder) (bin.Encoder, error)

func (f scriptedAPI) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	resp, err := f(input)
	if err != nil {
		return err
	}

	buf := &bin.Buffer{}
	if err := resp.Encode(buf); err != nil {
		return errors.Wrap(err, "encode reply")
	}

	return errors.Wrap(output.Decode(buf), "decode reply")
}

// runTTYLogin drives gotd's real login flow, as runLogin builds it, over the
// scripted API with input typed at the terminal.
func runTTYLogin(t *testing.T, input string, api scriptedAPI) (string, error) {
	t.Helper()

	out := &bytes.Buffer{}
	aut := &ttyAuthenticator{
		in:       bufio.NewReader(strings.NewReader(input)),
		out:      out,
		readPass: func() (string, error) { return "", nil },
	}

	client := auth.NewClient(tg.NewClient(api), rand.Reader, 1, "hash")
	err := auth.NewFlow(aut, auth.SendCodeOptions{}).Run(t.Context(), client)

	return out.String(), err
}

func emailVerificationCode(t *testing.T, v tg.EmailVerificationClass) string {
	t.Helper()

	code, ok := v.(*tg.EmailVerificationCode)
	if !ok {
		t.Fatalf("verification = %T, want *tg.EmailVerificationCode", v)
	}

	return code.Code
}

func TestTTYLogin_SignsInWithTheCodeSentToTheLoginEmail(t *testing.T) {
	const pattern = "a**@e******.com"

	prompts, err := runTTYLogin(t, "+12025550123\n 24680 \n", func(req bin.Encoder) (bin.Encoder, error) {
		switch r := req.(type) {
		case *tg.AuthSendCodeRequest:
			return &tg.AuthSentCode{
				Type:          &tg.AuthSentCodeTypeEmailCode{EmailPattern: pattern, Length: 5},
				PhoneCodeHash: "h1",
			}, nil
		case *tg.AuthSignInRequest:
			verification, ok := r.GetEmailVerification()
			if r.PhoneCode != "" || !ok {
				t.Errorf("auth.signIn phone_code = %q, email_verification set = %v; want the code as email_verification",
					r.PhoneCode, ok)

				return nil, tgerr.New(400, "PHONE_CODE_INVALID")
			}

			if got := emailVerificationCode(t, verification); got != "24680" {
				t.Errorf("email code = %q, want %q", got, "24680")
			}

			return &tg.AuthAuthorization{User: &tg.User{ID: 1}}, nil
		}

		return nil, errors.Newf("unexpected request %T", req)
	})
	if err != nil {
		t.Fatalf("login: %v", err)
	}

	if !strings.Contains(prompts, pattern) {
		t.Errorf("prompts %q do not name the mailbox %q the code went to", prompts, pattern)
	}
}

func TestTTYLogin_SetsUpTheLoginEmailTelegramAsksFor(t *testing.T) {
	input := "+12025550123\n user@example.com \n 13579 \n24680\n"

	prompts, err := runTTYLogin(t, input, func(req bin.Encoder) (bin.Encoder, error) {
		switch r := req.(type) {
		case *tg.AuthSendCodeRequest:
			return &tg.AuthSentCode{Type: &tg.AuthSentCodeTypeSetUpEmailRequired{}, PhoneCodeHash: "h1"}, nil
		case *tg.AccountSendVerifyEmailCodeRequest:
			if r.Email != "user@example.com" {
				t.Errorf("account.sendVerifyEmailCode email = %q, want %q", r.Email, "user@example.com")
			}

			return &tg.AccountSentEmailCode{EmailPattern: "u***@example.com", Length: 5}, nil
		case *tg.AccountVerifyEmailRequest:
			if got := emailVerificationCode(t, r.Verification); got != "13579" {
				t.Errorf("account.verifyEmail code = %q, want %q", got, "13579")
			}

			return &tg.AccountEmailVerifiedLogin{
				Email:    "user@example.com",
				SentCode: &tg.AuthSentCode{Type: &tg.AuthSentCodeTypeSMS{Length: 5}, PhoneCodeHash: "h2"},
			}, nil
		case *tg.AuthSignInRequest:
			if r.PhoneCodeHash != "h2" || r.PhoneCode != "24680" {
				t.Errorf("auth.signIn hash = %q, phone_code = %q; want h2, 24680", r.PhoneCodeHash, r.PhoneCode)
			}

			return &tg.AuthAuthorization{User: &tg.User{ID: 1}}, nil
		}

		return nil, errors.Newf("unexpected request %T", req)
	})
	if err != nil {
		t.Fatalf("login: %v", err)
	}

	if !strings.Contains(prompts, "u***@example.com") {
		t.Errorf("prompts %q do not name the mailbox the verification code went to", prompts)
	}
}
