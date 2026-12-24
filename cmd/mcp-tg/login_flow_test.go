package main

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cockroachdb/errors"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/lexfrei/mcp-tg/v2/internal/middleware"
	tgclient "github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/testutil"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// scriptedAuth is a Telegram account that is not logged in and accepts one
// phone and one code, unless statusErr makes it unreachable.
type scriptedAuth struct {
	authorized       bool
	statusErr        error
	uncappedSeen     bool
	sendCodeUncapped bool
	codesSent        int
}

func (s *scriptedAuth) Status(ctx context.Context) (*auth.Status, error) {
	_, s.uncappedSeen = uncappedFloodWait(ctx)

	if s.statusErr != nil {
		return nil, s.statusErr
	}

	return &auth.Status{Authorized: s.authorized}, nil
}

func (s *scriptedAuth) SendCode(ctx context.Context, _ string, _ auth.SendCodeOptions) (tg.AuthSentCodeClass, error) {
	_, s.sendCodeUncapped = uncappedFloodWait(ctx)
	s.codesSent++

	return &tg.AuthSentCode{PhoneCodeHash: "hash", Type: &tg.AuthSentCodeTypeApp{Length: 5}}, nil
}

func (*scriptedAuth) ResendCode(context.Context, string, string) (tg.AuthSentCodeClass, error) {
	return &tg.AuthSentCode{PhoneCodeHash: "hash", Type: &tg.AuthSentCodeTypeApp{Length: 5}}, nil
}

func (s *scriptedAuth) SignIn(_ context.Context, _, _, _ string) (*tg.AuthAuthorization, error) {
	s.authorized = true

	return &tg.AuthAuthorization{}, nil
}

func (*scriptedAuth) Password(context.Context, string) (*tg.AuthAuthorization, error) {
	return &tg.AuthAuthorization{}, nil
}

func (*scriptedAuth) SendEmailCode(context.Context, string, string, string) (*tg.AccountSentEmailCode, error) {
	return &tg.AccountSentEmailCode{EmailPattern: "a***@example.com", Length: 6}, nil
}

func (*scriptedAuth) VerifyEmail(context.Context, string, string, string) (tg.AuthSentCodeClass, error) {
	return &tg.AuthSentCode{PhoneCodeHash: "hash", Type: &tg.AuthSentCodeTypeApp{Length: 5}}, nil
}

func (s *scriptedAuth) SignInWithEmail(ctx context.Context, phone, hash, code string) (*tg.AuthAuthorization, error) {
	return s.SignIn(ctx, phone, code, hash)
}

// TestToolCall_LogsInOnTheCurrentProtocolRevision is the regression pin for a
// server that could not log in at all on the newest protocol revision.
//
// The login used to start from notifications/initialized, which the
// 2026-07-28 handshake does not send: the server waited forever and answered
// every tool call with "still authenticating", saved session or not. Nothing
// caught it, because no test drove a real client against the real server.
//
// This drives the input-request half of the gate: the call comes back asking
// for the phone, the client answers and retries, and so on until the tool
// runs.
func TestToolCall_LogsInOnTheCurrentProtocolRevision(t *testing.T) {
	logInThroughAToolCall(t, &scriptedAuth{}, newestProtocol)
}

// TestToolCall_LogsInByElicitationOnAnOlderRevision drives the other half of
// the gate: a client held to a revision before 2026-07-28 is asked mid-call.
func TestToolCall_LogsInByElicitationOnAnOlderRevision(t *testing.T) {
	logInThroughAToolCall(t, &scriptedAuth{}, legacyProtocol)
}

// emailSetupAuth is an account that has to set up a login email and has a 2FA
// password, which is the longest login there is.
type emailSetupAuth struct {
	scriptedAuth

	passwords int
}

func (*emailSetupAuth) SendCode(context.Context, string, auth.SendCodeOptions) (tg.AuthSentCodeClass, error) {
	return &tg.AuthSentCode{PhoneCodeHash: "hash", Type: &tg.AuthSentCodeTypeSetUpEmailRequired{}}, nil
}

func (*emailSetupAuth) SignIn(context.Context, string, string, string) (*tg.AuthAuthorization, error) {
	return nil, auth.ErrPasswordAuthNeeded
}

func (e *emailSetupAuth) Password(context.Context, string) (*tg.AuthAuthorization, error) {
	e.passwords++

	return &tg.AuthAuthorization{}, nil
}

