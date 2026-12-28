// Package main provides the entry point for the mcp-tg MCP server.
package main

import (
	"context"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/gotd/log/logzap"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"golang.org/x/sync/errgroup"

	"github.com/lexfrei/mcp-tg/v2/internal/completions"
	"github.com/lexfrei/mcp-tg/v2/internal/config"
	"github.com/lexfrei/mcp-tg/v2/internal/events"
	mcpmw "github.com/lexfrei/mcp-tg/v2/internal/middleware"
	"github.com/lexfrei/mcp-tg/v2/internal/prompts"
	"github.com/lexfrei/mcp-tg/v2/internal/resources"
	tgclient "github.com/lexfrei/mcp-tg/v2/internal/telegram"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	serverName        = "mcp-tg"
	readHeaderTimeout = 10 * time.Second
	shutdownTimeout   = 5 * time.Second
	httpIdleTimeout   = 60 * time.Second
)

var (
	version  = "dev"
	revision = "unknown"
)

// ErrUnknownTool is returned when TELEGRAM_TOOLS or TELEGRAM_DISABLED_TOOLS
// names a tool the server does not have.
var ErrUnknownTool = errors.New("unknown tool name in TELEGRAM_TOOLS or TELEGRAM_DISABLED_TOOLS")

func main() {
	if versionRequested(os.Args) {
		runVersion()

		return
	}

	if loginRequested(os.Args) {
		if loginErr := runLogin(); loginErr != nil {
			log.Printf("login error: %v", loginErr)
			os.Exit(1)
		}

		return
	}

	err := run()
	if err != nil {
		log.Printf("server error: %v", err)
		os.Exit(1)
	}
}

