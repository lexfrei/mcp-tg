# mcp-tg

MCP server for Telegram Client API (MTProto). Provides 128 tools, 4 resources, 3 prompts, and argument completions for comprehensive Telegram account management.

Uses [gotd/td](https://github.com/gotd/td) for MTProto protocol — this is a **user account** client, not a bot.

## Start here

- [Installation](getting-started/installation.md) — Homebrew, apt, container, or a release binary
- [Authentication](getting-started/authentication.md) — the `mcp-tg login` flow and where the session is stored
- [Configuration](getting-started/configuration.md) — environment variables and command-line flags
- [Tools](tools.md) — the full tool reference

## MCP Protocol Support

| Feature | Status |
| --- | --- |
| Tools | 128 tools with annotations (read-only / idempotent / write / destructive) |
| Resources | 4 (dialogs, profile, chat info, chat messages) |
| Prompts | 3 (reply, summarize, search and reply) |
| Completions | Peer argument autocompletion from dialogs |
| Elicitation | Login prompts (phone, code, 2FA password), by elicitation or input requests depending on the client's protocol revision; over HTTP only by input requests (`2026-07-28`) |
| Progress | File uploads and downloads, media albums, message search, waiting for messages |
| Subscriptions | `resources/updated` on new messages in a subscribed chat |
| Events | `message.received` and `service_message.received` by poll, for clients on `2026-07-28` |
| Transports | stdio + Streamable HTTP |
| HTTP sessions | None: the HTTP transport is stateless |
| Middleware | Auth guard, session guard, request logging, bool coercion, events protocol guard |

## Telegram Protocol Features

- **Peer cache** — the access hashes of resolved peers, and of the users and chats that replies and updates describe, are cached in memory, so [numeric IDs](guides/peers.md#peer-resolution) can be used
- **Invite links** — `t.me/+hash` and `t.me/joinchat/hash` are resolved via `messages.checkChatInvite`
- **FLOOD_WAIT retry** — when Telegram rate-limits the client, the call sleeps for the server-specified delay and is retried, up to 3 attempts in total (so two retries); each retry logs one WARN carrying `retryAfter`. A delay longer than 30 seconds is not slept: the call returns at once with a "retry after Ns" hint, since Telegram names delays of hours for some methods. The session check and login the server runs at startup are the exception and wait the full delay, because giving up there would stop the server and a restart would run into the same rate limit; a tool call made during that wait is told the login is still in progress and how many seconds are left
- **Server-error retry** — a 500-class internal failure on Telegram's side (`INTERDC_X_CALL_ERROR`, `RPC_CALL_FAIL`, `WORKER_BUSY_TOO_LONG_RETRY`) is resent with an exponential backoff, up to 4 attempts in total; each retry logs one WARN carrying the raw error. A failure that survives all four surfaces as a readable retry hint rather than a bare rpc code. Some things are deliberately not resent: `RANDOM_ID_DUPLICATE`, the one 500 that means the opposite (Telegram refusing a send it already accepted, reported as such so a retry does not send the message twice), and requests that create something the account keeps without a token the server could deduplicate against — creating a chat, setting a profile photo, exporting an invite link of a chat or a [folder](guides/folders.md), joining a folder link. Those come back asking you to check whether the call took effect, rather than to repeat it. Revoking an invite link is held back for a different reason: a resend creates no duplicate, but Telegram reports the replacement it mints for a revoked primary link only to the call that caused it, so a resend would come back claiming there was none. Upgrading a basic group to a supergroup is held back for the same reason: the new supergroup is reported only to the call that created it, and a resend finds the group already upgraded. Pressing a bot's callback button is held back too: nothing lets the bot tell a resend from a second press, so a resend could confirm an order twice
- **Connection re-init** — when the server forgets a long-lived connection's `initConnection` state and answers `CONNECTION_LAYER_INVALID` / `CONNECTION_NOT_INITED`, the client library resends the failed request once wrapped in `initConnection`, and later queries stay wrapped until one succeeds, recovering the connection in place
- **Response deadline** — a query that gets no answer within 30 seconds is sent once more on a fresh connection; if that one goes unanswered too, the call fails instead of hanging. Either copy may have reached Telegram, so the error asks you to check whether it took effect before repeating it. A deletion or unpin that fails after its first round asks you to check what remains instead, and drops the retry hint that server errors and lost connections otherwise carry. Uploads, downloads, the login steps and the requests held back from the resends above wait without a deadline, since a second send would restart a file part, void the login code you are reading, duplicate what the first one created, lose the new link a revocation returned or the new supergroup an upgrade returned, or press a bot's button a second time. Creating and joining a folder link are cut off after 2 minutes instead, so that one that is never answered does not block later folder changes
- **Resend after a dropped connection** — Telegram closes a long-lived connection on its own schedule, and a query the server had already acknowledged when that happens comes back from the client library as a lost result rather than an answer. Such a query is resent once on the new connection, with one WARN naming the request. The creating requests held back from the server-error resend are held back here too and come back asking you to check whether the call took effect; a resend that is lost again surfaces as a readable retry hint instead of `context canceled`
- **Already in place** — editing a message or a checklist, joining or leaving a group or channel, adding someone to a basic group, setting a title, slow mode, description or default permissions, turning forum mode on or off, removing a chat photo, renaming a forum topic, and setting or removing a reaction report success when Telegram refuses the change because the state it asks for already holds, and the reply describes that state. Pinning and removing a member still report such a refusal as an error, because it is not established that Telegram's code means the same thing there. Telegram gives the same answer whether you repeated the call yourself or a resend reached it after the first copy had applied, and does not say which, so the answer describes the state, not how it got there. Revoking a [folder link](guides/folders.md) and leaving a shared folder treat such a refusal as success too, but only when the link or the folder was there a moment earlier: both look it up first, so repeating the call yourself is an error saying it is not there. Adding tasks to a [checklist](guides/messages.md#writing-checklists) counts as done when Telegram refuses their IDs as taken, but only after a second read shows these tasks under those IDs. Repeating the call yourself adds the tasks again, under new IDs
- **Auth guard** — resource reads, prompts and event polls are blocked with a clear error until the Telegram login completes; tool calls are not, since the login runs inside the first one that needs an account
- **Pagination** — a ready-made `nextOffset*` cursor for dialog and group listing, `offset` for the blocked list, `offsetId` for message search and history, with a ready-made `nextOffsetId` from `tg_messages_list`, which can also filter by message `type`, `onlyReplies` and `repliesTo`; `tg_messages_search_global` pages through a compound cursor (`offsetRate` + `offsetId` + `offsetPeer`)

## Guides

- [Messages](guides/messages.md) — output format, `parseMode`, markdown limitations
- [Peers](guides/peers.md) — identifier shape and resolution
- [Search](guides/search.md) — server-side filters and cursor pagination
- [Resources and prompts](guides/resources.md) — including chat subscriptions
- [Events](guides/events.md) — new messages and service messages by poll, through the MCP Events extension
- [Posting as a channel](guides/send-as.md) — the `sendAs` identity
- [Reactions](guides/reactions.md) — standard and custom-emoji encoding
- [Building](building.md) — requirements, building from source, transport modes

## License

BSD 3-Clause License.
