# Resources and Prompts

## Resources

- `tg://dialogs` — The first 100 dialogs of the main chat list, without the archive (JSON)
- `tg://profile` — Authenticated user's profile (JSON)
- `tg://chat/{peer}` — Chat/channel metadata (JSON, URI template)
- `tg://chat/{peer}/messages` — Recent messages (text, URI template)

The `{peer}` placeholder accepts the identifier formats described in [Peers](peers.md).

## Subscriptions

`tg://chat/{peer}/messages` is subscribable. After `resources/subscribe`, every new message in that chat pushes a `resources/updated` notification for the exact URI you subscribed with, so a client can re-read the resource instead of polling. Subscribe resolves the peer once; an unresolvable peer fails the subscribe. Only the `/messages` resource is watched — subscribing to the bare `tg://chat/{peer}` info resource is accepted but never pushes. A subscription ends with an unsubscribe or with the session that made it: on stdio when the client exits, over HTTP when the client closes its `subscriptions/listen` request. Once the session has ended, nothing of it stays on the server.

Two known limitations:

- Over HTTP, subscriptions need a client on protocol revision `2026-07-28`, which holds them on a `subscriptions/listen` request and receives the updates there. The HTTP transport is stateless, so a `resources/subscribe` from a client on an older revision is accepted and then forgotten as soon as the request returns: there is no session to keep it, and nothing reaches such a client outside a request of its own. Over stdio every revision works.
- The account's own outgoing messages (sent through this server) do not fire the notification: the self-send echo carries no peer. A message arriving from another device does fire it.

### Waiting without a subscription

Not every client acts on `resources/updated` — some never subscribe at all — and an agent usually wants something narrower anyway: send a message, then block until the reply arrives. `tg_messages_wait` does that as an ordinary tool call. It returns as soon as a message newer than `afterMessageId` lands in the chat (by default, newer than the chat's newest message when the call starts), oldest first, or reports `timedOut: true` after `timeoutSeconds` (default 60, at most 300). Pass the returned `lastMessageId` back as `afterMessageId` to keep waiting. One read covers the newest 100 messages: if more than that arrived since the previous read, or since `afterMessageId` on the first one, the result carries `truncated: true` and holds only the newest 100, and the older ones have to be paged with `tg_messages_list`. A truncated page ends the wait even when `from`, `serviceActions` or the own-message filter rejects every message on it: the result then has `count: 0` and `truncated: true`, and its `lastMessageId` is the newest message on the page, so passing it back waits past the page. After a timeout `lastMessageId` is past the messages the wait has read and rejected too, so a next call with a different filter does not see them unless you pass the earlier `afterMessageId` again.

After sending, always pass the sent message's ID as `afterMessageId`. A bot can answer within a few hundred milliseconds — in a live test @BotFather's reply landed before the wait call even started — and the default baseline would then be the reply itself, so the wait would run to its timeout with the answer already in the chat.

It is woken by the same update stream as subscriptions, and re-reads the chat every 15 seconds as well, so a gap in that stream costs a short delay rather than a missed message. Reads are at least 2 seconds apart however busy the chat is, so a wait in an active group costs one history read per 2 seconds, not one per message. Messages the account sent itself — from this server or another device — do not end the wait unless `includeOwn` is set; `from` narrows it further to one sender. "Sent itself" means that Telegram marks the message as outgoing or names the account as its sender, so a message sent as a channel with `sendAs` counts too when it carries that mark.

### Waiting for a service event

To wait until somebody joins or a message is pinned, pass `serviceActions` with one or more of the [service message actions](messages.md#service-messages), for example `["member_joined", "member_joined_by_link", "member_joined_by_request", "members_added"]`. Every kind of gift is the one action `gift`: to react to one kind, check `service.gift` in the result. One call waits either for ordinary messages or for service actions, not for both: with `serviceActions` set, ordinary messages do not end the wait, and without it (or with an empty list) service messages do not. A truncated page still ends either wait, as described above. After such a wait for service actions, page the older messages with `type: "service"`: by default `tg_messages_list` leaves service messages out.

The other arguments work the same way. `from` matches the [sender of the service message](messages.md#service-messages), normally who did it: it matches somebody who joined by themselves, but a member somebody else added is in `service.users`, so leave `from` out to catch both. What the account did itself, such as a pin it made, counts only with `includeOwn`. The wait sees only what Telegram records in the chat as a service message; whether a large group gets one for every join has not been checked against a live account.

## Argument completion

A client that asks for completions of a `peer` argument gets up to 20 dialogs whose username or title starts with the typed text, ignoring case and a leading `@`. With nothing typed it gets the first dialogs of the list, pinned ones first. A suggestion is the chat's `@username`, or its bot-API numeric ID when it has none, because a title is not a form a `peer` argument accepts. A client that filters suggestions by the typed text may hide a numeric one; this has not been checked against a client.

Suggestions come from the first 500 dialogs of the main chat list and then the first 500 of the archive. The listing is reused for a minute, so a new chat can take up to a minute to appear. `hasMore` is set when more than 20 dialogs match, when either listing was partial, or when reading the archive failed or took more than 10 seconds. With `TELEGRAM_ALLOWED_PEERS` set, only listed chats are suggested, and each 500 counts listed chats only, wherever they are in the list.

## Prompts

- `reply_to_message` — Fetch context around a message for composing replies
- `summarize_chat` — Fetch recent messages for conversation summarization
- `search_and_reply` — Search messages and prepare reply context
