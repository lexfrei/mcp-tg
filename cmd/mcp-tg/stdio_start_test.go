package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	tgclient "github.com/lexfrei/mcp-tg/v2/internal/telegram"
)

const stdioStartHelper = "TEST_STDIO_START_HELPER"

// A stdio client is answered while Telegram cannot be reached, and the server
// still ends when the client quits or the process is told to stop.
func TestStdioStart_ServesWhileTelegramIsUnreachable(t *testing.T) {
	if os.Getenv(stdioStartHelper) == "1" {
		main()

		return
	}

	endings := map[string]func(server *stdioServer) error{
		"client quits":    func(server *stdioServer) error { return server.stdin.Close() },
		"process stopped": func(server *stdioServer) error { return server.cmd.Process.Signal(syscall.SIGTERM) },
	}

	for name, end := range endings {
		t.Run(name, func(t *testing.T) {
			server := startStdioWithoutTelegram(t)

			err := end(server)
			if err != nil {
				t.Fatalf("end: %v", err)
			}

			err = server.cmd.Wait()
			if err != nil {
				t.Errorf("the server must end cleanly, got %v", err)
			}
		})
	}
}

// Each request reaches Telegram by its own way: a tool call through the login
// gate, a resource read through the auth guard, and a completion through
// neither, which leaves it to the guard on the API client. A completion answers
// any failure with an empty list.
func TestStdioStart_AnswersRequestsThatNeedTelegram(t *testing.T) {
	server := startStdioWithoutTelegram(t)
	server.send(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	server.send(t, `{"jsonrpc":"2.0","id":"tool","method":"tools/call","params":{"name":"tg_dialogs_list","arguments":{}}}`)
	server.send(t, `{"jsonrpc":"2.0","id":"resource","method":"resources/read","params":{"uri":"tg://dialogs"}}`)
	server.send(t, `{"jsonrpc":"2.0","id":"completion","method":"completion/complete","params":{`+
		`"ref":{"type":"ref/resource","uri":"tg://chat/{peer}"},"argument":{"name":"peer","value":"a"}}}`)

	want := map[string]string{
		`"id":"tool"`:       tgclient.ErrNotConnected.Error(),
		`"id":"resource"`:   tgclient.ErrNotConnected.Error(),
		`"id":"completion"`: `"values":[]`,
	}

	for range len(want) {
		answer := server.read(t)

		for id, text := range want {
			if !strings.Contains(answer, id) {
				continue
			}

			if !strings.Contains(answer, text) {
				t.Errorf("want %s in %s", text, answer)
			}

			delete(want, id)
		}
	}

	if len(want) != 0 {
		t.Errorf("requests left without an answer: %v", want)
	}
}

type stdioServer struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
}

func (server *stdioServer) send(t *testing.T, message string) {
	t.Helper()

	_, err := io.WriteString(server.stdin, message+"\n")
	if err != nil {
		t.Fatalf("send %s: %v", message, err)
	}
}

func (server *stdioServer) read(t *testing.T) string {
	t.Helper()

	answer, err := server.stdout.ReadString('\n')
	if err != nil {
		t.Fatalf("no answer: %q, %v", answer, err)
	}

	return answer
}

// startStdioWithoutTelegram starts the server as a subprocess and returns once
// it has answered initialize. Telegram is a SOCKS5 "proxy" that accepts
// connections and never answers.
func startStdioWithoutTelegram(t *testing.T) *stdioServer {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	cmd := stdioServerBehindASilentProxy(ctx, t)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin: %v", err)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout: %v", err)
	}

	err = cmd.Start()
	if err != nil {
		t.Fatalf("start: %v", err)
	}

	server := &stdioServer{cmd: cmd, stdin: stdin, stdout: bufio.NewReader(stdout)}

	server.send(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+
		legacyProtocol+`","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`)

	if answer := server.read(t); !strings.Contains(answer, `"serverInfo"`) {
		t.Fatalf("initialize was not answered: %s", answer)
	}

	return server
}

func stdioServerBehindASilentProxy(ctx context.Context, t *testing.T) *exec.Cmd {
	t.Helper()

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	t.Cleanup(func() { _ = listener.Close() })

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStdioStart_ServesWhileTelegramIsUnreachable$")
	cmd.Env = append(cleanEnviron(),
		stdioStartHelper+"=1",
		"TELEGRAM_APP_ID=1",
		"TELEGRAM_APP_HASH=0123456789abcdef",
		"TELEGRAM_SESSION_INSECURE=true",
		"TELEGRAM_SESSION_FILE="+filepath.Join(t.TempDir(), "session.json"),
		"TELEGRAM_PROXY=socks5://"+listener.Addr().String(),
		"MCP_HTTP_ONLY=",
		"MCP_HTTP_PORT=",
	)

	return cmd
}
