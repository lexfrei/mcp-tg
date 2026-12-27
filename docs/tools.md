# Tool Reference

Every tool that takes a `peer` accepts the identifier formats described in [Peers](guides/peers.md). Tools that send or edit text, and `tg_drafts_set`, require `parseMode` — see [Messages](guides/messages.md).

## Tools (128)

### Messages (21)

- `tg_messages_list` — List messages in a chat, only the replies among them, or the reply chain above one message
- `tg_messages_get` — Get specific messages by ID
- `tg_messages_context` — Get messages around a specific message
- `tg_messages_search` — Search messages in a chat (optional topic, sender, kind and date filters)
- `tg_messages_search_global` — Search messages across all chats (optional kind, date and dialog-kind filters, cursor pagination)
- `tg_messages_transcribe_audio` — Transcribe a Telegram voice message or video note by message ID; `transcriptionId` is a decimal string
- `tg_messages_send` — Send a text message
- `tg_messages_edit` — Edit an existing message
- `tg_messages_delete` — Delete messages
- `tg_messages_forward` — Forward messages between chats
- `tg_messages_pin` — Pin or unpin a message
- `tg_messages_react` — Add or remove reactions
- `tg_messages_mark_read` — Mark messages as read
- `tg_messages_get_reactions` — List who reacted to a message
- `tg_messages_get_scheduled` — List messages scheduled for later delivery
- `tg_messages_delete_history` — Delete an entire chat history
- `tg_messages_get_link` — Get the t.me link of a message in a channel or supergroup
- `tg_messages_get_read_by` — List who read one of your own messages in a small group
- `tg_messages_unpin_all` — Unpin every pinned message in a chat or forum topic
- `tg_messages_send_contact` — Send a contact card
- `tg_messages_wait` — Wait for a new message, or for a service event such as a join or a pin, in a chat (optional sender filter; returns the arrivals oldest first)

### Dialogs (6)

- `tg_dialogs_list` — List the dialogs of the main chat list, or of the archive
- `tg_dialogs_search` — Search dialogs by query
- `tg_dialogs_get_info` — Get chat/channel metadata
- `tg_dialogs_pin` — Pin or unpin a dialog
- `tg_dialogs_mark_unread` — Mark a dialog as unread or read
- `tg_chats_search_public` — Search public channels, groups, bots and users beyond your own chats

### Contacts & Users (12)

- `tg_contacts_get` — Get contact info
- `tg_contacts_search` — Search contacts; users outside the contact list are left out
- `tg_users_get` — Get user info
- `tg_users_get_photos` — Get user profile photos; each `id` is a decimal string
- `tg_users_block` — Block or unblock a user
- `tg_users_get_common_chats` — Get chats shared with a user
- `tg_contacts_add` — Add a contact
- `tg_contacts_delete` — Delete a contact
- `tg_contacts_get_statuses` — Get online statuses of all contacts
- `tg_contacts_list_blocked` — List blocked users
- `tg_contacts_list` — List every contact, with phone numbers
- `tg_contacts_import` — Add contacts by phone number

### Groups (20)

- `tg_groups_list` — List the groups of the main chat list, or of the archive
- `tg_groups_info` — Get group info
- `tg_groups_join` — Join a public channel or supergroup; reports `requestSent` when the chat approves new members
- `tg_groups_leave` — Leave a group or channel
- `tg_groups_rename` — Rename a group
- `tg_groups_members_add` — Add a member; fails when Telegram leaves the user out
- `tg_groups_members_remove` — Remove a member
- `tg_groups_invite_link_get` — Get the chat's primary invite link, without creating one
- `tg_groups_invite_link_create` — Create an additional invite link, leaving the primary one alone
- `tg_groups_invite_link_list` — List the invite links this account created in a chat
- `tg_groups_invite_link_revoke` — Revoke an invite link, reporting the replacement if Telegram mints one
- `tg_groups_members_list` — List group members
- `tg_groups_admin_set` — Promote or demote an admin with specific rights
- `tg_groups_slowmode` — Set the slowmode delay
- `tg_groups_ban` — Ban a user from a channel or supergroup, or lift the ban
- `tg_groups_invite_check` — Preview the chat behind an invite link without joining
- `tg_groups_join_invite` — Join a group or channel by its private invite link
- `tg_groups_upgrade` — Upgrade a basic group to a supergroup
- `tg_groups_set_forum` — Turn forum topics on or off
- `tg_groups_admin_log` — Read recent admin actions in a channel or supergroup

### Chat Management (12)

- `tg_chats_create` — Create a new group or channel; users can be invited to a group only, and the result names those Telegram did not add
- `tg_chats_archive` — Archive or unarchive a chat
- `tg_chats_mute` — Mute or unmute notifications
- `tg_chats_delete` — Delete a channel or supergroup
- `tg_chats_set_photo` — Set a group or channel photo
- `tg_chats_set_description` — Set chat description
- `tg_chats_get_admins` — List administrators (channels/supergroups)
- `tg_chats_set_permissions` — Set default permissions
- `tg_chats_get_send_as` — List the identities this account may post under in a supergroup or channel
- `tg_chats_set_send_as` — Set the identity this account posts under by default in a supergroup or channel
- `tg_chats_delete_photo` — Remove a group or channel photo
- `tg_chats_set_username` — Set or remove the public username of a channel or supergroup this account owns; an empty username removes the editable username, collectible usernames stay active