func TestToolCall_SetsUpTheLoginEmailOnTheWay(t *testing.T) {
	for _, protocol := range []string{newestProtocol, legacyProtocol} {
		t.Run(protocol, func(t *testing.T) {
			api := &emailSetupAuth{}
			logInThroughAToolCall(t, api, protocol)

			if api.passwords != 1 {
				t.Errorf("the password step was reached %d times, want once", api.passwords)
			}
		})
	}
}

func logInThroughAToolCall(t *testing.T, api tgclient.LoginAPI, protocol string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	authDone := make(chan struct{})
	health := middleware.NewSessionHealth()
	login := tgclient.NewLogin(api, tgclient.Credentials{},
		slog.New(slog.DiscardHandler), func() {
			health.Arm()
			close(authDone)
		})

	server, err := buildServer(
		testutil.NoopClient{}, "/tmp/mcp-tg/downloads", nil,
		tgclient.NewSubscriptionBroker(), authDone, health, login, tools.ToolPolicy{}, discardLogger(),
	)
	if err != nil {
		t.Fatalf("build server: %v", err)
	}

	ct, st := mcp.NewInMemoryTransports()

	_, err = server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, &mcp.ClientOptions{
		ElicitationHandler: answerLoginPrompt,
	})

	cs, connErr := client.Connect(ctx, ct, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
	if connErr != nil {
		t.Fatalf("client connect: %v", connErr)
	}

	defer func() { _ = cs.Close() }()

	if got := cs.InitializeResult().ProtocolVersion; got != protocol {
		t.Fatalf("negotiated %q, want %q", got, protocol)
	}

	select {
	case <-authDone:
		t.Fatal("the login cannot be finished before any client asks for it")
	default:
	}

	res, callErr := cs.CallTool(ctx, &mcp.CallToolParams{Name: "tg_dialogs_list"})
	if callErr != nil {
		t.Fatalf("call tool: %v", callErr)
	}

	if res.IsError {
		for _, content := range res.Content {
			if text, ok := content.(*mcp.TextContent); ok {
				t.Fatalf("tool returned an error result: %s", text.Text)
			}
		}

		t.Fatalf("tool returned an error result: %v", res.Content)
	}

	select {
	case <-authDone:
	default:
		t.Error("the login must have completed by the time the tool ran")
	}
}

// settleLogin decides whether the process starts at all, so each of its three
// answers is pinned. Swapping any two would let a server refuse to start on
// every machine without a saved session, or start believing it is logged in.
func TestSettleLogin_DecidesWhetherTheServerStarts(t *testing.T) {
	sessionError := errors.New("dial tcp: i/o timeout")

	cases := map[string]struct {
		api       *scriptedAuth
		env       tgclient.Credentials
		wantStart bool
		wantDone  bool
		wantCodes int
	}{
		"saved session": {
			api:       &scriptedAuth{authorized: true},
			wantStart: true,
			wantDone:  true,
		},
		"credentials in the environment": {
			api:       &scriptedAuth{},
			env:       tgclient.Credentials{Phone: "+15550100", Code: "12345"},
			wantStart: true,
			wantDone:  true,
			wantCodes: 1,
		},
		"phone without a code": {
			// The code goes out at startup and the client is asked for it on
			// the first tool call — unlike headless, there is someone to ask.
			api:       &scriptedAuth{},
			env:       tgclient.Credentials{Phone: "+15550100"},
			wantStart: true,
			wantDone:  false,
			wantCodes: 1,
		},
		"nothing configured": {
			// Not a failure: a client can still supply the credentials on the
			// first tool call, which is the whole point of the lazy login.
			api:       &scriptedAuth{},
			wantStart: true,
			wantDone:  false,
		},
		"telegram unreachable": {
			// Says nothing about the session, so it is not "please log in" —
			// it is a startup failure and must surface as one.
			api:       &scriptedAuth{statusErr: sessionError},
			wantStart: false,
			wantDone:  false,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			login := tgclient.NewLogin(tc.api, tc.env, slog.New(slog.DiscardHandler), func() {})

			err := settleLogin(context.Background(), login, discardLogger())

			if tc.wantStart && err != nil {
				t.Fatalf("the server must start, got %v", err)
			}

			if !tc.wantStart {
				if err == nil {
					t.Fatal("the server must not start")
				}

				if !errors.Is(err, sessionError) {
					t.Errorf("the real cause must survive, got %v", err)
				}
			}

			if login.Done() != tc.wantDone {
				t.Errorf("login done = %v, want %v", login.Done(), tc.wantDone)
			}

			if tc.api.codesSent != tc.wantCodes {
				t.Errorf("auth.sendCode calls = %d, want %d", tc.api.codesSent, tc.wantCodes)
			}
		})
	}
}

