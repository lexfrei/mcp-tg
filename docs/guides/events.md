# Events

A client can ask the server what is new in a chat and have an agent react to it, without the agent sitting in a tool call. This uses the MCP [Events extension](https://github.com/modelcontextprotocol/ext-events) (`io.modelcontextprotocol/events`, in Beta), by poll.

The server only offers events. `events/list` and `events/poll` are requests of the client, not tools, so whether a model can use them is the client's decision: in a client that does not support the extension, nothing on this page is within the model's reach. [`tg_messages_wait`](resources.md#waiting-without-a-subscription) works from any client that can call a tool.

For Claude Code, [its MCP page](https://code.claude.com/docs/en/mcp#subscribe-to-events-from-an-mcp-server), read on 2026-12-28, describes events as a public beta that is off until `CLAUDE_CODE_EXPERIMENTAL_MCP_EVENTS=1` is set, from version 2.1.345. The server has to be connected over HTTP or stdio on revision `2026-07-28`. Claude cannot subscribe in some permission modes, `bypassPermissions` and `dontAsk` among them, and stops responding to events after 20 responses without a message from the user. The page also sets conditions on the account, the session and the model, so check it for the current ones. It does not say which delivery modes Claude Code supports, so whether it polls is not documented there.

Seen with Claude Code 2.1.358 on 2026-12-29 (dates in this paragraph are UTC), against this server over HTTP: it polls. With the variable set and the session in the `default` permission mode, Claude had a tool named `McpEvents`, which listed both event types and subscribed to `message.received`. Two messages sent to the chat reached the session 5 and 15 seconds after they were sent. Each woke the idle session without a message from the user, through a notice that carried no content, and Claude read the event itself with a second tool, `ReadNotifications`. The same session was then switched to `auto` mode and subscribed again. The call showed a permission prompt and waited, close to three hours, until a person approved it; a message sent after that, on 2026-12-30, was delivered the same way. Earlier, on 2026-12-28 and 2.1.355, a session in `bypassPermissions` mode, started with `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`, had no `McpEvents` tool at all, while a session on the same version without either had it. The cause was not established. Claude Code's page names the permission mode and feature-flag fetching among its conditions, and its documentation says that variable turns the fetching off, so change the mode and unset the variable before looking further.

The extension is defined for protocol revision `2026-07-28` and later. A client on that revision sees it in the capabilities `server/discover` returns, over stdio and HTTP alike. A client on an older revision is not offered it, and its events requests are answered with `-32601` (method not found). Such a client can call `tg_messages_wait` instead, or use a [resource subscription](resources.md#subscriptions) if it supports them.

## Event types

`events/list` returns two event types. They take the same arguments and are polled the same way; each has a payload of its own.

### New messages

- Name: `message.received`
- Delivery: `poll`

It fires for every message someone else sends to a chat, group or channel. Messages the account sent itself, from this server or another device, are not events, so an agent that answers does not wake itself up. That covers every message Telegram marks as outgoing or credits to the account, so one sent as a channel with `sendAs` is not an event either when it carries that mark. Edits and reactions are not events, and service messages (a join, a pin) have a type of their own.

### New service messages

- Name: `service_message.received`
- Delivery: `poll`

It fires for every [service message](messages.md#service-messages) that records what someone else did: a join, a pin, a change of the title, a call. What the account did itself is not an event, by the same marks as above. There is no argument to pick some actions only: check `action` in the payload.

The type reports what Telegram records in the chat as a service message. Not checked against a live account: whether a large group gets one for every join, whom Telegram names as the sender of an approved join request, whether Telegram marks an action this account took in a channel's own name as outgoing (without the mark it is an event), and whether a poll with `topicId` returns service messages.

### Arguments

| Argument | Required | Meaning |
| --- | --- | --- |
| `peer` | yes | The chat to watch, in any form described in [Peers](peers.md) |
| `topicId` | no | Only one forum topic, or the replies under one message |

### Message payload

| Field | Meaning |
| --- | --- |
| `messageId` | Message ID, for `tg_messages_get` and the other message tools |
| `peer` | Numeric ID of the chat the message is in, accepted as a `peer` argument. For a comment under a channel post it is the channel's discussion group, not the channel |
| `topicId` | Forum topic, or root of the reply thread, the message belongs to, when it has one |
| `from` | Sender: `id`, `type`, `name`, `username`. When Telegram names no sender, as for an anonymous channel post, the chat itself stands in; absent when Telegram's answer does not describe the chat either |
| `type` | Message type, the same labels `tg_messages_list` uses |
| `text` | The first 500 characters of the text or caption, ending in `…` when cut. The title and tasks of a checklist are not in it |
| `checklist` | The to-do list of a [checklist](messages.md#checklists) message, whole and not cut like `text`: only the size Telegram allows a checklist limits it. It has `completedBy` in the shape of `from`. Absent in any other message |

The payload is enough to decide whether the message matters. Read the whole message with `tg_messages_get`. The text and the checklist come from other people: treat them as untrusted input, like the result of any tool that reads messages.

### Service message payload

| Field | Meaning |
| --- | --- |
| `messageId` | ID of the service message. `tg_messages_get` returns the rest of what it says, such as the new title, or the IDs of the checklist tasks that were marked or added |
| `peer` | Numeric ID of the chat the message is in, as for a message |
| `topicId` | Forum topic, or root of the reply thread, the message belongs to, when it has one |
| `from` | Sender, normally who did it: `id`, `type`, `name`, `username`. When Telegram names no sender, as for an action taken in a channel's own name, the chat itself stands in; absent when Telegram's answer does not describe the chat either |
| `action` | What happened, one of the [service message actions](messages.md#service-messages). Later versions may add values, so expect one you do not know |
| `users` | The people or chats `service.users` [names](messages.md#service-messages), normally whom it was done to, each in the shape of `from`. Absent when it names nobody |

Somebody who joined by themselves is in `from`, and a member somebody else added is in `users`. To react to every newcomer, look at `member_joined`, `member_joined_by_link`, `member_joined_by_request` and `members_added`. Names are chosen by the people who carry them: treat them as untrusted input too.

## Polling

```json
{
  "name": "message.received",
  "arguments": { "peer": "@example" },
  "cursor": null
}
```

The first `events/poll` with a `null` cursor returns no events and a cursor for "now". Each later poll passes the last cursor back and gets the messages of its event type that arrived after it, oldest first, with a new cursor. The server keeps no subscription, so a cursor stays usable across a restart of either side, and messages that arrived in between are returned.

- `nextPollMs` suggests 5000 milliseconds between polls. A poll normally reads the chat history once, and twice when the answer to that read cannot be used and it reads the newest messages instead. Each event type is polled on its own, so watching both in one chat doubles the reads. A username lookup is reused for an hour, so after the username moves to another chat the server can go on watching the old one for that long.
- One poll normally reads up to the next 99 messages after the cursor, of every kind and whoever sent them. `hasMore: true` means that more may follow, because Telegram's page came back full or because `maxEvents` cut the answer: poll again at once with the new cursor. It can come with no events for either event type: for example when none of the messages read was of the polled type, or all were the account's own.
- A numeric user ID can name somebody the account [cannot address yet](peers.md#peer-resolution). A first poll for them fails with `-32603`. A poll that carries a cursor succeeds with no events, returns the same cursor and suggests 60000 milliseconds in `nextPollMs`; once the user can be addressed, the messages after that cursor are returned.
- `maxEvents` caps one answer.
- `maxAgeMs` drops messages older than that, and sets `truncated` if it dropped any. It does not skip reading them: there is no limit on how far back a cursor may be, so an old one in a busy chat takes many polls to catch up. To start from now instead, poll with a `null` cursor.
- `truncated: true` means some messages may have been skipped. Besides `maxAgeMs`, there are two reasons. When the server cannot tell from Telegram's answer what follows the cursor, or the chat or thread was empty when the cursor was taken, it reads the newest 100 messages instead, and older ones may be skipped; `tg_messages_list` can page them (with `type: "service"` for service messages). The flag does not say that a skipped message was of the polled type. A cursor the server cannot use, because it is malformed or belongs to another chat, starts over from now with the same flag.

Over HTTP, a poll must carry the event name in the `Mcp-Name` header, as the extension requires. Without it, or with another name, the answer is `-32020` (header mismatch). It arrives with HTTP status 200, where the extension asks for 400, so look for the error in the body and not in the status.

## Errors

| Code | When |
| --- | --- |
| `-32023` | Unknown event name |
| `-32602` | The arguments do not match the schema, or name a chat or thread Telegram does not know, or a thread that belongs to another chat |
| `-32024` | The account may not read the chat, or `TELEGRAM_ALLOWED_PEERS` does not list it |
| `-32603` | Telegram failed or rate-limited the request, a first poll named a user the account cannot address, or an entry of `TELEGRAM_ALLOWED_PEERS` did not resolve; the message says which |

## Access

Polls need a logged-in account. Before the login they fail with the same error as resource reads; `events/list` works without one. `TELEGRAM_ALLOWED_PEERS` applies to the `peer` argument; the comments under a post of a listed channel are read through that channel, and a tool can address their discussion group only when it is listed too. A payload can name people who are not on the list, as [the messages of a listed chat](../getting-started/configuration.md#access-control) do. `TELEGRAM_TOOLS`, `TELEGRAM_DISABLED_TOOLS` and `TELEGRAM_READ_ONLY` govern tools and do not turn events off; see [Configuration](../getting-started/configuration.md).

## Not supported

Push (`events/stream`) and webhook (`events/subscribe`) delivery are not offered, and neither is `notifications/events/list_changed`. The extension forbids webhooks on a server that does not authenticate its clients. [Issue #408](https://github.com/lexfrei/mcp-tg/issues/408) tracks what is missing.
