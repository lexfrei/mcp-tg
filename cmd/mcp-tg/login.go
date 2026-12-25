package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
	"golang.org/x/term"

	"github.com/lexfrei/mcp-tg/v2/internal/config"
)

const loginCommand = "login"

// errNotATTY is returned when `login` is invoked without an interactive
// terminal. The login code is delivered by Telegram at runtime, so it can only
// be entered interactively; there is no non-interactive path.
var errNotATTY = errors.New(
	"login requires an interactive terminal — run the binary directly in a terminal, " +
		"or `docker run -it ... login` (note -t)",
)

// loginRequested reports whether the process was invoked as `mcp-tg login`.
func loginRequested(args []string) bool {
	return len(args) > 1 && args[1] == loginCommand
}

const insecureStorageFlag = "--insecure-storage"

// hasInsecureFlag reports whether `--insecure-storage` was passed to `login`.
func hasInsecureFlag(args []string) bool {
	return slices.Contains(args, insecureStorageFlag)
}

// ttyAuthenticator implements auth.UserAuthenticator by reading credentials from
// a terminal: the phone, the login code, the login email and its code as plain
// lines, the 2FA password without echo. Credentials never leave this process —
// nothing is routed through MCP, elicitation, tool calls, or any transcript.
type ttyAuthenticator struct {
	in       *bufio.Reader
	out      io.Writer
	readPass func() (string, error)
	// redraw clears the terminal before a QR code, set when out is one.
	redraw bool
}

var (
	_ auth.UserAuthenticator = (*ttyAuthenticator)(nil)
	// gotd looks for the email steps with a run-time type assertion; this makes
	// a signature drift a build error.
	_ auth.EmailAuthenticator = (*ttyAuthenticator)(nil)
)

func (a *ttyAuthenticator) Phone(_ context.Context) (string, error) {
	return a.line("Telegram phone number (E.164, e.g. +12025550123): ")
}

func (a *ttyAuthenticator) Code(_ context.Context, sent *tg.AuthSentCode) (string, error) {
	return a.line(codePrompt(sent))
}

// codePrompt names where Telegram sent the code; a delivery it does not name
// gets a plain prompt rather than a wrong place to look.
func codePrompt(sent *tg.AuthSentCode) string {
	switch sent.GetType().(type) {
	case *tg.AuthSentCodeTypeApp:
		return "Login code (sent to your Telegram app): "
	case *tg.AuthSentCodeTypeSMS, *tg.AuthSentCodeTypeSMSWord, *tg.AuthSentCodeTypeSMSPhrase:
		return "Login code (sent by SMS): "
	case *tg.AuthSentCodeTypeCall:
		return "Login code (dictated in a phone call): "
	case *tg.AuthSentCodeTypeFragmentSMS:
		return "Login code (sent via fragment.com): "
	default:
		return "Login code: "
	}
}

func (a *ttyAuthenticator) Email(_ context.Context, _ auth.WaitEmailAddress) (string, error) {
	return a.line("Telegram requires a login email before sign-in. Email address: ")
}

//nolint:gocritic // hugeParam: auth.EmailAuthenticator fixes the by-value signature.
func (a *ttyAuthenticator) EmailCode(_ context.Context, st auth.WaitEmailCode) (string, error) {
	return a.line("Code sent to the email " + st.Pattern + ": ")
}

func (a *ttyAuthenticator) Password(_ context.Context) (string, error) {
	fmt.Fprint(a.out, "2FA password (hidden): ")

	pwd, err := a.readPass()

	fmt.Fprintln(a.out)

	if err != nil {
		return "", errors.Wrap(err, "reading password")
	}

	// Return the password exactly as typed — never trim. A Telegram 2FA password
	// may intentionally begin or end with whitespace, and term.ReadPassword
	// already strips the line terminator, so there is nothing safe to remove.
	return pwd, nil
}

func (a *ttyAuthenticator) AcceptTermsOfService(_ context.Context, _ tg.HelpTermsOfService) error {
	return nil
}

func (a *ttyAuthenticator) SignUp(_ context.Context) (auth.UserInfo, error) {
	return auth.UserInfo{}, errors.New("sign up is not supported, use an existing Telegram account")
}

func (a *ttyAuthenticator) line(label string) (string, error) {
	fmt.Fprint(a.out, label)

	text, err := a.in.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", errors.Wrap(err, "reading input")
	}

	return strings.TrimSpace(text), nil
}