// A headless daemon has nobody to hand a login code to, and its service
// manager restarts it as soon as it exits: whatever the environment holds, an
// unauthorized session must end the start before auth.sendCode, or every
// restart sends the account another code.
func TestHeadlessLogin_NeverSendsACode(t *testing.T) {
	phoneOnly := tgclient.Credentials{Phone: "+15550100"}
	unusedVariables := "TELEGRAM_PHONE, TELEGRAM_AUTH_CODE and TELEGRAM_PASSWORD are not used in headless mode"
	unreachable := errors.New("dial tcp: i/o timeout")

	cases := map[string]struct {
		api *scriptedAuth
		env tgclient.Credentials
		// wantErr lists what the exit message must say; nil means the daemon starts.
		wantErr []string
		notErr  string
	}{
		"phone without a code": {
			api:     &scriptedAuth{},
			env:     phoneOnly,
			wantErr: []string{"mcp-tg login", unusedVariables},
		},
		"phone and code": {
			api:     &scriptedAuth{},
			env:     tgclient.Credentials{Phone: "+15550100", Code: "12345"},
			wantErr: []string{"mcp-tg login", unusedVariables},
		},
		"code only": {
			api:     &scriptedAuth{},
			env:     tgclient.Credentials{Code: "12345"},
			wantErr: []string{"mcp-tg login", unusedVariables},
		},
		"password only": {
			api:     &scriptedAuth{},
			env:     tgclient.Credentials{Password: "hunter2"},
			wantErr: []string{"mcp-tg login", unusedVariables},
		},
		"phone, saved session": {
			api: &scriptedAuth{authorized: true},
			env: phoneOnly,
		},
		"nothing configured": {
			api:     &scriptedAuth{},
			wantErr: []string{"mcp-tg login"},
			notErr:  unusedVariables,
		},
		"telegram unreachable": {
			api:     &scriptedAuth{statusErr: unreachable},
			env:     phoneOnly,
			wantErr: []string{unreachable.Error()},
			notErr:  "mcp-tg login",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			login := tgclient.NewLogin(tc.api, tc.env, slog.New(slog.DiscardHandler), func() {})

			err := headlessLogin(context.Background(), login, tc.env)

			if (err == nil) != (tc.wantErr == nil) {
				t.Fatalf("headlessLogin error = %v, want one saying %q", err, tc.wantErr)
			}

			for _, want := range tc.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("exit message must say %q, got: %v", want, err)
				}
			}

			if tc.notErr != "" && strings.Contains(err.Error(), tc.notErr) {
				t.Errorf("exit message must not say %q, got: %v", tc.notErr, err)
			}

			if login.Done() != (tc.wantErr == nil) {
				t.Errorf("login done = %v, want %v", login.Done(), tc.wantErr == nil)
			}

			if tc.api.codesSent != 0 {
				t.Errorf("a headless start sent %d login codes", tc.api.codesSent)
			}

			if !tc.api.uncappedSeen {
				t.Error("the headless probe must run on a context that lifts the FLOOD_WAIT cap")
			}
		})
	}
}

// The startup login runs with the FLOOD_WAIT cap lifted. headlessLogin lifts it
// for its own probe, which TestHeadlessLogin_NeverSendsACode pins.
func TestStartupLogin_LiftsTheFloodWaitCap(t *testing.T) {
	api := &scriptedAuth{authorized: true}
	login := tgclient.NewLogin(api, tgclient.Credentials{}, slog.New(slog.DiscardHandler), func() {})

	if err := startupLogin(context.Background(), login); err != nil {
		t.Fatalf("startupLogin: %v", err)
	}

	if !api.uncappedSeen {
		t.Error("the startup probe must run on a context that lifts the FLOOD_WAIT cap")
	}

	envAPI := &scriptedAuth{}
	envLogin := tgclient.NewLogin(envAPI, tgclient.Credentials{Phone: "+15550100", Code: "12345"},
		slog.New(slog.DiscardHandler), func() {})

	if err := startupLogin(context.Background(), envLogin); err != nil {
		t.Fatalf("startupLogin with env credentials: %v", err)
	}

	if !envAPI.sendCodeUncapped {
		t.Error("the env-credential login must run on a context that lifts the FLOOD_WAIT cap")
	}
}