func run() error {
	level, levelErr := resolveLogLevel(os.Args, os.Getenv("MCP_LOG_LEVEL"))
	if levelErr != nil {
		return levelErr
	}

	logger := newLogger(level)
	logStartupVersion(logger)

	cfg, cfgErr := config.Load()
	if cfgErr != nil {
		return errors.Wrap(cfgErr, "invalid configuration")
	}

	if dirErr := ensureFileStorageDir(cfg, cfg.InsecureStorage); dirErr != nil {
		return dirErr
	}

	health := mcpmw.NewSessionHealth()

	storage, storageErr := newSessionStorage(cfg, cfg.InsecureStorage)
	if storageErr != nil {
		return storageErr
	}

	device := mcpDevice()

	resolver, resolverErr := newResolver(cfg.Proxy)
	if resolverErr != nil {
		return resolverErr
	}

	transcriptionBroker := tgclient.NewTranscriptionBroker()
	subscriptionBroker := tgclient.NewSubscriptionBroker()
	peers := tgclient.NewPeerCache()

	tgClient := telegram.NewClient(cfg.AppID, cfg.AppHash, telegram.Options{
		SessionStorage: storage,
		Logger:         logzap.New(newGotdLogger(level)),
		Device:         device,
		Resolver:       resolver,
		UpdateHandler:  newUpdateDispatcher(transcriptionBroker, subscriptionBroker, peers),
		RequestTimeout: requestDeadline,
		// Order is outermost first, and the nesting decides whose budget
		// multiplies whose. With FLOOD_WAIT outermost a server-named delay is
		// slept once per flood attempt, with the fast 500 cycle nested inside
		// it; reversed, that delay would be slept inside every server-error
		// attempt instead. A 420 passes straight through the server-error
		// middleware either way, so the order is about the sleeping, not about
		// honouring the delay the server asked for.
		Middlewares: []telegram.Middleware{
			// Outermost so a resend after a dropped connection travels the whole
			// chain again and keeps its FLOOD_WAIT and 500 handling.
			newConnectionLossMiddleware(logger),
			newFloodWaitMiddleware(logger),
			newServerErrorMiddleware(logger, serverErrorBaseDelay),
			newAuthRevokedMiddleware(health, logger),
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	setupSignalHandler(ctx, cancel)

	return startServer(ctx, cancel, tgClient, transcriptionBroker, subscriptionBroker, peers, cfg, health, logger)
}

// newUpdateDispatcher routes the update stream. The peer cache sees every
// update, those without a handler included.
func newUpdateDispatcher(
	transcriptions *tgclient.TranscriptionBroker, subscriptions *tgclient.SubscriptionBroker, peers *tgclient.PeerCache,
) tg.UpdateDispatcher {
	dispatcher := tg.NewUpdateDispatcher()
	dispatcher.OnBefore(peers.HandleUpdate)
	dispatcher.OnTranscribedAudio(transcriptions.HandleUpdate)
	dispatcher.OnNewMessage(subscriptions.HandleNewMessage)
	dispatcher.OnNewChannelMessage(subscriptions.HandleNewChannelMessage)

	return dispatcher
}

// startServer builds the server and runs it next to the Telegram client. The
// server is built first, so a wrong tool name is reported even when Telegram
// is unreachable.
func startServer(
	ctx context.Context, cancel context.CancelFunc, tgClient *telegram.Client,
	transcriptionBroker *tgclient.TranscriptionBroker, subscriptionBroker *tgclient.SubscriptionBroker,
	peers *tgclient.PeerCache, cfg *config.Config, health *mcpmw.SessionHealth, logger *slog.Logger,
) error {
	authDone := make(chan struct{})
	login := newLogin(tgClient, cfg, health, authDone, logger)

	// Guarded, because a stdio server takes requests before the client runs,
	// and not every path to Telegram goes through the login gate.
	api := tg.NewClient(login.Guard(tgClient))
	wrapper := tgclient.NewWrapperOnUpdates(api, transcriptionBroker, peers)
	wrapper.LogTo(logger)

	client := accessClient(wrapper, &cfg.Access)

	policy := toolPolicy(&cfg.Access)

	if cfg.HTTPOnly {
		server, err := newHeadlessServer(
			client, cfg.DownloadDir, cfg.FileRoots, subscriptionBroker, authDone, health, policy, logger)
		if err != nil {
			return err
		}

		return startHeadless(ctx, tgClient, server, login, cfg, logger)
	}

	server, err := buildServer(
		client, cfg.DownloadDir, cfg.FileRoots, subscriptionBroker, authDone, health, login, policy, logger)
	if err != nil {
		return err
	}

	return startStdio(ctx, cancel, tgClient, server, login, cfg, logger)
}

// accessClient puts the peer allowlist in front of wrapper when the access
// settings name peers.
func accessClient(wrapper *tgclient.Wrapper, access *config.Access) tgclient.Client {
	if len(access.AllowedPeers) == 0 {
		return wrapper
	}

	return tgclient.NewPeerAllowlist(wrapper, access.AllowedPeers)
}

func toolPolicy(access *config.Access) tools.ToolPolicy {
	return tools.NewToolPolicy(access.ReadOnly, access.Tools, access.DisabledTools, len(access.AllowedPeers) > 0)
}

// startStdio runs the server with stdio as the primary transport (the default
// one-process-per-client mode) plus an optional additional HTTP transport.
// The login prompts through the stdio session, so this mode can complete an
// interactive login: by elicitation on clients before 2026-07-28, and by input
// requests returned from the tool call on later ones.
//
// The client is served before Telegram is connected, because gotd keeps
// retrying an unreachable Telegram forever and the client would get no answer
// even to initialize. The login is reserved until then.
func startStdio(
	ctx context.Context, cancel context.CancelFunc, tgClient *telegram.Client,
	server *mcp.Server, login *tgclient.Login, cfg *config.Config, logger *slog.Logger,
) error {
	login.Reserve()

	stdioSession, err := server.Connect(ctx, &mcp.StdioTransport{}, nil)
	if err != nil {
		return errors.Wrap(err, "connecting stdio transport")
	}

	group, groupCtx := errgroup.WithContext(ctx)

	group.Go(func() error {
		return revokedExitError(tgClient.Run(groupCtx, func(ctx context.Context) error {
			err := settleLogin(ctx, login, logger)
			if err != nil {
				return err
			}

			<-ctx.Done()

			return nil
		}))
	})

	group.Go(func() error {
		return waitForTransports(groupCtx, cancel, server, stdioSession, cfg, logger)
	})

	return group.Wait() //nolint:wrapcheck // errors are already wrapped inside group goroutines.
}

// startHeadless runs the server with HTTP as the only transport and no stdio
// peer. One process and one Telegram connection serve many concurrent MCP
// clients — the shared-daemon mode.
//
// Auth cannot elicit interactively here (there is no client session to prompt),
// so it relies on a session persisted by an earlier `mcp-tg login` — in the OS
// keychain by default, or a plaintext file under --insecure-storage. If none is
// valid it fails fast via headlessLoginRequired, pointing at `mcp-tg login`.
func startHeadless(
	ctx context.Context, tgClient *telegram.Client, server *mcp.Server, login *tgclient.Login,
	cfg *config.Config, logger *slog.Logger,
) error {
	return revokedExitError(tgClient.Run(ctx, func(ctx context.Context) error {
		err := headlessLogin(ctx, login, envCredentials(cfg))
		if err != nil {
			return err
		}

		logger.Info("starting in HTTP-only headless mode (shared daemon)")

		return runHTTPServer(ctx, server, cfg.HTTPAddr(), logger)
	}))
}

// errCredentialsUnused is marked ErrLoginInputRequired so loginWouldFix maps it
// to the `mcp-tg login` guidance.
var errCredentialsUnused = errors.Mark(
	errors.New("TELEGRAM_PHONE, TELEGRAM_AUTH_CODE and TELEGRAM_PASSWORD are not used in headless mode"),
	tgclient.ErrLoginInputRequired)

// headlessLogin checks the session of a daemon nobody can prompt. It never
// spends the credentials in env: the login code comes from an auth.sendCode the
// daemon would have to send first, and the service manager restarting the
// daemon would send the account a new one on every start.
func headlessLogin(ctx context.Context, login *tgclient.Login, env tgclient.Credentials) error {
	err := login.Probe(withUncappedFloodWait(ctx, login.RateLimited))
	if err == nil && !login.Done() {
		err = tgclient.ErrLoginInputRequired
		if env != (tgclient.Credentials{}) {
			err = errCredentialsUnused
		}
	}

	switch {
	case err == nil:
		return nil
	case loginWouldFix(err):
		return headlessLoginRequired(err)
	default:
		// A transient failure (network, 5xx, DC migration) that re-login cannot
		// fix — surface it as-is instead of the misleading login-required message.
		return errors.Wrap(err, "logging in to Telegram")
	}
}

// newHeadlessServer builds the MCP server for headless HTTP-only mode. It is a
// named seam so the daemon and its tests construct the server identically.
func newHeadlessServer(
	client tgclient.Client, downloadDir string, fileRoots []string, broker *tgclient.SubscriptionBroker,
	authDone chan struct{}, health *mcpmw.SessionHealth, policy tools.ToolPolicy, logger *slog.Logger,
) (*mcp.Server, error) {
	return buildServer(client, downloadDir, fileRoots, broker, authDone, health, nil, policy, logger)
}

// buildServer constructs the MCP server with all tools, resources, prompts, and
// middleware. login, when non-nil, is offered to every Telegram tool so the
// first call that needs an account can log in; pass nil when there is no
// Telegram client to log into. policy decides which tools are registered; a
// policy naming a tool that does not exist is ErrUnknownTool.
func buildServer(
	client tgclient.Client, downloadDir string, fileRoots []string, broker *tgclient.SubscriptionBroker,
	authDone chan struct{}, health *mcpmw.SessionHealth, login *tgclient.Login, policy tools.ToolPolicy,
	logger *slog.Logger,
) (*mcp.Server, error) {
	opts := newServerOptions(client, broker, policy, logger)

	server := mcp.NewServer(
		&mcp.Implementation{
			Name:    serverName,
			Version: version + "+" + revision,
		},
		opts,
	)

	// Wire the notifier now that the server exists: the update dispatcher was
	// registered before Run, but ResourceUpdated needs the built server.
	broker.SetNotifier(newResourceUpdater(server))

	registry := tools.NewRegistry(policy)
	registerTools(server, client, broker, registry, tools.NewLoginGate(login), downloadDir, fileRoots)

	if err := unknownToolsError(registry); err != nil {
		return nil, err
	}

	resources.Register(server, client)
	prompts.Register(server, client)

	err := events.Register(server, client, registry)
	if err != nil {
		return nil, errors.Wrap(err, "registering events")
	}

	var awaitStartup func(context.Context) error
	if login != nil {
		awaitStartup = login.Await
	}

	server.AddReceivingMiddleware(
		receivingMiddlewares(opts.Logger, registry.BoolFields, authDone, awaitStartup, health)...)

	return server, nil
}

func unknownToolsError(registry *tools.Registry) error {
	unknown := registry.UnknownTools()
	if len(unknown) == 0 {
		return nil
	}

	return errors.Errorf("%w: %s", ErrUnknownTool, strings.Join(unknown, ", "))
}

// receivingMiddlewares returns the server middleware chain; the first entry is
// the outermost wrapper. Logging must wrap the auth guard so calls rejected
// before reaching a handler (every tool call made while authentication is
// still pending) show up in the request log too.
func receivingMiddlewares(
	logger *slog.Logger, boolFields tools.BoolFieldRegistry, authDone chan struct{},
	awaitStartup func(context.Context) error, health *mcpmw.SessionHealth,
) []mcp.Middleware {
	return []mcp.Middleware{
		mcpmw.NewLogging(logger),
		events.NewProtocolGuard(),
		mcpmw.NewBoolCoercer(boolFields),
		mcpmw.NewAuthGuard(authDone, awaitStartup),
		mcpmw.NewSessionGuard(health, tools.OfflineTools()),
	}
}

// newLogin builds the login flow. Arming revocation tracking is deferred to
// the moment the account is authorized: the session probe answers
// AUTH_KEY_UNREGISTERED for a fresh or revoked session, and that expected
// pre-login 401 must not be mistaken for a revocation.
func newLogin(
	tgClient *telegram.Client, cfg *config.Config, health *mcpmw.SessionHealth,
	authDone chan struct{}, logger *slog.Logger,
) *tgclient.Login {
	return tgclient.NewLogin(tgclient.NewLoginAPI(tgClient.Auth(), tgClient.API()), envCredentials(cfg), logger, func() {
		health.Arm()
		close(authDone)
	})
}

func envCredentials(cfg *config.Config) tgclient.Credentials {
	return tgclient.Credentials{Phone: cfg.Phone, Code: cfg.AuthCode, Password: cfg.Password}
}

// settleLogin takes the login as far as it goes without a human. Missing
// input is not a failure here — a client can supply it on the first tool call
// — but anything else is, since it says nothing about whether a login would
// help.
func settleLogin(ctx context.Context, login *tgclient.Login, logger *slog.Logger) error {
	err := startupLogin(ctx, login)

	switch {
	case err == nil:
		return nil
	case errors.Is(err, tgclient.ErrLoginInputRequired):
		logger.Info("no Telegram session — the first tool call will prompt for the login, or " + terminalLogin)

		return nil
	default:
		return errors.Wrap(err, "logging in to Telegram")
	}
}

// terminalLogin is how to replace the session from a terminal. A running server
// keeps the auth key it connected with and gotd saves that key over the stored
// session on every connection init, so a login written under it is overwritten
// on its next reconnect; a service manager restarting an exited daemon does the
// same. Stopping first and starting after is what makes the new session stick.
// It names processes, not clients: with MCP_HTTP_PORT set, a stdio server keeps
// running after its client quits.
const terminalLogin = "stop every mcp-tg process that uses this session (for a daemon, stop its service), " +
	"run `mcp-tg login` in a terminal, then start them again"

// startupLogin probes the session and spends whatever credentials the
// environment supplies, with the FLOOD_WAIT cap lifted (withUncappedFloodWait).
func startupLogin(ctx context.Context, login *tgclient.Login) error {
	//nolint:wrapcheck // each caller wraps it in its own words.
	return login.RunUnattended(withUncappedFloodWait(ctx, login.RateLimited))
}

// headlessLoginRequired turns a headless startup login failure into an
// actionable message: the fix is the interactive login the daemon cannot
// perform itself.
func headlessLoginRequired(cause error) error {
	return errors.Wrap(cause,
		"no valid Telegram session and the headless daemon cannot log in by itself — "+terminalLogin)
}

// loginWouldFix reports whether a headless startup auth failure is one that
// `mcp-tg login` can actually resolve — a missing session or a revoked auth key from
// the known-fixable set. It deliberately does not treat every 401 as fixable:
// terminal account states (USER_DEACTIVATED / _BAN) are also 401 but re-login
// cannot fix them, so — like authRevokedCodes — they must surface unchanged
// rather than as misleading "run mcp-tg login" guidance. Transient failures
// (network, 5xx, DC migration) likewise surface as-is.
func loginWouldFix(err error) bool {
	if _, revoked := revokedCode(err); revoked {
		return true
	}

	return errors.Is(err, tgclient.ErrLoginInputRequired)
}

// revokedExitError wraps the error tgClient.Run returns when the connection ends.
// Some revoked-session codes (notably AUTH_KEY_DUPLICATED) are classified by gotd
// as permanent *connection* errors, so they tear down the client instead of
// surfacing through the invoker middleware — the daemon exits here rather than
// staying up and fast-failing tool calls. Point the operator at `mcp-tg login`
// with the same guidance as the invoker path; otherwise fall back to the generic
// stop message. A nil error (clean shutdown) stays nil.
func revokedExitError(err error) error {
	if code, ok := revokedCode(err); ok {
		return errors.Wrapf(err,
			"Telegram session revoked (%s) — the server cannot recover on its own; "+terminalLogin, code)
	}

	return errors.Wrap(err, "telegram client stopped")
}

func waitForTransports(
	ctx context.Context,
	cancel context.CancelFunc,
	server *mcp.Server,
	stdioSession *mcp.ServerSession,
	cfg *config.Config,
	logger *slog.Logger,
) error {
	group, groupCtx := errgroup.WithContext(ctx)
	httpEnabled := cfg.HTTPEnabled()

	sessionEnded := make(chan error, 1)

	go func() { sessionEnded <- stdioSession.Wait() }()

	group.Go(func() error {
		// The session does not follow ctx, and closing it would wait for the
		// calls in flight, so a stopping server leaves it behind.
		select {
		case <-groupCtx.Done():
			return nil
		case waitErr := <-sessionEnded:
			if waitErr != nil && groupCtx.Err() == nil {
				return errors.Wrap(waitErr, "stdio session ended")
			}
		}

		if !httpEnabled {
			cancel()
		}

		return nil
	})

	if httpEnabled {
		group.Go(func() error {
			return runHTTPServer(groupCtx, server, cfg.HTTPAddr(), logger)
		})
	}

	return group.Wait() //nolint:wrapcheck // errors are already wrapped inside group goroutines.
}

const sessionFilePerms = 0o600

// ensureSessionPerms sets restrictive permissions on the session file
// if it already exists. gotd/td creates it with default umask (often 0644),
// but it contains MTProto auth keys and should not be world-readable.
func ensureSessionPerms(path string) {
	_ = os.Chmod(path, sessionFilePerms)
}

// ensureFileStorageDir prepares the session-file directory, but only for
// insecure/file storage. Keychain mode writes no file — TELEGRAM_SESSION_FILE is
// just the keychain account key there — so it must not create or require any
// filesystem path.
func ensureFileStorageDir(cfg *config.Config, insecure bool) error {
	if !insecure {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(cfg.SessionFile), 0o700); err != nil {
		return errors.Wrap(err, "creating session directory")
	}

	ensureSessionPerms(cfg.SessionFile)

	return nil
}

func setupSignalHandler(ctx context.Context, cancel context.CancelFunc) {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		select {
		case <-sigChan:
			cancel()
		case <-ctx.Done():
		}

		signal.Stop(sigChan)
	}()
}

// newLogger builds the structured logger used for MCP request logging and the
// invoker middlewares, at the level resolved from --log-level / MCP_LOG_LEVEL.
// Text handler to stderr, which launchd routes into the daemon log. One logger
// is threaded through the whole server so the configured level applies
// everywhere, rather than a second logger silently pinning info.
func newLogger(level slog.Level) *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: level,
	}))
}

