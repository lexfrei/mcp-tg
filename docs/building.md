# Building and Transports

## Requirements

- Go 1.27.5+
- Telegram API credentials from [my.telegram.org](https://my.telegram.org)

## Building

```bash
go build ./cmd/mcp-tg
```

```bash
docker build --file Containerfile --tag mcp-tg .
```

Tests and linter:

```bash
go test -race ./...
golangci-lint run
```

CI runs the golangci-lint version pinned in `.tool-versions`. Use the same one locally: `.golangci.yml` turns on every linter it does not disable by name, so another release can report findings CI does not, or miss ones it does.

## Transport modes

The server speaks MCP over stdio, Streamable HTTP, or both. Which one it runs is decided by `MCP_HTTP_PORT` and `MCP_HTTP_ONLY` (see [Configuration](getting-started/configuration.md)).

The HTTP transport has no OAuth: there is nothing to sign in to from an MCP client. Sign-in attempts (`/register`, `/authorize`, `/token` and any path containing `/.well-known/`) get `404 Not Found`. If a client shows the server as disconnected, reconnect it instead of authenticating.

### stdio (default)

stdio is the primary transport: one server process per MCP client, spawned by the client itself. The login prompts through that stdio session, so this is the mode that can log in interactively. Setting `MCP_HTTP_PORT` additionally opens an HTTP transport alongside stdio.

**Multiple sessions:** by default each Claude Code (or other MCP) client starts its own stdio process — that is how the stdio transport works. This is fine for one or two clients, but every process opens its own MTProto connection on the same auth key and shares the one stored session. Running many at once (5+) wastes connections and risks Telegram flagging the auth key. To share one process across many clients, run the headless HTTP-only daemon described below.

### Shared daemon (HTTP-only)

To serve many MCP clients from a single process and a single Telegram connection, run the server as a headless HTTP-only daemon. Set `MCP_HTTP_ONLY=true` together with `MCP_HTTP_PORT`. In this mode the server skips the stdio transport entirely and listens only on HTTP, multiplexing every connecting client onto the same Telegram session — one MTProto connection and one writer of the stored session regardless of how many clients attach.

Because all clients share that one MTProto connection, they also share its throughput: requests serialize through a single connection, and a FLOOD_WAIT triggered by one client's burst pauses the auto-retry for everyone until the server-specified delay elapses (up to 30 seconds; a longer delay is handed back to the caller). A good trade for many lightly-used clients, less so for a few high-volume ones.

A headless daemon does not prompt: with many clients attached there is no one client to ask. Run `mcp-tg login` once, then start the daemon; it reuses the stored session. Environment credentials still work — a daemon given the phone, code and password logs in by itself at startup, unless Telegram moved the account to email login, which only `mcp-tg login` can finish (see [Logging in](getting-started/authentication.md#logging-in)). Failing both, it exits with a message telling you to run `mcp-tg login`; it does not hang or silently fall back to plaintext. A phone without a code counts as failing: the daemon exits before Telegram sends a code, because it could not enter one, and a service manager restarting it would send the account a new code on every start.

```bash
export TELEGRAM_APP_ID=12345
export TELEGRAM_APP_HASH=your_app_hash
export MCP_HTTP_PORT=8787
export MCP_HTTP_ONLY=true
./mcp-tg
```

Point each client at the running daemon over HTTP instead of spawning its own process:

```bash
claude mcp add --transport http mcp-tg http://127.0.0.1:8787 --scope user
```

The HTTP transport is stateless: every request stands alone, there is no `Mcp-Session-Id` and nothing to time out, and `GET` and `DELETE` answer `405`. This is what lets a client use protocol revision `2026-07-28` over HTTP. A client on an older revision still works request by request, with three things missing over HTTP. Nothing reaches it outside a request of its own, so [resource subscriptions](guides/resources.md#subscriptions) deliver no updates. Cancelling a tool call does not stop it: the call runs to its end, and a send or an upload it started still goes out. And the server cannot prompt it for the login, so log in with `mcp-tg login` first (see [Logging in](getting-started/authentication.md#logging-in)). A `2026-07-28` client has none of these limits, and stdio is unaffected on every revision.