// runLogin performs an interactive Telegram login and writes the session file
// the server later reuses. It is the credential-safe counterpart to the server:
// stdin/TTY only, no MCP surface. The TTY check is first so a misuse (piped
// stdin, `docker run` without -t) fails fast before any config or network work.
func runLogin() error {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errNotATTY
	}

	cfg, cfgErr := config.LoadForLogin()
	if cfgErr != nil {
		return errors.Wrap(cfgErr, "invalid configuration")
	}

	insecure := cfg.InsecureStorage || hasInsecureFlag(os.Args)

	storage, storageErr := newSessionStorage(cfg, insecure)
	if storageErr != nil {
		return storageErr
	}

	// Always log in from scratch, and stage the new session so a failed attempt
	// cannot overwrite the previous working one: never reuse a stale or revoked
	// key (a AUTH_KEY_DUPLICATED key can fail the connection before we prompt),
	// and only persist once authentication has succeeded (see freshLoginStorage).
	staged := &freshLoginStorage{dst: storage}

	if dirErr := ensureFileStorageDir(cfg, insecure); dirErr != nil {
		return dirErr
	}

	authenticator := &ttyAuthenticator{
		in:  bufio.NewReader(os.Stdin),
		out: os.Stderr,
		readPass: func() (string, error) {
			raw, err := term.ReadPassword(int(os.Stdin.Fd()))

			return string(raw), err
		},
		redraw: term.IsTerminal(int(os.Stderr.Fd())),
	}

	resolver, err := newResolver(cfg.Proxy)
	if err != nil {
		return err
	}

	opts := telegram.Options{
		SessionStorage: staged,
		Device:         mcpDevice(),
		Resolver:       resolver,
	}

	// The accepted QR token arrives as an update, so only that login needs a
	// dispatcher.
	var loggedIn qrlogin.LoggedIn

	if hasQRFlag(os.Args) {
		dispatcher := tg.NewUpdateDispatcher()
		loggedIn = qrlogin.OnLoginToken(dispatcher)
		opts.UpdateHandler = dispatcher
	}

	client := telegram.NewClient(cfg.AppID, cfg.AppHash, opts)

	return errors.Wrap(client.Run(context.Background(), func(ctx context.Context) error {
		if authErr := authenticate(ctx, client, cfg, authenticator, loggedIn); authErr != nil {
			return errors.Wrap(authErr, "authentication failed")
		}

		// Authentication succeeded — now it is safe to replace any previous
		// session. A failed login returns above, leaving the old session intact.
		if commitErr := staged.Commit(ctx); commitErr != nil {
			return commitErr
		}

		self, selfErr := client.Self(ctx)
		if selfErr != nil {
			return errors.Wrap(selfErr, "fetching account after login")
		}

		fmt.Fprintf(os.Stderr, "Logged in as %s (id %d). Session saved to %s\n",
			loginDisplayName(self), self.ID, sessionDestination(insecure, cfg.SessionFile))

		return nil
	}), "login")
}

// authenticate signs the fresh client in: by a QR code when loggedIn is set,
// otherwise by phone and code.
func authenticate(
	ctx context.Context, client *telegram.Client, cfg *config.Config, aut *ttyAuthenticator, loggedIn qrlogin.LoggedIn,
) error {
	if loggedIn != nil {
		login := qrlogin.NewQR(client.API(), cfg.AppID, cfg.AppHash, qrOptions(aut, client.MigrateTo))

		return qrAuth(ctx, login, loggedIn, aut)
	}

	return errors.Wrap(client.Auth().IfNecessary(ctx, auth.NewFlow(aut, auth.SendCodeOptions{})), "phone login")
}

// sessionDestination describes where the session was written, for the login
// success line. In secure mode the session lives in the OS keychain (the file
// path is only its lookup key, not a file); in insecure mode it is the file.
func sessionDestination(insecure bool, sessionFile string) string {
	if insecure {
		return "file " + sessionFile
	}

	return "the OS keychain (service " + keychainService + ", account " + sessionFile + ")"
}

func loginDisplayName(self *tg.User) string {
	if name := strings.TrimSpace(self.FirstName + " " + self.LastName); name != "" {
		return name
	}

	if self.Username != "" {
		return "@" + self.Username
	}

	return loginFallbackName
}

// loginFallbackName is shown when the account has neither a name nor a username.
const loginFallbackName = "your account"