// sessionLifecycleQuieter moves the SDK's per-session bookkeeping records from
// INFO to DEBUG. Over stateless HTTP a session lives for one request, so they
// would add three records to every request. The SDK's own switch for this is the
// MCPGODEBUG variable, which it reads before main runs.
type sessionLifecycleQuieter struct {
	slog.Handler
}

//nolint:gocritic // hugeParam: slog.Handler fixes the signature.
func (quieter sessionLifecycleQuieter) Handle(ctx context.Context, rec slog.Record) error {
	switch rec.Message {
	case "server connecting", "server session connected", "server session disconnected":
		if !quieter.Enabled(ctx, slog.LevelDebug) {
			return nil
		}

		rec.Level = slog.LevelDebug
	}

	//nolint:wrapcheck // a slog.Handler passes the inner handler's error through.
	return quieter.Handler.Handle(ctx, rec)
}

func (quieter sessionLifecycleQuieter) WithAttrs(attrs []slog.Attr) slog.Handler {
	return sessionLifecycleQuieter{quieter.Handler.WithAttrs(attrs)}
}

func (quieter sessionLifecycleQuieter) WithGroup(name string) slog.Handler {
	return sessionLifecycleQuieter{quieter.Handler.WithGroup(name)}
}

// zapLevel maps a slog.Level onto the nearest zapcore.Level so the gotd zap
// logger honours the same --log-level / MCP_LOG_LEVEL as the slog logger.
func zapLevel(level slog.Level) zapcore.Level {
	switch {
	case level <= slog.LevelDebug:
		return zapcore.DebugLevel
	case level <= slog.LevelInfo:
		return zapcore.InfoLevel
	case level <= slog.LevelWarn:
		return zapcore.WarnLevel
	default:
		return zapcore.ErrorLevel
	}
}

