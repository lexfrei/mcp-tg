# Authentication

The server logs in on the first tool call that needs an account. Each credential comes from its environment variable when you set one, and is asked for in your MCP client when you did not.

**First run:**

1. Set `TELEGRAM_APP_ID` and `TELEGRAM_APP_HASH` (always required)
2. Call any Telegram tool. Set `TELEGRAM_PHONE` beforehand, or answer the prompt
3. Telegram sends a code to your device. If it sends the code to your login email instead, or asks you to set up a login email first, the prompt says so
4. Set `TELEGRAM_AUTH_CODE` beforehand, or answer the prompt
5. If 2FA is enabled, set `TELEGRAM_PASSWORD` beforehand, or answer the prompt
6. The session is saved to the OS keychain (or a file with insecure storage — see below)

**Subsequent runs:** the stored session is loaded automatically, no login needed. The server checks it as soon as it starts, so nothing is asked and no client has to be connected.

**When Telegram is unreachable:** a stdio server still answers its client and lists its tools. A call that needs Telegram waits up to 10 seconds for the first connection and then fails with `not connected to telegram yet`. The server keeps trying to connect, so check the network and `TELEGRAM_PROXY`, then repeat the call; there is no need to restart it.

A one-time code is worth setting only when you can start the server within its lifetime. Each of `TELEGRAM_PHONE`, `TELEGRAM_AUTH_CODE` and `TELEGRAM_PASSWORD` is tried once, and a rejected value falls through to the prompt rather than being retried — so after three wrong codes you are asked for the phone again, even when the environment holds one. The headless daemon uses none of the three: it needs a session saved by `mcp-tg login`.

How the prompt reaches you depends on your client's MCP protocol revision, and the server picks the way that revision allows. Before `2026-07-28` it asks mid-call, the way it always has. From `2026-07-28` the call returns asking for one value, your client supplies it and repeats the call, until the login is done. Either way you answer in the client and the tool then runs. The one exception is a client on a revision before `2026-07-28` connected over HTTP: the HTTP transport is stateless and has no way to ask it mid-call, so the tool call fails with a message telling you to run `mcp-tg login`.

## Logging in

The recommended way to create or refresh the session is the `login` subcommand. It runs an interactive terminal login: the phone, the code, and the 2FA password are read straight from the TTY and never touch MCP, elicitation, a tool call, or any transcript. It writes the session (to the keychain by default) and exits; a server started after it reuses it.

Telegram can also move an account to email login: it sends the login code to the account's login email, or first asks for a login email to be set up. Both `mcp-tg login` and the prompts in the client handle that. When Telegram asks for a login email, you are asked for the address, then for the code Telegram mailed to it, and then for the login code, which may go to the same address; when the code goes to the login email, you are asked for that code, and the prompt names the masked address it went to. If you mistyped the address, the server's own prompt for the setup code also takes the right one instead of the code; `mcp-tg login` does not. No environment variable answers the email prompts, and `TELEGRAM_AUTH_CODE` is not tried as an emailed code. The email steps follow Telegram's documentation and have not been checked with an account in that state.

`mcp-tg login --qr` signs in by a QR code instead of the phone and code. No login code is sent, which helps when one does not arrive. The terminal shows the code; scan it in a Telegram app already logged in to the account, under Settings > Devices > Link Desktop Device. An expired code is replaced by a new one until one is scanned. A 2FA password is then read from the terminal without echo, and the session is stored where the phone login stores it, the file under `--insecure-storage` included. The code is drawn for a dark terminal background.

Stop every mcp-tg process that uses the session before you run `mcp-tg login`, and start them again afterwards. A stdio server exits when its MCP client quits, unless `MCP_HTTP_PORT` keeps it running; stop a daemon through its service, or its service manager starts it again. A running server keeps the key it connected with: it does not pick up the new session, and the next time it reconnects it saves its own key over it.

Native binary:

```bash
export TELEGRAM_APP_ID=12345
export TELEGRAM_APP_HASH=your_app_hash
./mcp-tg login
```

Container — note `-it` (an interactive TTY, unlike the `-i` used to run the server). The image defaults to the file backend (a container has no keychain), so the session lands in the mounted volume:

```bash
docker run --pull always --rm -it \
  -e TELEGRAM_APP_ID=12345 \
  -e TELEGRAM_APP_HASH=your_app_hash \
  -v ~/.mcp-tg:/home/nobody/.mcp-tg \
  ghcr.io/lexfrei/mcp-tg:latest login
```

The login code is delivered by Telegram at runtime, so login is inherently interactive: it needs a real terminal and refuses to run on piped stdin (`docker run` without `-t`). A stdio server prompts through its connected client, so it needs none of this. `mcp-tg login` is for the headless HTTP daemon, which prompts nobody, and for keeping the credentials out of the client.

## Session storage