// floodedAuth is an account whose auth.sendCode is rate-limited for an hour,
// reached through the real FLOOD_WAIT middleware.
type floodedAuth struct {
	scriptedAuth
}

func (f *floodedAuth) SendCode(ctx context.Context, phone string, opts auth.SendCodeOptions) (tg.AuthSentCodeClass, error) {
	next := &recordingInvoker{errs: []error{tgerr.New(420, "FLOOD_WAIT_3600"), nil}}

	err := newFloodWaitMiddleware(discardLogger())(next)(ctx, &tg.AuthSendCodeRequest{}, nil)
	if err != nil {
		return nil, err
	}

	return f.scriptedAuth.SendCode(ctx, phone, opts)
}

func TestToolCall_IsAnsweredWhileTheStartupLoginSleepsOutAFlood(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		login := tgclient.NewLogin(&floodedAuth{}, tgclient.Credentials{Phone: "+15550100", Code: "12345"},
			discardLogger(), func() {})
		finished := make(chan error, 1)

		go func() { finished <- settleLogin(t.Context(), login, discardLogger()) }()

		synctest.Wait()

		params := &mcp.CallToolParamsRaw{Name: "tg_dialogs_list"}
		params.SetMeta(map[string]any{
			mcp.MetaKeyProtocolVersion:    newestProtocol,
			mcp.MetaKeyClientCapabilities: map[string]any{"elicitation": map[string]any{}},
		})

		_, err := tools.NewLoginGate(login).Admit(t.Context(), &mcp.CallToolRequest{Params: params})
		if !errors.Is(err, tgclient.ErrLoginInProgress) || !strings.Contains(err.Error(), "retry after 3600s") {
			t.Errorf("got %v, want ErrLoginInProgress with the remaining delay", err)
		}

		if err := <-finished; err != nil || !login.Done() {
			t.Errorf("the startup login must finish after the flood, err=%v done=%v", err, login.Done())
		}
	})
}

// slowProbeAuth is an account whose session probe takes a second.
type slowProbeAuth struct {
	scriptedAuth
}

func (s *slowProbeAuth) Status(ctx context.Context) (*auth.Status, error) {
	time.Sleep(time.Second)

	return s.scriptedAuth.Status(ctx)
}

// A tool call queued behind the startup probe must not get the login before
// the environment's credentials are spent: it would spend them itself, with
// the FLOOD_WAIT cap on, and a flood would lose them.
func TestStartupLogin_KeepsTheLoginFromProbeToCredentials(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := &slowProbeAuth{}
		login := tgclient.NewLogin(api, tgclient.Credentials{Phone: "+15550100", Code: "12345"},
			discardLogger(), func() {})
		finished := make(chan error, 1)

		go func() { finished <- startupLogin(t.Context(), login) }()

		synctest.Wait()

		_, err := login.Next(t.Context(), "", "")
		if err != nil {
			t.Errorf("the queued call must be let through after the login, got %v", err)
		}

		err = <-finished
		if err != nil || !api.sendCodeUncapped {
			t.Errorf("the startup login must spend the credentials, err=%v uncapped=%v", err, api.sendCodeUncapped)
		}
	})
}

// answerLoginPrompt answers whichever single field the prompt asks for. The
// gate names the field after the login step, so the schema identifies it.
func answerLoginPrompt(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
	answers := map[string]string{
		string(tgclient.LoginStepPhone):          "+15550100",
		string(tgclient.LoginStepEmail):          "a@example.com",
		string(tgclient.LoginStepEmailSetupCode): "777",
		string(tgclient.LoginStepCode):           "12345",
		string(tgclient.LoginStepPassword):       "hunter2",
	}

	for _, field := range promptFields(req.Params.RequestedSchema) {
		value, known := answers[field]
		if !known {
			continue
		}

		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{field: value}}, nil
	}

	return &mcp.ElicitResult{Action: "decline"}, nil
}

// promptFields lists the schema's property names. The schema crosses the wire
// as plain JSON, so it arrives as a map rather than the type the server built.
func promptFields(schema any) []string {
	switch s := schema.(type) {
	case *jsonschema.Schema:
		return slices.Collect(maps.Keys(s.Properties))
	case map[string]any:
		props, ok := s["properties"].(map[string]any)
		if !ok {
			return nil
		}

		return slices.Collect(maps.Keys(props))
	default:
		return nil
	}
}