// newGotdLogger builds the zap logger handed to gotd so MTProto connection,
// migration, and auth-key lifecycle events land in the daemon log. Without it
// gotd defaults to a nop logger and an incident leaves no client-side trace —
// exactly what made the last AUTH_KEY_UNREGISTERED hard to explain.
//
// It uses the console encoder with ISO8601 timestamps so gotd lines read as
// plain text alongside the slog output on the same stderr stream, rather than
// JSON amid key=value. Falls back to a nop logger if zap construction fails,
// never blocking startup.
//
// It honours the same resolved level as the slog logger, so --log-level debug
// turns on the full gotd connection trace and warn/error quiet gotd's info
// chatter — otherwise the level would apply to the slog side only.
func newGotdLogger(level slog.Level) *zap.Logger {
	cfg := zap.NewProductionConfig()
	cfg.Encoding = "console"
	cfg.EncoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
	cfg.Level = zap.NewAtomicLevelAt(zapLevel(level))

	// This is a diagnostic logger whose whole point is to preserve the context of
	// a connection/auth incident. Production sampling would thin out repeated
	// lines (e.g. "Restarting connection") during exactly the reconnect storm we
	// want fully logged, so disable it.
	cfg.Sampling = nil

	logger, err := cfg.Build()
	if err != nil {
		return zap.NewNop()
	}

	return logger
}