By default the session is stored in the **OS keychain** — macOS Keychain, Linux/\*BSD Secret Service, or Windows Credential Manager — via [github.com/lexfrei/keychain](https://github.com/lexfrei/keychain). No plaintext session file is written. The session is a bearer credential (full account access, already past 2FA), so keeping it out of a loose file protects it from backups, cloud sync, and disk theft. In keychain mode `TELEGRAM_SESSION_FILE` is only the keychain **account key** (its value still distinguishes multiple sessions), not a file that gets created. Because it is the lookup key, `mcp-tg login` and the server must resolve the same value — pin `TELEGRAM_SESSION_FILE` explicitly if their environments might otherwise differ, so both address the same keychain item.

One macOS deployment caveat: a `launchd` **LaunchDaemon** runs in the system security context and reads the *System* keychain, not the *login* keychain that `mcp-tg login` (run as you) writes to — so a system daemon will not find the session no matter how the account key is set. Run the daemon as a **LaunchAgent** (user context, the same login keychain), or use `TELEGRAM_SESSION_INSECURE=true` with a file.

On macOS the item is written through `security(1)` into the stable `apple-tool` access partition, so an unsigned, frequently rebuilt binary — and the headless daemon — keep reading what `mcp-tg login` wrote, with no prompt. Any process of the same user can read it (the same trade `go-keyring` makes): it protects data-at-rest, not against code already running as you.

A session is usually longer than the roughly 3 KB that `security(1)` takes in one command, so on macOS it is stored as several keychain items. The item under the `mcp-tg` service and your account key holds a short header, and the session itself is in the items that header names. `security find-generic-password -w` on that item therefore prints the header, not the session. Every part reaches `security` on standard input, never as an argument.

Where no keychain is reachable — a container, or a headless Linux host with no Secret Service — opt into a plaintext file with `--insecure-storage` (on `mcp-tg login`) or `TELEGRAM_SESSION_INSECURE=true` (for the server/daemon). The two modes must match: an item written to the keychain cannot be read from a file, or vice versa. Without the opt-in, an unreachable keychain fails fast with a clear error instead of silently writing plaintext.

**Upgrading from a file-based session:** earlier versions kept the session in the `~/.mcp-tg/session.json` file. Current versions read the keychain by default, so an existing file is no longer picked up — either set `TELEGRAM_SESSION_INSECURE=true` (and pass `--insecure-storage` to `mcp-tg login`) to keep using the file, or run `mcp-tg login` once to move the session into the keychain.

**Upgrading from v2.1.0 or older on macOS:** two things changed, and both matter if the session lives in the keychain. Linux, Windows and the plaintext file are not affected by either.

First, what the older versions did. Up to v2.1.0 the server passed the session to `security(1)` as a command-line argument every time it saved it, which it does at each start, and `mcp-tg login` did the same. The command line of a running process can be read by every local user of the machine, and tools that record process arguments (audit logging, endpoint security agents) keep it. The session is a bearer credential: whoever holds a copy uses the account without the phone, the code or the 2FA password. On a machine where you are the only user and nothing records process arguments, nobody was in a position to read it. On a shared host, or one with such tooling, a copy may exist. Upgrading does not invalidate a copy made earlier. The way to be sure is to end the session in Telegram (**Settings → Devices**) and log in again as [Logging in](#logging-in) describes, with every mcp-tg process stopped first.

Second, the stored form changed to the split one described above, on the first start of the upgraded server. v2.1.0 and older cannot read that form. So upgrade every mcp-tg binary that uses one session together, the server and whatever runs `mcp-tg login` alike. An older binary that finds a split item, the server and `mcp-tg login` alike, stops with `secure keychain storage unavailable` and suggests `--insecure-storage`. The keychain is fine and a plaintext file is not the answer: upgrade that binary.

## Recovery — revoked session

Telegram can invalidate a session's auth key server-side at any time — an account security event, or anti-abuse against a user-API session whose exit IP moved (a VPN switch, for example). This is not something the server triggers, and it can happen mid-run on a long-lived daemon. Afterwards every Telegram API call answers `AUTH_KEY_UNREGISTERED` (or a sibling: `SESSION_REVOKED`, `AUTH_KEY_INVALID`, …).

When this happens the server logs one `ERROR` line — `Telegram session revoked — re-login required:` followed by the recovery steps below — instead of a stream of raw 401s, and every subsequent tool call fails fast with an explicit "logged out … run `mcp-tg login`" error rather than an opaque per-tool `AUTH_KEY_UNREGISTERED`. The tools that never touch Telegram (`tg_server_version`, `tg_formatting_help`) still answer, so a client can confirm the daemon itself is alive.

A revoked key can also surface as a fatal connection error rather than a per-call reply — `AUTH_KEY_DUPLICATED` (the same key seen from two places) always does, and the others can when the failure lands during a reconnect. The connection cannot continue, so instead of staying up the daemon exits with the same `run mcp-tg login` guidance; under a supervisor (launchd/systemd) it restarts and exits again until you re-login, so stop the service before you do. Either way the same code list is recognised and the fix is identical.

The server cannot re-authenticate itself, and it cannot be fixed from the MCP client — the `/mcp` re-authenticate action does not apply, since this server implements no OAuth. To recover:

1. Stop every mcp-tg process that uses the session. Stop a daemon through its service, or its service manager starts it again.
2. Run `mcp-tg login` in a terminal to refresh the stored session (it prompts for the phone, the code, and the 2FA password if set, and for the login email steps when Telegram asks for them).
3. Start them again; they reuse the refreshed session.

MTProto connection, migration, and auth-key lifecycle events are logged, so if a revocation recurs the daemon log carries the surrounding context.
