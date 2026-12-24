package config_test

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"net"
	"strings"
	"testing"

	"github.com/cockroachdb/errors"

	"github.com/lexfrei/mcp-tg/v2/internal/config"
)

func loadWithProxy(t *testing.T, value string) (*config.Config, error) {
	t.Helper()

	t.Setenv("TELEGRAM_APP_ID", "12345")
	t.Setenv("TELEGRAM_APP_HASH", "test")
	t.Setenv("TELEGRAM_PROXY", value)

	cfg, err := config.Load()
	if err != nil {
		return nil, errors.Wrap(err, "loading config")
	}

	return cfg, nil
}

func TestLoad_NoProxyByDefault(t *testing.T) {
	cfg, err := loadWithProxy(t, "")
	if err != nil || cfg.Proxy != nil {
		t.Fatalf("cfg.Proxy = %+v, err = %v; want no proxy", cfg.Proxy, err)
	}
}

func TestLoad_SOCKS5Proxy(t *testing.T) {
	cfg, err := loadWithProxy(t, "socks5://alice:s3cret@127.0.0.1:1080")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	proxy := cfg.Proxy
	if proxy.Kind != config.ProxySOCKS5 || proxy.Addr != "127.0.0.1:1080" || proxy.User != "alice" || proxy.Password != "s3cret" {
		t.Errorf("proxy = %+v", proxy)
	}
}

// A trailing "/" is harmless, and a percent-encoded "/" in the password is how
// such a password is spelled.
func TestLoad_SOCKS5ProxyEncodedPassword(t *testing.T) {
	cfg, err := loadWithProxy(t, "socks5://alice:12%2F34@127.0.0.1:1080/")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.Proxy.Addr != "127.0.0.1:1080" || cfg.Proxy.User != "alice" || cfg.Proxy.Password != "12/34" {
		t.Errorf("proxy = %+v", cfg.Proxy)
	}
}

// Real-length secrets: a "dd" secured one (tag + 16 bytes) and an "ee"
// fake-TLS one (tag + 16 bytes + the cloak host).
var (
	securedSecret = append([]byte{0xdd}, bytes.Repeat([]byte{0x11}, 16)...)
	fakeTLSSecret = append(append([]byte{0xee}, bytes.Repeat([]byte{0x22}, 16)...), "example.com"...)
)

// Both share-link spellings Telegram hands out, with a hex secret and a
// base64 fake-TLS one.
func TestLoad_MTProxyLinks(t *testing.T) {
	cases := map[string][]byte{
		"tg://proxy?server=proxy.example.org&port=443&secret=" + hex.EncodeToString(securedSecret): securedSecret,
		"https://t.me/proxy?server=proxy.example.org&port=443&secret=" +
			base64.RawURLEncoding.EncodeToString(fakeTLSSecret): fakeTLSSecret,
	}

	for link, secret := range cases {
		cfg, err := loadWithProxy(t, link)
		if err != nil {
			t.Errorf("%s: unexpected error: %v", link, err)

			continue
		}

		if cfg.Proxy.Kind != config.ProxyMTProxy || cfg.Proxy.Addr != "proxy.example.org:443" ||
			!bytes.Equal(cfg.Proxy.Secret, secret) {
			t.Errorf("%s: proxy = %+v", link, cfg.Proxy)
		}
	}
}

// LoadForLogin must see the proxy as well: on a network that needs one, the
// login could not reach Telegram to send the code otherwise.
func TestLoadForLogin_ReadsTheProxy(t *testing.T) {
	t.Setenv("TELEGRAM_APP_ID", "12345")
	t.Setenv("TELEGRAM_APP_HASH", "test")
	t.Setenv("TELEGRAM_PROXY", "socks5://127.0.0.1:1080")

	cfg, err := config.LoadForLogin()
	if err != nil || cfg.Proxy == nil {
		t.Fatalf("cfg.Proxy = %+v, err = %v", cfg.Proxy, err)
	}
}

func TestLoad_InvalidProxyFails(t *testing.T) {
	for _, value := range []string{
		"http://127.0.0.1:8080",
		"socks5://127.0.0.1",
		"tg://proxy?server=x&port=443",
		"tg://proxy?server=x&port=443&secret=!!!",
		"socks5://127.0.0.1:0",
		"socks5://127.0.0.1:99999",
		"tg://proxy?server=x&port=abc&secret=" + hex.EncodeToString(securedSecret),
		"tg://proxy?server=x&port=65536&secret=" + hex.EncodeToString(securedSecret),
		"t.me/proxy?server=x&port=443&secret=" + hex.EncodeToString(securedSecret),
		// A "/" in a digit-only password ends the authority early: the user
		// and password would become the proxy address.
		"socks5://alice:12345/x@host:1080",
		"socks5://host:1080/path",
		"socks5://host:1080?x=1",
		// A bare "?" leaves RawQuery empty and sets only ForceQuery.
		"socks5://host:1080?",
		"socks5://host:1080#x",
		// A password without a user would be dropped at dial time.
		"socks5://:pw@host:1080",
	} {
		_, err := loadWithProxy(t, value)
		if !errors.Is(err, config.ErrInvalidProxy) {
			t.Errorf("%q: err = %v, want ErrInvalidProxy", value, err)
		}
	}
}