// mcpDevice is the client identity sent to Telegram in initConnection and shown
// in the account's Devices list. Without it gotd fills defaults that read as
// the Go runtime version (as device model) and gotd's own version — this
// names the client mcp-tg instead. SetDefaults only fills empty fields, so the
// values set here are preserved and the language codes are filled in.
func mcpDevice() telegram.DeviceConfig {
	device := telegram.DeviceConfig{
		DeviceModel:   serverName,
		SystemVersion: runtime.GOOS + "/" + runtime.GOARCH,
		AppVersion:    version + "+" + shortRevision(revision),
	}
	device.SetDefaults()

	return device
}

// shortRevisionLen bounds the git SHA shown in the Devices list; a release
// revision is a full 40-char SHA, which is noise in that UI.
const shortRevisionLen = 8

func shortRevision(revision string) string {
	if len(revision) > shortRevisionLen {
		return revision[:shortRevisionLen]
	}

	return revision
}

func newServerOptions(
	client tgclient.Client, broker *tgclient.SubscriptionBroker, policy tools.ToolPolicy, logger *slog.Logger,
) *mcp.ServerOptions {
	return &mcp.ServerOptions{
		Instructions: serverInstructions(&policy),
		Logger:       slog.New(sessionLifecycleQuieter{logger.Handler()}),
		// No KeepAlive: the SDK starts it before version negotiation and keeps
		// sending server-to-client pings to 2026-07-28 clients, which reject them
		// and drop the stdio connection.
		CompletionHandler:  completions.NewHandler(client),
		SubscribeHandler:   newSubscribeHandler(client, broker),
		UnsubscribeHandler: newUnsubscribeHandler(broker),
		// Applies to discover, the list methods and resources/read. The SDK
		// defaults an unset scope to "public", and a resource read here is one
		// account's chat history.
		SetCacheable: func(_ context.Context, _ mcp.Request, cacheable *mcp.Cacheable) {
			cacheable.CacheScope = "private"
		},
	}
}

