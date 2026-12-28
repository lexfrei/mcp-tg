# Resources and Prompts

## Resources

- `tg://dialogs` — The first 100 dialogs of the main chat list, without the archive (JSON)
- `tg://profile` — Authenticated user's profile (JSON)
- `tg://chat/{peer}` — Chat/channel metadata (JSON, URI template)
- `tg://chat/{peer}/messages` — Recent messages, [service messages](messages.md#service-messages) such as joins and pins included (text, URI template)

The `{peer}` placeholder accepts the identifier formats described in [Peers](peers.md).

## Subscriptions

`tg://chat/{peer}/messages` is subscribable. After `resources/subscribe`, every new message in that chat pushes a `resources/updated` notification for the exact URI you subscribed with, so a client can re-read the resource instead of polling. Subscribe resolves the peer once; an unresolvable peer fails the subscribe. Only the `/messages` resource is watched — subscribing to the bare `tg://chat/{peer}` info resource is accepted but never pushes. A subscription ends with an unsubscribe or with the session that made it: on stdio when the client exits, over HTTP when the client closes its `subscriptions/listen` request. Once the session has ended, nothing of it stays on the server.

The server only offers subscriptions. `resources/subscribe` and `subscriptions/listen` are requests of the client, not tools, so whether a model can follow a chat this way is the client's decision. The same goes for the `tg://chat/{peer}/messages` template itself: a client may show the model the plain resources and not the templates. [`tg_messages_wait`](#waiting-without-a-subscription) works from any client that can call a tool. For Claude Code, [its MCP page](https://code.claude.com/docs/en/mcp#use-mcp-resources), read on 2026-12-28, does not mention `resources/subscribe`, so whether it can subscribe is not documented there.

Two known limitations:

- Over HTTP, subscriptions need a client on protocol revision `2026-07-28`, which holds them on a `subscriptions/listen` request and receives the updates there. The HTTP transport is stateless, so a `resources/subscribe` from a client on an older revision is accepted and then forgotten as soon as the request returns: there is no session to keep it, and nothing reaches such a client outside a request of its own. Over stdio every revision works.
- The account's own outgoing messages (sent through this server) do not fire the notification: the self-send echo carries no peer. A message arriving from another device does fire it.

### Waiting without a subscription

Not every client acts on `resources/updated` — some never subscribe at all — and an agent usually wants something narrower anyway: send a message, then block until the reply arrives. `tg_messages_wait` does that as an ordinary tool call. It returns as soon as a message newer than `afterMessageId` lands in the chat (by default, newer than the chat's newest message when the call starts), oldest first, or reports `timedOut: true` after `timeoutSeconds` (default 60, at most 300). The time spent finding the chat and reading where to start counts towards it. A read of new messages that is still running at the timeout, or only starts then, gets up to 2 more seconds and is then cut off; the result is `timedOut: true` with `hasMore: true`, since that read may have found something. If the chat was empty when the call started and the wait has read no message since, `lastMessageId` is 0 and there is nothing to read on from, so `hasMore` is left out and only `output` tells about the cut-off read. Pass the returned `lastMessageId` back as `afterMessageId` to keep waiting. Messages are normally read oldest first, up to 99 at a time. When `from`, `serviceActions` or the own-message filter rejects all of them, the wait reads the next ones, so a reply behind a long backlog is still found if the timeout allows. With one read every 2 seconds, and a last one when the timeout cuts the pause short, plan for about 50 messages per second of `timeoutSeconds`: roughly 3000 with the default 60 seconds. In a check against a live group, a 5-second wait got through about 400 in four reads. `hasMore: true` means that more messages may follow the ones returned; nothing was skipped, and passing `lastMessageId` back reads on. With `timedOut: true` it means the backlog may not have been read to its end in time, or a read was cut off.

`truncated: true` is the rare case. When the server cannot tell from Telegram's answer what follows `afterMessageId`, or there is no such message to start from, the wait reads the newest 100 messages instead, and older ones may have been skipped; page them with `tg_messages_list`. A truncated page ends the wait even when the filter rejects every message on it: the result then has `count: 0`, and its `lastMessageId` is the newest message on the page, so passing it back waits past the page. After a timeout `lastMessageId` is past the messages the wait has read and rejected too, so a next call with a different filter does not see them unless you pass the earlier `afterMessageId` again.

After sending, always pass the sent message's ID as `afterMessageId`. A bot can answer within a few hundred milliseconds — in a live test @BotFather's reply landed before the wait call even started — and the default baseline would then be the reply itself, so the wait would run to its timeout with the answer already in the chat.

It is woken by the same update stream as subscriptions, and re-reads the chat every 15 seconds as well, so a gap in that stream costs a short delay rather than a missed message. The wait looks at the chat at most once every 2 seconds however busy it is, except for a last look at the timeout, so a wait in an active group normally costs one history read per 2 seconds, not one per message. Messages the account sent itself — from this server or another device — do not end the wait unless `includeOwn` is set; `from` narrows it further to one sender. "Sent itself" means that Telegram marks the message as outgoing or names the account as its sender, so a message sent as a channel with `sendAs` counts too when it carries that mark.

#### Long waits

A client may cut a call that takes too long, and then the answer is lost: in one reported session the client aborted a wait with `timeoutSeconds: 300` after 300 seconds without a response or progress, and a wait of 240 seconds returned normally. While it waits, the tool sends a progress notification every 20 seconds, whether or not anything happens in the chat, but only when the client put a progress token on the call, because the protocol allows none without it. Even then the client decides: the specification lets it restart its timeout on progress, does not require that, and advises an overall limit all the same. So unless you know that your client extends its limit on progress, the safe choice is a `timeoutSeconds` below that limit, repeated with `lastMessageId` passed back as `afterMessageId`. If a wait was cut off, call it again with the same `afterMessageId`: the tool only reads, so the messages are still there to be returned. A wait that was cut off without one leaves no position to go on from, and a new one starts from the newest message; `tg_messages_list` shows what arrived in between.

For Claude Code, [its MCP page](https://code.claude.com/docs/en/mcp#time-limits-on-mcp-tool-calls), read on 2026-12-28, gives these limits: by default a call with no response or progress fails after five minutes on an HTTP server and after 30 minutes on a stdio one. `CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT` changes that, in milliseconds, and `0` removes the limit. A `timeout` in the server's configuration entry caps the whole call even while the server reports progress; one longer than the idle limit lets a call stay idle that long. A call in the main conversation that runs past two minutes moves to a background task, and Claude gets the result when the call ends. In non-interactive mode it does not move unless `CLAUDE_AUTO_BACKGROUND_TASKS` is `1`.

On 2026-12-29 Claude Code 2.1.355, connected over HTTP with none of these settings changed, kept a wait of 300 seconds in a silent chat until the server answered `timedOut: true`. The same call to v2.1.0 of this server, which sends no progress from a wait, ended in the client's error:

```text
MCP server "mcp-tg" tool "tg_messages_wait" sent no response or progress for 300s; aborting. If this server is configured in your MCP settings, set a per-server "timeout" (ms) to allow longer silent runs for just this server; otherwise set CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT (ms) globally (0 disables).
```

Both calls had moved to a background task after 120 seconds. Other versions of the client and the stdio transport were not checked.

### Waiting for a service event

To wait until somebody joins or a message is pinned, pass `serviceActions` with one or more of the [service message actions](messages.md#service-messages), for example `["member_joined", "member_joined_by_link", "member_joined_by_request", "members_added"]`. Every kind of gift is the one action `gift`: to react to one kind, check `service.gift` in the result. One call waits either for ordinary messages or for service actions, not for both: with `serviceActions` set, ordinary messages do not end the wait, and without it (or with an empty list) service messages do not. A truncated page still ends either wait, as described above. After such a wait for service actions, page the older messages with `type: "service"`: by default `tg_messages_list` leaves service messages out.

The other arguments work the same way. `from` matches the [sender of the service message](messages.md#service-messages), normally who did it: it matches somebody who joined by themselves, but a member somebody else added is in `service.users`, so leave `from` out to catch both. What the account did itself, such as a pin it made, counts only with `includeOwn`. On 2026-12-27 a pin made by another account ended a wait for `message_pinned` at once, without waiting for the next 15-second read, and so did an ordinary message from it in a wait without `serviceActions`. The wait sees only what Telegram records in the chat as a service message; whether a large group gets one for every join has not been checked against a live account.

## Argument completion

A client that asks for completions of a `peer` argument gets up to 20 dialogs whose username or title starts with the typed text, ignoring case and a leading `@`. With nothing typed it gets the first dialogs of the list, pinned ones first. A suggestion is the chat's `@username`, or its bot-API numeric ID when it has none, because a title is not a form a `peer` argument accepts. A client that filters suggestions by the typed text may hide a numeric one; this has not been checked against a client.

Suggestions come from the first 500 dialogs of the main chat list and then the first 500 of the archive. The listing is reused for a minute, so a new chat can take up to a minute to appear. `hasMore` is set when more than 20 dialogs match, when either listing was partial, or when reading the archive failed or took more than 10 seconds. With `TELEGRAM_ALLOWED_PEERS` set, only listed chats are suggested, and each 500 counts listed chats only, wherever they are in the list.

## Prompts

- `reply_to_message` — Fetch context around a message for composing replies
- `summarize_chat` — Fetch recent messages for conversation summarization
- `search_and_reply` — Search messages and prepare reply context

`reply_to_message` and `summarize_chat` leave [service messages](messages.md#service-messages) out, and `search_and_reply` passes on whatever the search returns, which can include them. `reply_to_message` fails when the chat has no message with that ID or when it is a service message.