// A value that fails to parse must not put its credentials into the error:
// main logs the error, and the service managers keep that log.
func TestLoad_InvalidProxyKeepsSecretsOutOfTheError(t *testing.T) {
	cases := []struct {
		value  string
		secret string
	}{
		// url.Parse quotes the whole raw input, userinfo included.
		{"socks5://alice:hunter2@host:10x80", "hunter2"},
		{"socks5://alice:hunter2%zz@host:1080", "hunter2"},
		{"socks5://alice:hunter2%zz@host:1080", "%zz"},
		// A "/", "?" or "#" in the password ends the authority early, and the
		// parser's own reason then quotes the password as a port.
		{"socks5://alice:hunter2/x@host:1080", "hunter2"},
		{"socks5://alice:hunter2#x@host:1080", "hunter2"},
		{"socks5://alice:hunter2?x@host:1080", "hunter2"},
		// A secret too short for MTProxy: gotd quotes it in its own error.
		{"tg://proxy?server=x&port=443&secret=ab12", "ab12"},
		{"tg://proxy?server=x&port=443&secret=ab12", string([]byte{0xab, 0x12})},
		{"tg://proxy?server=x&port=443&secret=ab12", `\xab\x12`},
		// A fake-TLS-length secret with a tag gotd does not know.
		{"tg://proxy?server=x&port=443&secret=ff" + strings.Repeat("33", 16) + "41", "333333"},
	}

	for _, tc := range cases {
		_, err := loadWithProxy(t, tc.value)
		if !errors.Is(err, config.ErrInvalidProxy) {
			t.Errorf("%q: err = %v, want ErrInvalidProxy", tc.value, err)

			continue
		}

		if strings.Contains(err.Error(), tc.secret) {
			t.Errorf("%q: the error carries the secret %q: %v", tc.value, tc.secret, err)
		}
	}
}

// The hint must name only the spellings that load.
func TestErrInvalidProxy_NamesOnlyWorkingSpellings(t *testing.T) {
	text := config.ErrInvalidProxy.Error()
	if strings.Contains(strings.ReplaceAll(text, "https://t.me/proxy", ""), "t.me/proxy") {
		t.Errorf("hint names a scheme-less t.me/proxy link, which does not load: %s", text)
	}
}

// net.JoinHostPort brackets an IPv6 host itself, so a server spelled the way a
// URL spells it would get a second pair and an address no dialer can split.
func TestLoad_MTProxyServerSpellings(t *testing.T) {
	secret := "&port=443&secret=" + hex.EncodeToString(securedSecret)

	cases := []struct {
		server string
		addr   string
	}{
		{"2001:db8::1", "[2001:db8::1]:443"},
		{"[2001:db8::1]", "[2001:db8::1]:443"},
		{"[fe80::1%25eth0]", "[fe80::1%eth0]:443"},
		{"192.0.2.1", "192.0.2.1:443"},
		{"proxy.example.org", "proxy.example.org:443"},
	}

	for _, tc := range cases {
		cfg, err := loadWithProxy(t, "tg://proxy?server="+tc.server+secret)
		if err != nil {
			t.Errorf("%s: unexpected error: %v", tc.server, err)

			continue
		}

		if cfg.Proxy.Addr != tc.addr {
			t.Errorf("%s: Addr = %q, want %q", tc.server, cfg.Proxy.Addr, tc.addr)
		}

		_, port, err := net.SplitHostPort(cfg.Proxy.Addr)
		if err != nil || port != "443" {
			t.Errorf("%s: Addr %q does not split: port %q, err %v", tc.server, cfg.Proxy.Addr, port, err)
		}
	}
}

// Each of these parses, but leaves an address that does not reach the proxy.
func TestLoad_UndialableProxyHostFails(t *testing.T) {
	secret := "&port=443&secret=" + hex.EncodeToString(securedSecret)

	for _, value := range []string{
		"tg://proxy?server=[2001:db8::1" + secret,
		"tg://proxy?server=2001:db8::1]" + secret,
		"tg://proxy?server=[[2001:db8::1]]" + secret,
		"tg://proxy?server=[]" + secret,
		"tg://proxy?server=proxy:example" + secret,
		"tg://proxy?server=proxy]example" + secret,
		"tg://proxy?server=my host" + secret,
		"tg://proxy?server=proxy.example.org%0A" + secret,
		"tg://proxy?server=proxy%C2%A0example" + secret,
		"tg://proxy?server=proxy%00example" + secret,
		"tg://proxy?server=a%2Fb" + secret,
		"tg://proxy?server=user@host" + secret,
		"tg://proxy?server=host%3Fx" + secret,
		"tg://proxy?server=host%23x" + secret,
		// A URL needs the brackets: unbracketed, the last group reads as the port.
		"socks5://2001:db8::1:1080",
		"socks5://::1:1080",
		"socks5://host]:1080",
	} {
		_, err := loadWithProxy(t, value)
		if !errors.Is(err, config.ErrInvalidProxy) {
			t.Errorf("%q: err = %v, want ErrInvalidProxy", value, err)
		}
	}
}

func TestLoad_SOCKS5BracketedIPv6(t *testing.T) {
	cfg, err := loadWithProxy(t, "socks5://[2001:db8::1]:1080")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if cfg.Proxy.Addr != "[2001:db8::1]:1080" {
		t.Errorf("Addr = %q, want [2001:db8::1]:1080", cfg.Proxy.Addr)
	}
}