func registerTools(
	server *mcp.Server, client tgclient.Client, listener tools.MessageListener, registry *tools.Registry,
	gate *tools.LoginGate, downloadDir string, fileRoots []string,
) {
	tools.AddTool(server, registry, gate, tools.ServerVersionTool(),
		tools.NewServerVersionHandler(version, revision, runtime.Version()))
	tools.AddTool(server, registry, gate, tools.FormattingHelpTool(), tools.NewFormattingHelpHandler())
	tools.AddTool(server, registry, gate, tools.ProfileGetTool(), tools.NewProfileGetHandler(client))
	tools.AddTool(server, registry, gate, tools.DialogsListTool(), tools.NewDialogsListHandler(client))
	tools.AddTool(server, registry, gate, tools.DialogsSearchTool(), tools.NewDialogsSearchHandler(client))
	tools.AddTool(server, registry, gate, tools.DialogsGetInfoTool(), tools.NewDialogsGetInfoHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesListTool(), tools.NewMessagesListHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesGetTool(), tools.NewMessagesGetHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesContextTool(), tools.NewMessagesContextHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesSearchTool(), tools.NewMessagesSearchHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesSendTool(), tools.NewMessagesSendHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesEditTool(), tools.NewMessagesEditHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesDeleteTool(), tools.NewMessagesDeleteHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesForwardTool(), tools.NewMessagesForwardHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesPinTool(), tools.NewMessagesPinHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesReactTool(), tools.NewMessagesReactHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesMarkReadTool(), tools.NewMessagesMarkReadHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesTranscribeAudioTool(), tools.NewMessagesTranscribeAudioHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesWaitTool(), tools.NewMessagesWaitHandler(client, listener))

	// Phase 2: Contacts, Users, Groups, Chat management tools.
	tools.AddTool(server, registry, gate, tools.ContactsGetTool(), tools.NewContactsGetHandler(client))
	tools.AddTool(server, registry, gate, tools.ContactsSearchTool(), tools.NewContactsSearchHandler(client))
	tools.AddTool(server, registry, gate, tools.UsersGetTool(), tools.NewUsersGetHandler(client))
	tools.AddTool(server, registry, gate, tools.UsersPhotosTool(), tools.NewUsersPhotosHandler(client))
	tools.AddTool(server, registry, gate, tools.UsersBlockTool(), tools.NewUsersBlockHandler(client))
	tools.AddTool(server, registry, gate, tools.UsersCommonChatsTool(), tools.NewUsersCommonChatsHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsListTool(), tools.NewGroupsListHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsInfoTool(), tools.NewGroupsInfoHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsJoinTool(), tools.NewGroupsJoinHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsLeaveTool(), tools.NewGroupsLeaveHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsRenameTool(), tools.NewGroupsRenameHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsMembersAddTool(), tools.NewGroupsMembersAddHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsMembersRemoveTool(), tools.NewGroupsMembersRemoveHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsInviteLinkGetTool(), tools.NewGroupsInviteLinkGetHandler(client))
	tools.AddTool(server, registry, gate,
		tools.GroupsInviteLinkCreateTool(), tools.NewGroupsInviteLinkCreateHandler(client))
	tools.AddTool(server, registry, gate,
		tools.GroupsInviteLinkListTool(), tools.NewGroupsInviteLinkListHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsInviteLinkRevokeTool(), tools.NewGroupsInviteLinkRevokeHandler(client))
	tools.AddTool(server, registry, gate, tools.ChatsAdminsTool(), tools.NewChatsAdminsHandler(client))
	tools.AddTool(server, registry, gate, tools.ChatsPermissionsTool(), tools.NewChatsPermissionsHandler(client))

	// Phase 3: Media, Files, Chat Management, Profile tools.
	tools.AddTool(server, registry, gate, tools.MessagesSendFileTool(), tools.NewMessagesSendFileHandler(client, fileRoots))
	tools.AddTool(server, registry, gate, tools.MediaDownloadTool(), tools.NewMediaDownloadHandler(client, downloadDir, fileRoots))
	tools.AddTool(server, registry, gate, tools.MediaUploadTool(), tools.NewMediaUploadHandler(client, fileRoots))
	tools.AddTool(server, registry, gate, tools.MediaSendAlbumTool(), tools.NewMediaSendAlbumHandler(client, fileRoots))
	tools.AddTool(server, registry, gate, tools.ChatsCreateTool(), tools.NewChatsCreateHandler(client))
	tools.AddTool(server, registry, gate, tools.ChatsArchiveTool(), tools.NewChatsArchiveHandler(client))
	tools.AddTool(server, registry, gate, tools.ChatsMuteTool(), tools.NewChatsMuteHandler(client))
	tools.AddTool(server, registry, gate, tools.ChatsDeleteTool(), tools.NewChatsDeleteHandler(client))
	tools.AddTool(server, registry, gate, tools.ChatsSetPhotoTool(), tools.NewChatsSetPhotoHandler(client, fileRoots))
	tools.AddTool(server, registry, gate, tools.ChatsSetDescriptionTool(), tools.NewChatsSetDescriptionHandler(client))
	tools.AddTool(server, registry, gate, tools.ChatsGetSendAsTool(), tools.NewChatsGetSendAsHandler(client))
	tools.AddTool(server, registry, gate, tools.ChatsSetSendAsTool(), tools.NewChatsSetSendAsHandler(client))
	tools.AddTool(server, registry, gate, tools.ProfileSetNameTool(), tools.NewProfileSetNameHandler(client))
	tools.AddTool(server, registry, gate, tools.ProfileSetBioTool(), tools.NewProfileSetBioHandler(client))
	tools.AddTool(server, registry, gate, tools.ProfileSetPhotoTool(), tools.NewProfileSetPhotoHandler(client, fileRoots))

	// Phase 4: Topics, Stickers, Drafts, Folders, Status tools.
	tools.AddTool(server, registry, gate, tools.TopicsListTool(), tools.NewTopicsListHandler(client))
	tools.AddTool(server, registry, gate, tools.TopicsSearchTool(), tools.NewTopicsSearchHandler(client))
	tools.AddTool(server, registry, gate, tools.StickersSearchTool(), tools.NewStickersSearchHandler(client))
	tools.AddTool(server, registry, gate, tools.StickersListSetsTool(), tools.NewStickersListSetsHandler(client))
	tools.AddTool(server, registry, gate, tools.CustomEmojiSearchTool(), tools.NewCustomEmojiSearchHandler(client))
	tools.AddTool(server, registry, gate, tools.CustomEmojiGetTool(), tools.NewCustomEmojiGetHandler(client))
	tools.AddTool(server, registry, gate, tools.StickersGetSetTool(), tools.NewStickersGetSetHandler(client))
	tools.AddTool(server, registry, gate, tools.StickersSendTool(), tools.NewStickersSendHandler(client))
	tools.AddTool(server, registry, gate, tools.DraftsSetTool(), tools.NewDraftsSetHandler(client))
	tools.AddTool(server, registry, gate, tools.DraftsClearTool(), tools.NewDraftsClearHandler(client))
	tools.AddTool(server, registry, gate, tools.FoldersListTool(), tools.NewFoldersListHandler(client))
	tools.AddTool(server, registry, gate, tools.FoldersCreateTool(), tools.NewFoldersCreateHandler(client))
	tools.AddTool(server, registry, gate, tools.FoldersEditTool(), tools.NewFoldersEditHandler(client))
	tools.AddTool(server, registry, gate, tools.FoldersDeleteTool(), tools.NewFoldersDeleteHandler(client))
	tools.AddTool(server, registry, gate, tools.TypingSendTool(), tools.NewTypingSendHandler(client))
	tools.AddTool(server, registry, gate, tools.OnlineStatusSetTool(), tools.NewOnlineStatusSetHandler(client))

	// Phase 5: Extended coverage tools.
	tools.AddTool(server, registry, gate, tools.MessagesGetScheduledTool(), tools.NewMessagesGetScheduledHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesSearchGlobalTool(), tools.NewMessagesSearchGlobalHandler(client))
	tools.AddTool(server, registry, gate, tools.ContactsListBlockedTool(), tools.NewContactsListBlockedHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesGetReactionsTool(), tools.NewMessagesGetReactionsHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsMembersListTool(), tools.NewGroupsMembersListHandler(client))
	tools.AddTool(server, registry, gate, tools.ContactsGetStatusesTool(), tools.NewContactsGetStatusesHandler(client))
	tools.AddTool(server, registry, gate, tools.DialogsPinTool(), tools.NewDialogsPinHandler(client))
	tools.AddTool(server, registry, gate, tools.DialogsMarkUnreadTool(), tools.NewDialogsMarkUnreadHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsSlowmodeTool(), tools.NewGroupsSlowmodeHandler(client))
	tools.AddTool(server, registry, gate, tools.TopicsCreateTool(), tools.NewTopicsCreateHandler(client))
	tools.AddTool(server, registry, gate, tools.TopicsEditTool(), tools.NewTopicsEditHandler(client))
	tools.AddTool(server, registry, gate, tools.ContactsAddTool(), tools.NewContactsAddHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsAdminSetTool(), tools.NewGroupsAdminSetHandler(client))
	tools.AddTool(server, registry, gate, tools.ContactsDeleteTool(), tools.NewContactsDeleteHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesDeleteHistoryTool(), tools.NewMessagesDeleteHistoryHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesClearAllDraftsTool(), tools.NewMessagesClearAllDraftsHandler(client))

	// Media extras and inline bots.
	tools.AddTool(server, registry, gate, tools.MediaSendVoiceTool(), tools.NewMediaSendVoiceHandler(client, fileRoots))
	tools.AddTool(server, registry, gate, tools.MediaGetInfoTool(), tools.NewMediaGetInfoHandler(client))
	tools.AddTool(server, registry, gate, tools.MediaViewTool(), tools.NewMediaViewHandler(client))
	tools.AddTool(server, registry, gate, tools.InlineQueryTool(), tools.NewInlineQueryHandler(client))
	tools.AddTool(server, registry, gate, tools.InlineSendTool(), tools.NewInlineSendHandler(client))

	// Message utilities.
	tools.AddTool(server, registry, gate, tools.MessagesGetLinkTool(), tools.NewMessagesGetLinkHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesGetReadByTool(), tools.NewMessagesGetReadByHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesUnpinAllTool(), tools.NewMessagesUnpinAllHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesSendContactTool(), tools.NewMessagesSendContactHandler(client))
	tools.AddTool(server, registry, gate, tools.DraftsListTool(), tools.NewDraftsListHandler(client))

	// Account settings, contacts and public search.
	tools.AddTool(server, registry, gate, tools.PrivacyGetTool(), tools.NewPrivacyGetHandler(client))
	tools.AddTool(server, registry, gate, tools.PrivacySetTool(), tools.NewPrivacySetHandler(client))
	tools.AddTool(server, registry, gate, tools.ProfileDeletePhotoTool(), tools.NewProfileDeletePhotoHandler(client))
	tools.AddTool(server, registry, gate, tools.ChatsSearchPublicTool(), tools.NewChatsSearchPublicHandler(client))
	tools.AddTool(server, registry, gate, tools.ContactsListTool(), tools.NewContactsListHandler(client))
	tools.AddTool(server, registry, gate, tools.ContactsImportTool(), tools.NewContactsImportHandler(client))
	tools.AddTool(server, registry, gate, tools.FoldersReorderTool(), tools.NewFoldersReorderHandler(client))
	tools.AddTool(server, registry, gate, tools.FoldersInviteLinkCreateTool(), tools.NewFoldersInviteLinkCreateHandler(client))
	tools.AddTool(server, registry, gate, tools.FoldersInviteLinkListTool(), tools.NewFoldersInviteLinkListHandler(client))
	tools.AddTool(server, registry, gate, tools.FoldersInviteLinkEditTool(), tools.NewFoldersInviteLinkEditHandler(client))
	tools.AddTool(server, registry, gate, tools.FoldersInviteLinkRevokeTool(), tools.NewFoldersInviteLinkRevokeHandler(client))
	tools.AddTool(server, registry, gate, tools.FoldersInviteCheckTool(), tools.NewFoldersInviteCheckHandler(client))
	tools.AddTool(server, registry, gate, tools.FoldersJoinInviteTool(), tools.NewFoldersJoinInviteHandler(client))
	tools.AddTool(server, registry, gate, tools.FoldersLeaveTool(), tools.NewFoldersLeaveHandler(client))

	// Bots: keyboards, polls, bot info.
	tools.AddTool(server, registry, gate, tools.MessagesGetButtonsTool(), tools.NewMessagesGetButtonsHandler(client))
	tools.AddTool(server, registry, gate, tools.MessagesPressButtonTool(), tools.NewMessagesPressButtonHandler(client))
	tools.AddTool(server, registry, gate, tools.PollsCreateTool(), tools.NewPollsCreateHandler(client))
	tools.AddTool(server, registry, gate, tools.PollsGetTool(), tools.NewPollsGetHandler(client))
	tools.AddTool(server, registry, gate, tools.PollsVoteTool(), tools.NewPollsVoteHandler(client))
	tools.AddTool(server, registry, gate, tools.ChecklistsCreateTool(), tools.NewChecklistsCreateHandler(client))
	tools.AddTool(server, registry, gate, tools.ChecklistsMarkTool(), tools.NewChecklistsMarkHandler(client))
	tools.AddTool(server, registry, gate, tools.ChecklistsAddTasksTool(), tools.NewChecklistsAddTasksHandler(client))
	tools.AddTool(server, registry, gate, tools.ChecklistsEditTool(), tools.NewChecklistsEditHandler(client))
	tools.AddTool(server, registry, gate, tools.BotsGetInfoTool(), tools.NewBotsGetInfoHandler(client))

	// Group administration.
	tools.AddTool(server, registry, gate, tools.GroupsBanTool(), tools.NewGroupsBanHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsInviteCheckTool(), tools.NewGroupsInviteCheckHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsJoinInviteTool(), tools.NewGroupsJoinInviteHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsUpgradeTool(), tools.NewGroupsUpgradeHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsSetForumTool(), tools.NewGroupsSetForumHandler(client))
	tools.AddTool(server, registry, gate, tools.GroupsAdminLogTool(), tools.NewGroupsAdminLogHandler(client))
	tools.AddTool(server, registry, gate, tools.ChatsDeletePhotoTool(), tools.NewChatsDeletePhotoHandler(client))
	tools.AddTool(server, registry, gate, tools.ChatsSetUsernameTool(), tools.NewChatsSetUsernameHandler(client))
	tools.AddTool(server, registry, gate, tools.TopicsDeleteTool(), tools.NewTopicsDeleteHandler(client))
}

