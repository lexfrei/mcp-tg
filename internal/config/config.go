// Package config provides configuration loading from environment variables.
package config

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cockroachdb/errors"
)

const (
	maxPort    = 65535
	defaultDir = ".mcp-tg"
)

// defaultAppID and defaultAppHash are the built-in Telegram application
// credentials, injected at build time via -ldflags. They are low-sensitivity
// app-level identifiers (not per-user secrets); an explicit TELEGRAM_APP_ID /
// TELEGRAM_APP_HASH env var overrides them. Empty in a plain `go build`, and the
// public release leaves them empty too (so TELEGRAM_APP_ID/HASH stay required) —
// this is a hook for downstream or private builds that want to bake in their own
// registration rather than ship the maintainer's.
//
//nolint:gochecknoglobals // ldflags -X injection targets must be package-level string vars.
var (
	defaultAppID   string
	defaultAppHash string
)

// ErrAppIDRequired is returned when TELEGRAM_APP_ID is not set.
var ErrAppIDRequired = errors.New("TELEGRAM_APP_ID is required")

// ErrAppHashRequired is returned when TELEGRAM_APP_HASH is not set.
var ErrAppHashRequired = errors.New("TELEGRAM_APP_HASH is required")

// ErrInvalidAppID is returned when TELEGRAM_APP_ID is not a valid positive integer.
var ErrInvalidAppID = errors.New("TELEGRAM_APP_ID must be a positive integer")

// ErrInvalidHTTPPort is returned when MCP_HTTP_PORT is not a valid port number.
var ErrInvalidHTTPPort = errors.New("MCP_HTTP_PORT must be a valid port number (1-65535)")

// ErrInvalidHTTPOnly is returned when MCP_HTTP_ONLY is not a valid boolean.
var ErrInvalidHTTPOnly = errors.New("MCP_HTTP_ONLY must be a boolean (1/0/true/false)")

// ErrHTTPOnlyRequiresPort is returned when HTTP-only mode is requested without
// an HTTP port. Headless mode has no stdio transport, so HTTP is the only way
// clients can reach the server — without a port it would serve nothing.
var ErrHTTPOnlyRequiresPort = errors.New("MCP_HTTP_ONLY requires MCP_HTTP_PORT to be set")

// ErrInvalidInsecureStorage is returned when TELEGRAM_SESSION_INSECURE is not a valid boolean.
var ErrInvalidInsecureStorage = errors.New("TELEGRAM_SESSION_INSECURE must be a boolean (1/0/true/false)")

// ErrFileRootNotAbsolute is returned when a TELEGRAM_FILE_ROOTS entry is not an
// absolute path. A daemon's working directory is an accident of how it was
// launched (launchd starts at /), so a relative allowlist entry would silently
// mean something other than what the operator wrote.
var ErrFileRootNotAbsolute = errors.New("every TELEGRAM_FILE_ROOTS entry must be an absolute path")

// ErrFileRootsEmpty is returned when TELEGRAM_FILE_ROOTS is set but parses to
// no directories: an empty value, or unexpanded shell templating leaving only
// separators. The operator asked for a boundary; silently running without
// one would fail open.
var ErrFileRootsEmpty = errors.New("TELEGRAM_FILE_ROOTS is set but contains no directories")

// Config holds the application configuration loaded from environment variables.
type Config struct {
	AppID       int
	AppHash     string
	Phone       string
	Password    string
	SessionFile string
	AuthCode    string
	DownloadDir string
	HTTPPort    string
	HTTPHost    string
	HTTPOnly    bool

	// InsecureStorage, when true, keeps the session in a plaintext file instead
	// of the OS keychain. It must be requested explicitly (env or --insecure-storage).
	InsecureStorage bool

	// FileRoots is the directory allowlist for tools that read or write local
	// files. Empty means no restriction.
	FileRoots []string

	// Access limits which peers and tools the server exposes.
	Access Access

	// Proxy, when non-nil, carries every connection to Telegram.
	Proxy *Proxy
}

// Load reads the full configuration from environment variables, including the
// HTTP transport settings the server needs.
func Load() (*Config, error) {
	cfg, err := loadCore()
	if err != nil {
		return nil, err
	}

	httpPort, err := loadHTTPPort()
	if err != nil {
		return nil, err
	}

	httpOnly, err := loadHTTPOnly()
	if err != nil {
		return nil, err
	}

	if httpOnly && httpPort == "" {
		return nil, ErrHTTPOnlyRequiresPort
	}

	fileRoots, err := loadFileRoots()
	if err != nil {
		return nil, err
	}

	access, err := loadAccess()
	if err != nil {
		return nil, err
	}

	cfg.Access = access

	cfg.HTTPPort = httpPort
	cfg.HTTPHost = loadHTTPHost()
	cfg.HTTPOnly = httpOnly
	cfg.FileRoots = fileRoots

	return cfg, nil
}

