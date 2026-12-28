# Peers

## Peer Identifier Format

Every tool that surfaces a peer (sender, forward author, reply target, dialog, group/channel info, contact, user, reaction) uses the **same names and, in text output, the same kind labels**. The JSON shape differs by field:

- Text form: `Display Name [@username]` / `[user:N]` / `[channel:-100N]` / `[group:-N]` / `[hidden]` / `[unknown:N]`
- JSON form: depends on the field, see [JSON shapes](#json-shapes)

The `"group"` label covers only legacy basic groups (MTProto `PeerChat`). Supergroups and broadcast channels both label as `"channel"` because gotd represents both as `PeerChannel`. The number in a text label is the bot-API ID that a `peer` argument takes, so it can be passed back unchanged; a bare positive number would name a user. JSON `id` fields keep the raw ID next to their `type` instead: basic group 42 prints as `[group:-42]` and appears in JSON as `participants[].type="group"` + `id=42`, and channel 1234567890 prints as `[channel:-1001234567890]` against `type="channel"` + `id=1234567890`.

This applies uniformly across:

- `tg_messages_*` — sender, forwarded-from origin, reply target, participants, the people and chats a [service message](messages.md#service-messages) names, and who completed a task of a [checklist](messages.md#checklists)
- `tg_checklists_edit` — who completed a task, in the checklist it returns
- `tg_dialogs_*` — dialog title + username
- `tg_users_*`, `tg_contacts_*` — user display name + @handle
- `tg_groups_info` / `tg_groups_list` / `tg_groups_members_list` / `tg_chats_get_admins` — group/channel titles, member display names
- `tg_messages_get_reactions` — reactor display name + @handle
- `tg://chat/{peer}/messages` resource — same multi-line block format as `tg_messages_*`

## JSON Shapes

| Where | Shape | `type` |
| --- | --- | --- |
| the sender in `messages[]` | `{fromId, fromType, fromName, fromUsername}` | a kind label |
| `participants[]`, and `chats[]` of `tg_users_get_common_chats` | `{id, type, name, username}` | a kind label |
| `identities[]` of `tg_chats_get_send_as`, `defaultSendAs` of `tg_groups_info` | `{id, type, name, username, peer, premiumRequired}`, `peer` being the bot-API ID as a string | a kind label |
| `from`, `users[]` and `completedBy` of a checklist task in the payload of an [event](events.md) | `{id, type, name, username}`; the payload's own `peer` is the bot-API ID as a string | a kind label |
| `dialogs[]` of `tg_dialogs_list` and `tg_dialogs_search`, `groups[]` of `tg_groups_list` | `{peer, title, username, type}` plus the listing's counters and flags, `peer` being the bot-API ID as a string | a kind label |
| `messages[].peerId`, `replyTo.fromPeerId`, `forward.from.peer`, `drafts[].peer`, `peer` of `tg_groups_invite_check`, and the `peer` inside a [service message](messages.md#service-messages)'s `users[]`, `inviter`, `chat`, `giftFrom` and `autoSettingFrom` and in `completedBy` of a [checklist task](messages.md#checklist-tasks) in `messages[]` and in the result of `tg_checklists_edit` | `{type, id}` | an integer: `0` user, `1` basic group, `2` channel or supergroup |
| `chats[]` of `tg_chats_search_public`, `chat` of `tg_groups_join_invite`, `supergroup` of `tg_groups_upgrade` | `{peer, title, username, about, type}`, `peer` being the object above | `"user"`, `"bot"`, `"chat"` (basic group), `"supergroup"` or `"channel"` |
| `users[]` of member and contact listings, `admins[]` of `tg_chats_get_admins` | `{id, firstName, lastName, username}` | none |
| `peers`, `pinnedPeers` and `excludePeers` in `folders[]` of `tg_folders_list` | arrays of bot-API IDs as strings | none |
| `peers` of a folder link (`links[]` of `tg_folders_invite_link_list`, and the result of its create and edit tools), `joined` of `tg_folders_join_invite` | an array of bot-API IDs as strings | none |
| `missing[]` and `already[]` of `tg_folders_invite_check` | `{peer, name, username, accessible}`, `peer` being the bot-API ID as a string | none |
| `reactions[]` of `tg_messages_get_reactions` | `{userId, type, name, username, emoji}` | a kind label |
| `statuses[]` of `tg_contacts_get_statuses`, `users[]` of `tg_messages_get_read_by`, `imported[]` of `tg_contacts_import`, `events[]` of `tg_groups_admin_log` | a `userId` among the fields of the entry | none |

Other results carry a bare ID with no type, such as `adminId` on an invite link or `allowUsers` of `tg_privacy_get`. The kind labels are `"user"`, `"group"`, `"channel"` and `"unknown"`. In these shapes an empty optional field is left out. Tools about a single user or chat, such as `tg_users_get` and `tg_dialogs_get_info`, put its fields at the top level of the result.

## Peer Resolution

All tools accept `peer` as a string. Supported formats:

- `@username`
- `username` (bare)
- `https://t.me/username`
- `https://t.me/+invite_hash` (invite links, if already joined)
- Numeric ID (bot-API style: positive=user, negative=chat, `-100xxx`=channel)

Peers resolved by username include a valid access hash. A numeric ID reuses a cached access hash when the peer has been seen before; a cache miss is resolved against the server rather than reported, so you rarely have to prime anything by hand. A numeric channel is looked up directly (one request, whether it sits far down the dialog list or in the archive). Your own numeric ID is recognised and needs no scan. Any other numeric user has no such lookup: Telegram refuses to hand out a user's access hash from the ID alone. Prefer `@username` when you have it: it is one request and never depends on what the client has seen.

A numeric user ID works for:

- a contact, or somebody the account has a chat with, in the main list or the archive;
- anybody the server has seen since it started: the sender of a message it read or received, somebody in a member or administrator list, in the reactions, in a search result. That knowledge is in memory and goes with a restart. Telegram describes some users only in part, mostly in busy groups. Such a user can still be found if they sent, or first wrote, a message that a tool has read in its chat, because the server can ask for them by that message; seeing them in a new message as it arrives, or in a search over all chats, is not enough. Nor is a private message that arrives in Telegram's short form, but its sender has a chat with the account by then.

For a user it has not seen, the server asks for the contact list, at most once a minute, and then for the chats with new messages, so somebody who has just written is found at once. Only then does it scan the whole dialog list, which takes a few seconds on a large account and is not repeated for an hour. A scan that failed is repeated sooner: the next one waits 5 seconds, and longer after each further failure, up to a minute. A dialog list too long to scan in full (more than 5000 chats, counting the archive separately) waits the whole minute, and a rate limit waits at least as long as Telegram asked. Some cases take longer to notice: a contact added on another device, up to a minute; a chat that appears with old messages only, as an imported one does, up to an hour; and, while a failed read of the new chats waits to be repeated, any chat beyond the first 100 of its list.

When the account genuinely cannot address the peer, the tool call fails with Telegram's own error code — `CHANNEL_INVALID` or `PEER_ID_INVALID`, kept intact and prefixed with a hint to use `@username` — rather than with a made-up cache error. A resolution that fails for a reason unrelated to the peer, such as a rate limit or a cancelled call, is reported straight away instead.