// newHTTPHandler builds the HTTP handler chain for the MCP server with
// explicit cross-origin protection.
//
// The SDK applies no cross-origin protection when
// StreamableHTTPOptions.CrossOriginProtection is nil. Wrap the handler
// explicitly so a browser page on the same host cannot drive the HTTP
// transport via CSRF. DNS rebinding protection stays on by default in the SDK
// itself.
func newHTTPHandler(server *mcp.Server) http.Handler {
	handler := mcp.NewStreamableHTTPHandler(
		func(_ *http.Request) *mcp.Server {
			return server
		},
		streamableHTTPOptions(),
	)

	return http.NewCrossOriginProtection().Handler(withoutOAuth(handler))
}

// withoutOAuth answers OAuth requests with 404: the MCP handler's own 400 or
// 405 reads to a signing-in client as a broken server. /authorize and /token are
// where a client goes when it found no metadata. Not a ServeMux, which would
// redirect unclean paths that MCP clients are served on.
func withoutOAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/register" || path == "/authorize" || path == "/token" || strings.Contains(path, "/.well-known/") {
			http.Error(w, "mcp-tg does not use OAuth, so there is nothing to sign in to. "+
				"If your client shows the server as disconnected, reconnect it.", http.StatusNotFound)

			return
		}

		next.ServeHTTP(w, r)
	})
}