// loadFileRoots parses TELEGRAM_FILE_ROOTS as an os.PathListSeparator-joined
// list of absolute directories (the PATH convention: ':' on Unix, ';' on
// Windows). Only an unset variable means no restriction. Empty entries are
// dropped; a relative entry is an error, not a guess — see
// ErrFileRootNotAbsolute.
func loadFileRoots() ([]string, error) {
	raw, set := os.LookupEnv("TELEGRAM_FILE_ROOTS")
	if !set {
		return nil, nil
	}

	var roots []string

	for _, entry := range filepath.SplitList(raw) {
		// Leading only: a directory name can end with a blank.
		entry = strings.TrimLeft(entry, " \t")
		if entry == "" {
			continue
		}

		if !filepath.IsAbs(entry) {
			return nil, errors.Wrapf(ErrFileRootNotAbsolute, "entry %q", entry)
		}

		roots = append(roots, filepath.Clean(entry))
	}

	if len(roots) == 0 {
		return nil, ErrFileRootsEmpty
	}

	return roots, nil
}

// LoadForLogin reads only what `mcp-tg login` needs — Telegram credentials and
// session storage. It deliberately skips the HTTP transport settings so that
// running login in a server or daemon environment (which may carry
// MCP_HTTP_ONLY / MCP_HTTP_PORT, possibly invalid or without the other) cannot
// fail the login for a reason that has nothing to do with logging in.
func LoadForLogin() (*Config, error) {
	return loadCore()
}

// loadCore loads the Telegram credential and session-storage fields shared by
// every entry point, leaving the HTTP transport fields at their zero values.
func loadCore() (*Config, error) {
	appID, err := loadAppID()
	if err != nil {
		return nil, err
	}

	appHash, err := loadAppHash()
	if err != nil {
		return nil, err
	}

	insecureStorage, err := loadInsecureStorage()
	if err != nil {
		return nil, err
	}

	proxy, err := loadProxy()
	if err != nil {
		return nil, err
	}

	return &Config{
		AppID:           appID,
		AppHash:         appHash,
		Phone:           os.Getenv("TELEGRAM_PHONE"),
		Password:        os.Getenv("TELEGRAM_PASSWORD"),
		SessionFile:     loadSessionFile(),
		AuthCode:        os.Getenv("TELEGRAM_AUTH_CODE"),
		DownloadDir:     loadDownloadDir(),
		InsecureStorage: insecureStorage,
		Proxy:           proxy,
	}, nil
}

// HasPassword returns true if a 2FA password is configured.
func (cfg *Config) HasPassword() bool {
	return cfg.Password != ""
}

// HTTPEnabled returns true if HTTP transport should be enabled.
func (cfg *Config) HTTPEnabled() bool {
	return cfg.HTTPPort != ""
}

// HTTPAddr returns the full host:port address for the HTTP server.
func (cfg *Config) HTTPAddr() string {
	return net.JoinHostPort(cfg.HTTPHost, cfg.HTTPPort)
}

func loadAppID() (int, error) {
	raw := os.Getenv("TELEGRAM_APP_ID")
	if raw == "" {
		raw = defaultAppID
	}

	if raw == "" {
		return 0, ErrAppIDRequired
	}

	appID, err := strconv.Atoi(raw)
	if err != nil || appID < 1 {
		return 0, ErrInvalidAppID
	}

	return appID, nil
}

func loadAppHash() (string, error) {
	appHash := os.Getenv("TELEGRAM_APP_HASH")
	if appHash == "" {
		appHash = defaultAppHash
	}

	if appHash == "" {
		return "", ErrAppHashRequired
	}

	return appHash, nil
}

func loadInsecureStorage() (bool, error) {
	raw := os.Getenv("TELEGRAM_SESSION_INSECURE")
	if raw == "" {
		return false, nil
	}

	insecure, err := strconv.ParseBool(raw)
	if err != nil {
		return false, ErrInvalidInsecureStorage
	}

	return insecure, nil
}

func loadSessionFile() string {
	sessionFile := os.Getenv("TELEGRAM_SESSION_FILE")
	if sessionFile != "" {
		return sessionFile
	}

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), defaultDir, "session.json")
	}

	return filepath.Join(home, defaultDir, "session.json")
}

func loadDownloadDir() string {
	dir := os.Getenv("TELEGRAM_DOWNLOAD_DIR")
	if dir != "" {
		return dir
	}

	return filepath.Join(os.TempDir(), "mcp-tg", "downloads")
}

func loadHTTPPort() (string, error) {
	httpPort := os.Getenv("MCP_HTTP_PORT")
	if httpPort == "" {
		return "", nil
	}

	port, err := strconv.Atoi(httpPort)
	if err != nil || port < 1 || port > maxPort {
		return "", ErrInvalidHTTPPort
	}

	return httpPort, nil
}

func loadHTTPOnly() (bool, error) {
	raw := os.Getenv("MCP_HTTP_ONLY")
	if raw == "" {
		return false, nil
	}

	httpOnly, err := strconv.ParseBool(raw)
	if err != nil {
		return false, ErrInvalidHTTPOnly
	}

	return httpOnly, nil
}

func loadHTTPHost() string {
	host := os.Getenv("MCP_HTTP_HOST")
	if host != "" {
		return host
	}

	return "127.0.0.1"
}
