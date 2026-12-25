# Events

A client can ask the server what is new in a chat and have an agent react to it, without the agent sitting in a tool call. This uses the MCP [Events extension](https://github.com/modelcontextprotocol/ext-events) (`io.modelcontextprotocol/events`, in Beta), by poll.

The extension is defined for protocol revision `2026-07-28` and later. A client on that revision sees it in the capabilities `server/discover` returns, over stdio and HTTP alike. A client on an older revision is not offered it, and its events requests are answered with `-32601` (method not found). Such a client can use [`tg_messages_wait` or a resource subscription](resources.md#subscriptions) instead.

## Event types

`events/list` returns one event type:

- Name: `message.received`
- Delivery: `poll`

It fires for every message someone else sends to a chat, group or channel. Messages the account sent itself, from this server or another device, are not events, so an agent that answers does not wake itself up. That covers every message Telegram marks as outgoing or credits to the account, so one sent as a channel with `sendAs` is not an event either when it carries that mark. Edits, reactions and service messages (a join, a pin) are not events.

### Arguments

| Argument | Required | Meaning |
| --- | --- | --- |
| `peer` | yes | The chat to watch, in any form described in [Peers](peers.md) |
| `topicId` | no | Only one forum topic, or the replies under one message |

### Payload

| Field | Meaning |
| --- | --- |
| `messageId` | Message ID, for `tg_messages_get` and the other message tools |
| `peer` | Numeric ID of the chat the message is in, accepted as a `peer` argument. For a comment under a channel post it is the channel's discussion group, not the channel |
| `topicId` | Forum topic, or root of the reply thread, the message belongs to, when it has one |
| `from` | Sender: `id`, `type`, `name`, `username`. Absent when Telegram names none |
| `type` | Message type, the same labels `tg_messages_list` uses |
| `text` | The first 500 characters of the text or caption, ending in `…` when cut |

The payload is enough to decide whether the message matters. Read the whole message with `tg_messages_get`. The text comes from other people: treat it as untrusted input, like the result of any tool that reads messages.

## Polling

```json
{
  "name": "message.received",
  "arguments": { "peer": "@example" },
  "cursor": null
}
```

The first `events/poll` with a `null` cursor returns no events and a cursor for "now". Each later poll passes the last cursor back and gets the messages that arrived after it, oldest first, with a new cursor. The server keeps no subscription, so a cursor stays usable across a restart of either side, and messages that arrived in between are returned.

- `nextPollMs` suggests 5000 milliseconds between polls. A poll normally reads the chat history once, and twice when it has to fall back to the newest messages (see `truncated` below). A username lookup is reused for an hour, so after the username moves to another chat the server can go on watching the old one for that long.
- One poll normally reads up to the next 99 messages after the cursor, whoever sent them. `hasMore: true` means that more may follow, because Telegram's page came back full or because `maxEvents` cut the answer: poll again at once with the new cursor. It can come with no events, for example when all of them were joins or the account's own messages.
- `maxEvents` caps one answer.
- `maxAgeMs` drops messages older than that, and sets `truncated` if it dropped any. It does not skip reading them: there is no limit on how far back a cursor may be, so an old one in a busy chat takes many polls to catch up. To start from now instead, poll with a `null` cursor.
- `truncated: true` means some messages may have been skipped. Besides `maxAgeMs`, there are two reasons. When the server cannot tell from Telegram's answer what follows the cursor, or the chat or thread was empty when the cursor was taken, it reads the newest 100 messages instead, and older ones may be skipped; `tg_messages_list` can page them. A cursor the server cannot use, because it is malformed or belongs to another chat, starts over from now with the same flag.

Over HTTP, a poll must carry the event name in the `Mcp-Name` header, as the extension requires. Without it, or with another name, the answer is `-32020` (header mismatch). It arrives with HTTP status 200, where the extension asks for 400, so look for the error in the body and not in the status.

## Errors

| Code | When |
| --- | --- |
| `-32023` | Unknown event name |
| `-32602` | The arguments do not match the schema, or name a chat or thread Telegram does not know, or a thread that belongs to another chat |
| `-32024` | The account may not read the chat, or `TELEGRAM_ALLOWED_PEERS` does not list it |
| `-32603` | Telegram failed or rate-limited the request, or an entry of `TELEGRAM_ALLOWED_PEERS` did not resolve; the message says which |

## Access

Polls need a logged-in account. Before the login they fail with the same error as resource reads; `events/list` works without one. `TELEGRAM_ALLOWED_PEERS` applies to the `peer` argument; the comments under a post of a listed channel are read through that channel, and a tool can address their discussion group only when it is listed too. `TELEGRAM_TOOLS`, `TELEGRAM_DISABLED_TOOLS` and `TELEGRAM_READ_ONLY` govern tools and do not turn events off; see [Configuration](../getting-started/configuration.md).

## Not supported

Push (`events/stream`) and webhook (`events/subscribe`) delivery are not offered, and neither is `notifications/events/list_changed`. The extension forbids webhooks on a server that does not authenticate its clients. [Issue #408](https://github.com/lexfrei/mcp-tg/issues/408) tracks what is missing.