### Media & Files (7)

- `tg_messages_send_file` — Send a file with caption
- `tg_media_download` — Download media from a message
- `tg_media_upload` — Upload a file
- `tg_media_send_album` — Send a media album
- `tg_media_send_voice` — Send an audio file as a voice message, or a video as a round video note
- `tg_media_get_info` — Describe a message's media without downloading it
- `tg_media_view` — Return a message's photo, image or thumbnail as image content the model can see

### Inline Bots (2)

- `tg_inline_query` — Ask an inline bot (@gif, @vid, @wiki, ...) for results
- `tg_inline_send` — Send one inline-bot result to the chat it was made for

### Profile (7)

- `tg_profile_get` — Get own profile info
- `tg_profile_set_name` — Update display name
- `tg_profile_set_bio` — Update bio
- `tg_profile_set_photo` — Set profile photo
- `tg_privacy_get` — Read a privacy setting (see [Privacy](guides/privacy.md))
- `tg_privacy_set` — Change a privacy setting, with always/never exceptions
- `tg_profile_delete_photo` — Delete the current profile photo

### Forum Topics (5)

- `tg_topics_list` — List forum topics
- `tg_topics_search` — Search forum topics
- `tg_topics_create` — Create a forum topic
- `tg_topics_edit` — Rename a forum topic
- `tg_topics_delete` — Delete a forum topic with all its messages

### Stickers (6)

- `tg_stickers_search` — Search sticker sets, or custom emoji packs with `type: "custom_emoji"`
- `tg_stickers_list_sets` — List the installed or featured sticker sets or custom emoji packs
- `tg_custom_emoji_search` — Search single custom emoji by keywords or by plain emoji
- `tg_custom_emoji_get` — Look up custom emoji by id
- `tg_stickers_get_set` — Get a sticker set
- `tg_stickers_send` — Send a sticker (read its set first, see below)

A sticker is addressed by three numbers, not one: an id, an access hash and a file reference. Only the id is stable and public; the other two arrive with the sticker set. So `tg_stickers_get_set` must be called before `tg_stickers_send` for that set — it caches what the send needs. Sending an id alone would answer `MEDIA_EMPTY`, a code that names neither the sticker nor the remedy, so an uncached sticker is rejected before the request leaves.

`stickerFileId` is a **decimal string**, not a JSON number. A sticker document id needs 63 bits and a `float64` mantissa holds 53, so a client that parses JSON numbers as `float64` (JavaScript's `JSON.parse`, for one) silently corrupts it — `5181593617004757506` becomes `5181593617004758000`. Quote the id and it survives.

### Drafts (4)

- `tg_drafts_set` — Set a draft message
- `tg_drafts_clear` — Clear a draft
- `tg_messages_clear_all_drafts` — Clear all drafts across every chat
- `tg_drafts_list` — List the drafts saved in every chat, each with its formatting `entities`

### Folders (12)

- `tg_folders_list` — List chat folders
- `tg_folders_create` — Create a folder
- `tg_folders_edit` — Edit a folder
- `tg_folders_delete` — Delete a folder that is not shared
- `tg_folders_reorder` — Set the order of chat folders
- `tg_folders_invite_link_create` — Create an invite link that shares chats of a folder (see [Shared Folders](guides/folders.md))
- `tg_folders_invite_link_list` — List a folder's invite links
- `tg_folders_invite_link_edit` — Change a folder link's name or the chats it shares
- `tg_folders_invite_link_revoke` — Revoke a folder's invite link
- `tg_folders_invite_check` — Preview the chats behind a folder link
- `tg_folders_join_invite` — Join chosen chats behind a folder link and add the folder
- `tg_folders_leave` — Delete a shared folder, and leave the chats of it you name

### Status (2)

- `tg_typing_send` — Send typing indicator
- `tg_online_status_set` — Set online/offline status

### Checklists (4)

- `tg_checklists_create` — Send a checklist (Telegram Premium)
- `tg_checklists_mark` — Mark tasks as done or not done (Telegram Premium)
- `tg_checklists_add_tasks` — Add tasks to a checklist (Telegram Premium)
- `tg_checklists_edit` — Reword the title or tasks, remove tasks, change what others may do

### Bots & Polls (6)

- `tg_messages_get_buttons` — List a message's inline or reply keyboard buttons
- `tg_messages_press_button` — Press a button: a bot callback, a link, or a reply-keyboard text
- `tg_polls_create` — Send a poll or quiz
- `tg_polls_get` — Read a poll's options and results
- `tg_polls_vote` — Vote in a poll, or retract the vote
- `tg_bots_get_info` — Get a bot's description and command menu

### Server (2)

- `tg_server_version` — Get build metadata (semver tag, git commit SHA, Go runtime version); reachable before authentication completes
- `tg_formatting_help` — Get the rules for formatted text in one `parseMode`, or an overview of the four; needs no login either

## Annotations

Every tool carries MCP annotations so a client can reason about its effects before calling it. The four buckets are mutually exclusive and sum to the tool total:

| Bucket | Count | Meaning |
| --- | --- | --- |
| read-only | 53 | Only reads data |
| idempotent | 39 | Modifies state, safe to retry |
| write | 20 | Creates new entities, not idempotent |
| destructive | 16 | Deletes or removes things |