// streamableHTTPOptions makes the handler stateless: go-sdk serves protocol
// 2026-07-28 over HTTP in no other mode. Every request runs in a temporary
// session, so there is no Mcp-Session-Id, GET and DELETE answer 405, and
// nothing reaches a client outside a request of its own. A 2026-07-28 request
// is cancelled by closing it, hence PropagateRequestCancellation; an older
// revision cancels with a separate notification, which lands in another
// temporary session and is lost.
func streamableHTTPOptions() *mcp.StreamableHTTPOptions {
	return &mcp.StreamableHTTPOptions{Stateless: true, PropagateRequestCancellation: true}
}

func runHTTPServer(ctx context.Context, server *mcp.Server, addr string, logger *slog.Logger) error {
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           newHTTPHandler(server),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       httpIdleTimeout,
	}

	//nolint:gosec // G118: ctx is already cancelled when goroutine runs, must use fresh context for graceful shutdown.
	go func() {
		<-ctx.Done()

		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer shutdownCancel()

		shutdownErr := httpServer.Shutdown(shutdownCtx) //nolint:contextcheck // ctx is cancelled, need fresh context for graceful shutdown.
		if shutdownErr != nil {
			logger.Error("HTTP server shutdown failed", "error", shutdownErr)
		}
	}()

	listener, listenErr := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if listenErr != nil {
		return errors.Wrapf(listenErr, "HTTP port %s unavailable", addr)
	}

	logger.Info("HTTP server listening", "addr", addr)

	serveErr := httpServer.Serve(listener)
	if errors.Is(serveErr, http.ErrServerClosed) {
		return nil
	}

	return errors.Wrap(serveErr, "HTTP serve failed")
}
