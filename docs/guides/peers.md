# Peers

## Peer Identifier Format

Every tool that surfaces a peer (sender, forward author, reply target, dialog, group/channel info, contact, user, reaction) uses the **same kind labels and names in both text output and JSON**:

- Text form: `Display Name [@username]` / `[user:N]` / `[channel:-100N]` / `[group:-N]` / `[hidden]` / `[unknown:N]`
- JSON form: every peer-bearing entry carries `{id, type, name, username}` where `type` is one of `"user"` / `"channel"` / `"group"` / `"unknown"`

The `"group"` label covers only legacy basic groups (MTProto `PeerChat`). Supergroups and broadcast channels both label as `"channel"` because gotd represents both as `PeerChannel`. The number in a text label is the bot-API ID that a `peer` argument takes, so it can be passed back unchanged; a bare positive number would name a user. JSON `id` fields keep the raw ID next to their `type` instead: basic group 42 prints as `[group:-42]` and appears in JSON as `participants[].type="group"` + `id=42`, and channel 1234567890 prints as `[channel:-1001234567890]` against `type="channel"` + `id=1234567890`.

This applies uniformly across:

- `tg_messages_*` — sender, forwarded-from origin, reply target, participants, and the people and chats a [service message](messages.md#service-messages) names
- `tg_dialogs_*` — dialog title + username
- `tg_users_*`, `tg_contacts_*` — user display name + @handle
- `tg_groups_info` / `tg_groups_list` / `tg_groups_members_list` / `tg_chats_get_admins` — group/channel titles, member display names
- `tg_messages_get_reactions` — reactor display name + @handle
- `tg://chat/{peer}/messages` resource — same multi-line block format as `tg_messages_*`

## Peer Resolution

All tools accept `peer` as a string. Supported formats:

- `@username`
- `username` (bare)
- `https://t.me/username`
- `https://t.me/+invite_hash` (invite links, if already joined)
- Numeric ID (bot-API style: positive=user, negative=chat, `-100xxx`=channel)

Peers resolved by username include a valid access hash. A numeric ID reuses a cached access hash when the peer has been seen before; a cache miss is resolved against the server rather than reported, so you rarely have to prime anything by hand. A numeric channel is looked up directly (one request, whether it sits far down the dialog list or in the archive). A numeric user has no such lookup — Telegram refuses to hand out a user's access hash from the ID alone — so the client scans the dialog list instead, which takes a few seconds on a large account; a miss there rescans on the next call rather than repeating a stale answer. A scan that failed is not repeated on every call: the next one waits 5 seconds, and longer after each further failure, up to a minute. A dialog list too long to scan in full (more than 5000 chats, counting the archive separately) waits the whole minute, and a rate limit waits at least as long as Telegram asked. The scan cannot find a user the account has no dialog with, such as a stranger in a channel's member list: that ID resolves only after a tool such as `tg_groups_members_list` or `tg_chats_get_admins` has listed the user, and only until the server restarts, because the cache is in memory. When the account genuinely cannot address the peer, the tool call fails with Telegram's own error code — `CHANNEL_INVALID` or `PEER_ID_INVALID`, kept intact and prefixed with a hint to use `@username` — rather than with a made-up cache error. A resolution that fails for a reason unrelated to the peer, such as a rate limit or a cancelled call, is reported straight away instead. Prefer `@username` when you have it: it is one request and never depends on what the client has seen.
