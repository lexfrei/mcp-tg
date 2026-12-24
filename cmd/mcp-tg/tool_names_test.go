package main

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cockroachdb/errors"

	"github.com/lexfrei/mcp-tg/v2/internal/config"
	"github.com/lexfrei/mcp-tg/v2/internal/tools"
)

const toolNamesHelper = "TEST_TOOL_NAMES_HELPER"

// A tool list is checked before Telegram is dialled, in both transports,
// so a typo is reported even when Telegram is unreachable. The process is
// pointed at a SOCKS5 "proxy" that only records whether it was reached; the
// valid list shows that reaching it is what a start past the check does.
func TestToolNames_CheckedBeforeTelegramIsDialled(t *testing.T) {
	if os.Getenv(toolNamesHelper) == "1" {
		main()

		return
	}

	transports := []struct {
		name string
		env  []string
	}{
		{name: "stdio", env: []string{"MCP_HTTP_ONLY=", "MCP_HTTP_PORT="}},
		{name: "headless", env: []string{"MCP_HTTP_ONLY=true", "MCP_HTTP_PORT=65535"}},
	}

	for _, transport := range transports {
		t.Run(transport.name+"/unknown name", func(t *testing.T) {
			out, dialled, code := startUntilDialled(t, "tg_messages_lst", transport.env)
			if dialled {
				t.Fatalf("Telegram was dialled before the tool list was rejected:\n%s", out)
			}

			if code != 1 {
				t.Fatalf("exit code = %d, want 1:\n%s", code, out)
			}

			want := ErrUnknownTool.Error() + ": tg_messages_lst"
			if !strings.Contains(string(out), want) {
				t.Errorf("output does not carry %q:\n%s", want, out)
			}
		})

		t.Run(transport.name+"/valid name", func(t *testing.T) {
			out, dialled, _ := startUntilDialled(t, "tg_messages_list", transport.env)
			if !dialled {
				t.Errorf("a valid tool list never reached Telegram:\n%s", out)
			}
		})
	}
}

// startUntilDialled runs the binary with toolList as TELEGRAM_TOOLS and
// kills it as soon as it dials Telegram.
func startUntilDialled(t *testing.T, toolList string, transportEnv []string) ([]byte, bool, int) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()

	dialled := make(chan struct{})

	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr == nil {
			conn.Close()
			close(dialled)
			cancel()
		}
	}()

	// Removed, not blanked: an empty deny list fails configuration loading.
	inherited := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "TELEGRAM_DISABLED_TOOLS=")
	})

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestToolNames_CheckedBeforeTelegramIsDialled$")
	cmd.Env = append(inherited,
		toolNamesHelper+"=1",
		"TELEGRAM_APP_ID=1",
		"TELEGRAM_APP_HASH=0123456789abcdef",
		"TELEGRAM_SESSION_INSECURE=true",
		"TELEGRAM_SESSION_FILE="+filepath.Join(t.TempDir(), "session.json"),
		"TELEGRAM_PROXY=socks5://"+listener.Addr().String(),
		"TELEGRAM_TOOLS="+toolList,
		"TELEGRAM_PHONE=",
		"TELEGRAM_AUTH_CODE=",
		"TELEGRAM_PASSWORD=",
	)
	cmd.Env = append(cmd.Env, transportEnv...)

	out, runErr := cmd.CombinedOutput()

	code := 0

	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		code = exitErr.ExitCode()
	}

	select {
	case <-dialled:
		return out, true, code
	default:
	}

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("the binary neither exited nor dialled Telegram:\n%s", out)
	}

	return out, false, code
}

// The names checked before the connection must be exactly the tools a real
// server registers: a missing one would refuse a valid list, an extra one
// would accept a name that is no tool.
func TestOfferedTools_AreTheRegisteredOnes(t *testing.T) {
	listed := listToolsUnder(t, &config.Access{})

	names := make([]string, 0, len(listed))
	for _, tool := range listed {
		names = append(names, tool.Name)
	}

	slices.Sort(names)

	if got := offeredTools(tools.ToolPolicy{}).Offered(); !slices.Equal(got, names) {
		t.Errorf("checked names = %q,\nregistered = %q", got, names)
	}
}
