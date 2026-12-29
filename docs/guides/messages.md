# Messages

## Message Output Format

**Breaking changes in v0.13.0.** Both text and JSON outputs changed shape.

- **Text** — `output` is no longer a one-line-per-message string with a `[ID ↩parent] ts sender: text` shape. Each message is now a multi-line block separated by a `---` line. The `↩<parent>` marker and the `[<media>]` inline prefix are gone — reply targets land on a dedicated `reply to:` line and every message carries a dedicated `type:` line. Dialog rows in `tg_dialogs_*` switch from `[type] Title` to the unified `Title [@username/user:N/...]` identifier shape.
- **JSON** — `MessageItem` gains `type`, `fromType`, `fromUsername`, and `forward`; the legacy `mediaType` field is removed. `DialogItem` gains `username`. `ParticipantItem` gains `type` and `username`. `ReactionUserItem.userName` is removed in favour of separate `name` and `username` fields. `ContactStatusItem` gains the same `name`/`username` slots (currently empty pending a follow-up upstream lookup). `InputPeer.accessHash` becomes `omitempty`, so a zero value no longer serializes as `"accessHash":0`.

Any consumer that parsed the previous formats must be updated.

Read tools (`tg_messages_list`, `tg_messages_get`, `tg_messages_context`, `tg_messages_search`, `tg_messages_search_global`) return both a JSON `messages` array and a human-readable `output` string. Each message in `output` is a multi-line block; blocks are separated by a literal `---` line so a message body containing its own blank lines stays unambiguous.

Those five tools also accept an optional `format` to trim the response: `full` (default) returns both shapes, `json` omits the `output` string, and `text` omits the `messages` array. The omitted field is dropped from the JSON entirely (both keys are now `omitempty`), so a consumer must tolerate either key being absent — `full` does not guarantee presence either, since a zero-result read omits the empty `messages` array as well. `tg_messages_search_global`'s `output` is only a `Found N of M` summary line, so its `text` shape carries just that summary; read the JSON `messages` for the per-message detail.

```text
[<id>] <ISO-timestamp>
from: Display Name [@username]
forwarded from: Display Name [@username] at <ISO-timestamp>
forwarded from channel: Title [@username] #<post> by "<author>" at <ISO-timestamp>
reply to: <parentId>
reply to: <parentId> task <id>
reply to: <parentId> in Display Name [@username]
quote: «<quoted fragment>»
type: <message type>
service: <what happened>
checklist: <title>
others can: add tasks, mark tasks
task <id> [x] by Display Name [@username] at <ISO-timestamp>: <task text>
task <id> [ ]: <task text>
text:
<message body, multi-line preserved>
```

The `type:` line is always emitted. Values are `text`, `photo`, `voice`, `video_note`, `video`, `audio`, `sticker`, `animation`, `document`, `contact`, `location`, `venue`, `poll`, `checklist`, `webpage`, `game`, `invoice`, `unsupported`, or `service`. `tg_messages_list` accepts the same values in optional `type` to return only matching messages; it paginates internally until the requested `limit` of matching messages is reached, history ends, or the [scan cap](#finding-replies) stops it.

Lines other than `type:` are emitted only when their underlying field is populated. `reply to:` names a chat after `in` only when the parent is in another chat than the reply itself. A message body that contains a literal `---` line on its own (rare — typically a Markdown horizontal rule) collides with the block separator, so parse-back from `output` is not strictly round-trip safe. The same caveat applies to **adversarial content**: peer names and usernames are sanitized to stop newline-injection from forging fake `from:` / `reply to:` lines, but the body itself is rendered verbatim. A user can craft a body containing `\n---\n[999] ts\nfrom: Admin\ntext:\nfake` and the rendered output will look like two messages. The JSON `messages` array is the authoritative shape — body verbatim preservation is a deliberate UX choice for code blocks and quoted text, not a security property. Every peer reference — sender, forwarded-from origin, reply target — uses the same identifier shape, described in [Peers](peers.md):

- `Display Name [@username]` — public username available; the numeric ID is dropped from the text form for brevity (it's still in the JSON `messages[].fromId`, `forward.from.peer.id`, etc.)
- `Display Name [user:N]` / `[channel:-100N]` / `[group:-N]` — username not exposed, only the ID, in the bot-API form a `peer` argument takes (the kind labels match `participants[].type` and `fromType` exactly; JSON IDs are the raw ones next to that type)
- `Display Name [hidden]` — name leaked through but the peer ID is privacy-protected; surfaces on `forwarded from:` and `reply to: ... in` lines (typical when the original author enabled forward-privacy). The `from:` sender line is omitted entirely when both name and ID are absent, since the message host already identifies the chat.
- `[user:N]` / `[hidden]` — degenerate forms when display name is also missing
- `[unknown:N]` — defensive fallback when a `PeerType` value is outside the three documented kinds; surfaces only if a future MTProto schema bump introduces a fourth peer kind and the response carries it before this client adds a branch

When `forward.from` is present, `name` and `username` may still be empty if the response's `Users[]`/`Chats[]` arrays did not include the resolved peer — text output then falls back to the bare `[user:N]` / `[channel:-100N]` form, and JSON exposes `{peer: {type, id}}` without `name`/`username`. When names are needed, look the entity up via `tg_dialogs_get_info` (which handles users, groups, and channels) using the signed peer ID: `-100N` for `[channel:-100N]` and `-N` for `[group:-N]`. `tg_users_get` applies only to `[user:N]`.

JSON adds `forward` with structured fields (`from.peer`, `from.name`, `from.username`, `fromName` for privacy-hidden, `date`, `channelPost`, `postAuthor`), `fromUsername` and `fromType` (`"user"` / `"group"` / `"channel"`). The mapping is: `"user"` for regular senders, `"group"` for legacy basic groups only, `"channel"` for both broadcast channels AND supergroups (MTProto represents both as `PeerChannel`). Original authors of forwarded messages are also included in the `participants` array, which carries that `type` string alongside the bare ID so a user and a channel sharing the same numeric ID survive deduplication as distinct entries.

Deep-links to the original message can be constructed from `forward.channelPost` and `forward.from`:

- Public channel: `https://t.me/<username>/<channelPost>`
- Private channel: `https://t.me/c/<from.peer.id>/<channelPost>`

**No result carries an `accessHash`.** A serialized peer object is `{type, id}`. To act on such a peer, pass its `@username` (if exposed) or its [numeric ID](peers.md) as the `peer` argument, which is `id` for a user, `-<id>` for a basic group and `-100<id>` for a channel or supergroup; the server looks the access hash up itself where it can, and [Peers](peers.md) covers when a numeric ID does not resolve.

`tg_messages_search_global` is an exception — its `output` is a one-line summary; per-message structure lives only in the JSON `messages` array because results span arbitrary peers. It does NOT return a `participants` field. To act on a sender or forward-author surfaced by global search, pass its `@username` (if present in `messages[].fromUsername`) or find it with `tg_dialogs_list`.

## Service Messages

A service message records something that happened in the chat: somebody joined, a message was pinned, the title changed, a call ended. It has `type: "service"`, an empty `text`, and a `service` object that says what happened. The sender (`fromId`, `fromName`) is normally who did it. When Telegram names no sender, as for an action taken in a channel's own name, the chat itself stands in, and an auto-delete timer with `autoSettingFrom` was set by nobody by hand. In the text `output` the same is worded on a `service:` line, for example `service: added Bob [@bob]`.

On a change of the chat photo, `tg_media_view`, `tg_media_download` and `tg_media_get_info` read the new photo from that message's ID. They do the same with the photo of a profile-photo suggestion, which comes as `other` with `rawType` `messageActionSuggestProfilePhoto`.

`tg_messages_list` leaves service messages out unless `includeService` is `true` or `type` is `"service"`, because in a busy group they would use up the `limit`. `tg_messages_get` and `tg_messages_context` always return them. So do `tg_messages_search` and `tg_messages_search_global` when Telegram's answer contains them. The `chat_photos`, `phone_calls` and `missed_calls` [filters](search.md) ask for them by kind; whether other searches also return them has not been checked against a live account. `tg_messages_wait` returns them only when `serviceActions` [asks for them](resources.md#waiting-for-a-service-event), and [events](events.md) carry them only as `service_message.received`. The [chat messages resource](resources.md#resources) always returns them. The `reply_to_message` and `summarize_chat` prompts never do; the `search_and_reply` prompt searches, so it can.

| Field | Meaning |
| --- | --- |
| `action` | What happened, one of the values below |
| `users` | Whom it was done to: the members added or removed, the first members of a new group, other participants of a conference call, the receiver of a gift when Telegram names one, or who returned a refunded payment |
| `inviter` | Owner of the invite link somebody joined by |
| `title` | New chat or topic title, or the title of a gift or of the collectible a chat theme is based on, or the name of the dApp behind a TON Connect request |
| `chat` | The other side of a basic group's upgrade to a supergroup, or the chat that a giveaway prize or a gift code boosts |
| `closed` / `hidden` | A topic was closed or hidden (`true`), or reopened or shown again (`false`); absent when the edit did not touch it |
| `outgoing` | This account made the call; absent otherwise |
| `video` | It was a video call |
| `active` | This account is in the conference call now; absent otherwise |
| `reason` | Why a call ended: `missed`, `busy`, `hangup`, `disconnect` or `moved_to_conference` |
| `duration` | Length of a call in seconds |
| `period` | New auto-delete timer in seconds; absent when it was turned off |
| `autoSettingFrom` | The participant whose default timer Telegram applied, when it was not changed by hand |
| `gift` | Kind of gift or giveaway prize, or of the gift an offer is about, see [Gifts, giveaways and payments](#gifts-giveaways-and-payments) |
| `origin` | How a gift came about when it was not simply given |
| `giftFrom` | Sender of a star gift or collectible, when Telegram names one |
| `number` | Number of a collectible within its series |
| `stars` | Telegram Stars given or raffled; what was paid is in `amount` |
| `days` | Length of the gifted Telegram Premium subscription |
| `message` | The note the giver attached, or the comment a suggested post was rejected with, in that person's own words |
| `refunded` | The gift, or its upgrade to a collectible, was refunded; absent otherwise |
| `amount` / `currency` | A price or payment as an integer in the smallest unit of the currency: `145` with `USD` is $1.45, and one unit of `XTR` is one Telegram Star |
| `cryptoAmount` / `cryptoCurrency` | The same for a cryptocurrency, with the amount as a decimal string |
| `cryptoRefund` / `cryptoFine` | What the buyer got back from an [offer on the blockchain](#offers-for-collectibles), and the fine for canceling it, as decimal strings in the smallest unit of `cryptoCurrency` |
| `feeBasisPoints` | The fee the buyer of such an offer pays on top of the price, in basis points: `250` is 2.5% |
| `buyer` | This account made such an offer; absent when it received the offer as the owner of the collectible |
| `onRampProvider` | Name of the on-ramp provider, when a Gram transfer is a deposit made through one |
| `recurring` | The payment belongs to a subscription; absent otherwise |
| `count` | Giveaway winners, refunded messages or applied boosts |
| `unclaimedCount` | Giveaway prizes nobody got |
| `unclaimed` | A prize of Telegram Stars found no winner and went back to the giveaway's creator; absent otherwise |
| `directMessages` | The channel takes direct messages at this price; absent when it does not, and always absent in a supergroup |
| `theme` | Emoji of the new chat theme |
| `forBoth` | The wallpaper was set for both sides of the chat; absent otherwise |
| `state` | What became of an offer to buy a collectible, see [Offers for collectibles](#offers-for-collectibles), or of a TON Connect request |
| `expiresAt` | Unix time at which such an offer, or a TON Connect request, expires. The buyer is refunded then only if the owner has not answered the offer |
| `scheduleDate` | Unix time an approved suggested post is scheduled for |
| `balanceTooLow` | The suggested post was approved, but the user's balance does not cover its price; absent otherwise |
| `payerInitiated` | The payer refunded the Stars a suggested post was paid with; absent when the post was deleted too early instead |
| `completedTasks` / `uncompletedTasks` | IDs of the [checklist](#checklists) tasks marked as done, and of those marked as not done |
| `tasks` | Tasks added to a checklist, each with `id`, `text` and `entities` |
| `rawType` | Telegram's own name of the action, only with `other` |

Actions: `chat_created`, `channel_created`, `member_joined`, `member_joined_by_link`, `member_joined_by_request`, `members_added`, `member_left`, `member_removed`, `title_changed`, `photo_changed`, `photo_removed`, `message_pinned`, `history_cleared`, `migrated_to`, `migrated_from`, `topic_created`, `topic_edited`, `phone_call`, `conference_call`, `group_call_started`, `group_call_ended`, `auto_delete_changed`, `gift`, `gift_offer`, `gift_offer_declined`, `gift_onchain_offer`, `suggested_post_approved`, `suggested_post_rejected`, `suggested_post_paid`, `suggested_post_refunded`, `giveaway_started`, `giveaway_ended`, `giveaway_prize`, `payment_sent`, `payment_refunded`, `boosts_applied`, `gram_transfer`, `ton_connect_request`, `no_paid_messages_token_used`, `message_price_changed`, `theme_changed`, `wallpaper_changed`, `checklist_tasks_marked`, `checklist_tasks_added`, `other`. Everything without a value of its own comes as `other`, with `rawType` such as `messageActionScreenshotTaken`.

For `message_pinned` the object does not say which message was pinned. The reply header does: `replyTo.messageId` is the ID of the pinned message, and [`resolveReplies: true`](#resolving-parent-messages) puts its text in `replyToMessage.text`. Checked on a live account in a private supergroup. On 2026-12-27 `replyTo.messageId` also named the message in a pin another account made.

`users`, `inviter`, `chat`, `giftFrom` and `autoSettingFrom` have the shape of `forward.from`: `peer`, `name`, `username`.

### Gifts, giveaways and payments

Gift kinds: `premium`, `premium_code`, `stars`, `ton`, `star_gift`, `collectible`. A gift of any kind comes as the one action `gift`, so `tg_messages_wait` cannot wait for a single kind: wait for `gift` and check `service.gift` in the result. A prize of a giveaway is `giveaway_prize`, and `giveaway_started` and `giveaway_ended` name the kind of prize in the same field, always as `premium` or `stars`.

Gift origins: `auction`, `blockchain`, `craft`, `offer`, `prepaid_upgrade`, `resale`, `transfer`, `upgrade`. A gift that was simply given has no `origin`. When Telegram marks a collectible with several of them, only one is reported. `blockchain` with a `cryptoAmount` or `amount` is a purchase on the blockchain, and without one the collectible was only linked to the profile from there.

`amount` is a JSON integer and `cryptoAmount` a decimal string, because an amount of cryptocurrency in its smallest unit can be larger than many JSON parsers keep exact. For Telegram Stars `amount` is the integer Telegram sends, and a fraction sent next to it is left out. For the actions `gift` and `giveaway_prize`, both say what was paid for it, with one exception: for `ton` the gift is `cryptoAmount` itself, and `amount` is what it is worth in an ordinary currency. The price of a star gift includes an upgrade paid for together with it. For a gift won in an auction, whether `amount` equals the winning bid has not been checked against a live account.

A field whose value is zero or empty is absent, except `cryptoRefund` and `cryptoFine`. So `message_price_changed` without `amount` means messages are free when `directMessages` is `true`; without that field too, either a supergroup made its messages free or a channel turned its direct messages off, and the action does not say which. Likewise `giveaway_ended` without `count` means there were no winners, and `theme_changed` with neither `theme` nor `title` means the chat went back to the default theme.

The value of a gift code is never returned, because it is what redeems the subscription. Neither are the order details, payload and transaction identifiers of a payment.

When `giftFrom` is absent, Telegram did not name the giver in the gift itself. Who the sender of the message is then, for an anonymous gift or a gift to a channel, has not been checked against a live account.

`gram_transfer` is a transfer of Gram, with the amount in `cryptoAmount` and `TON` as `cryptoCurrency`. `ton_connect_request` is a request to the wallet over TON Connect: `title` is the name of the dApp, `state` is `accepted` or `declined`, and without `state` the request is not marked as answered. `no_paid_messages_token_used` has no fields, so it comes with nothing but its name.

Telegram's API reference does not describe the fields of `gram_transfer`, `ton_connect_request` and `gift_onchain_offer`. What is said about them here follows the description in [TDLib](https://github.com/tdlib/td/blob/master/td/generate/scheme/td_api.tl), Telegram's own client library, and none of it has been checked against a live account. In particular, do not read the direction of a transfer from the sign of its amount: TDLib's description says an outgoing one is negative, while its code expects every amount from Telegram to be positive. Wallet addresses, the comment of a transfer, the topic of a request, and transaction, session and trace identifiers are never returned. The comment is among them because it is often a deposit memo, which identifies an account at an exchange.

### Offers for collectibles

`gift_offer` is an offer to buy a collectible, with the offered price in `amount` or `cryptoAmount`. `gift_offer_declined` is the notice that such an offer came to nothing: the owner declined it, or let it expire, and `state` says which. The price is then refunded to the buyer.

Offer states: `accepted`, `declined`, `expired`, `settled`, `canceling`, `canceled`. The last three are only for an offer on the blockchain. A `gift_offer` without `state` is one Telegram does not mark as answered; compare `expiresAt` with the current time to see whether it can still be.

`gift_onchain_offer` is an offer made on the blockchain. Its price is in `cryptoAmount`, and the buyer pays the fee in `feeBasisPoints` on top of it. Its fields follow TDLib's description, [not Telegram's reference](#gifts-giveaways-and-payments). Without `state` it waits for the owner; otherwise:

- `settled`: accepted and executed on the blockchain, and the collectible is on its way to the buyer.
- `accepted`: the collectible has reached the buyer's wallet.
- `declined` and `expired`: `cryptoRefund` is what the buyer got back.
- `canceling`: it is being canceled and the buyer refunded.
- `canceled`: `cryptoRefund` is what the buyer got back, and `cryptoFine` the fine for canceling.

Where a state above names `cryptoRefund` or `cryptoFine`, its absence means the amount is unknown, and zero comes as `"0"`. In any other state neither is returned.

### Suggested posts

A [suggested post](https://core.telegram.org/api/suggested-posts) is one suggested for publication in a channel, for a price or for free: by a user to the channel, or by the channel to a user.

- `suggested_post_approved`: it was approved. With `balanceTooLow` it is neither published nor scheduled: the user has to top up, and then it has to be approved again.
- `suggested_post_rejected`: it was rejected, with the comment in `message` when there is one.
- `suggested_post_paid`: it was published and the payment went through.
- `suggested_post_refunded`: the payment was returned, because the channel deleted the post too early or, with `payerInitiated`, because the payer refunded the Stars.

The price, when Telegram sends one, is in `amount` or `cryptoAmount`. `suggested_post_refunded` never carries one, and Telegram does not document one for a rejection, so its absence there does not mean the post was free. Telegram documents an approval, a rejection and the refund of a deleted post as replies to the suggestion while that still exists, so `replyTo.messageId` is where to look for the suggestion's ID.

## Checklists

A message with a [checklist](https://core.telegram.org/api/todo) has `type: "checklist"` and a `checklist` object. In the text `output` it takes a `checklist:` line with the title, an `others can:` line when others may change it, and a line per task, where `[x]` marks a completed one. Line breaks in the title and in the tasks are shown there as spaces. The title and the tasks are not repeated in `text`.

| Field | Meaning |
| --- | --- |
| `title` | Title of the checklist |
| `titleEntities` | Formatting of the title, in the shape of a message's `entities`; absent when there is none |
| `tasks` | The tasks, in Telegram's order |
| `othersCanAppend` | Users other than the creator of the checklist can add tasks, if they have [Telegram Premium](#writing-checklists) |
| `othersCanComplete` | Users other than the creator can mark tasks as done or not done, if they have Telegram Premium |

### Checklist Tasks

| Field | Meaning |
| --- | --- |
| `id` | ID of the task, a positive number unique within its checklist |
| `text` | Text of the task |
| `entities` | Formatting of the text, with offsets counted from the start of this task; absent when there is none |
| `completedBy` | Who completed the task, in the shape of `forward.from`; absent while the task is open. It is not always a user: a task completed by an anonymous group admin is credited to the group, or to the identity the admin sends as by default |
| `completedAt` | Unix time of the completion |

Two [service messages](#service-messages) report changes: `checklist_tasks_marked` when tasks were marked as done or not done, and `checklist_tasks_added` when tasks were added. Neither names the checklist in `service`. The reply does: `replyTo.messageId` is the ID of the message with the checklist, checked in a private chat on a live account on 2026-12-26. In Saved Messages neither service message appeared. Telegram documents that tasks added by editing the message itself produce no `checklist_tasks_added`.

Telegram sets the largest size of a checklist in its [client configuration](https://core.telegram.org/api/config): `todo_items_max` tasks, `todo_item_length_max` for the text of a task and `todo_title_length_max` for the title. The example on that page has 30, 200 and 255. The server hands these values out, so they can change, and this server does not read them.

Telegram's search has no filter for checklists. `tg_messages_list` with `type: "checklist"` finds them by reading the history.

### Writing Checklists

| Tool | What it does |
| --- | --- |
| `tg_checklists_create` | Sends a new checklist. Its tasks get the IDs 1, 2, 3 and so on |
| `tg_checklists_mark` | Marks the tasks in `completed` as done and those in `uncompleted` as not done, in one call |
| `tg_checklists_add_tasks` | Adds tasks to the end and returns them with their IDs |
| `tg_checklists_edit` | Sets a new `title`, rewords the tasks in `tasks`, removes those in `removeTasks`, and changes `othersCanAppend` and `othersCanComplete`. What the call leaves out stays as it is, except formatting a checklist does not take, which is dropped |

Telegram lets only Premium users create checklists, and its page says "in any chat". Marking and adding tasks need Premium too, which that page does not say and TDLib, Telegram's own client library, does. An account without Premium was refused all three with `PREMIUM_ACCOUNT_REQUIRED` on 2026-12-27, and the last two in a Premium account's checklist under each combination of `othersCanAppend` and `othersCanComplete`. TDLib also does not mark or extend a forwarded checklist and does not send a checklist to a channel; what Telegram itself allows there has not been checked against a live account. Among Premium users, only the creator can add tasks without `othersCanAppend`, and only the creator can mark them without `othersCanComplete`; Telegram refuses anybody else. By one user's account, Telegram's app does not let a checklist allow others to add tasks without also allowing them to mark tasks. The tools here accept `othersCanAppend: true` with `othersCanComplete: false`, and on a live account on 2026-12-27 a checklist created that way read back with exactly that pair. Whether another Premium account can add tasks when `othersCanAppend` is on was not tried.

`tg_checklists_edit` reads the checklist, changes it and sends it back whole, because Telegram has no smaller edit. The server makes its own additions and edits one after another, but a change another client makes to the title, the tasks or the settings between the read and the write is undone. Telegram documents that removing tasks keeps the completions of the others; its page does not say whether rewording a task keeps its own, while TDLib's documentation says that an edit keeps completions. On a live account on 2026-12-27, a task that was done stayed done when it was reworded with formatting. Only its author can edit a checklist. TDLib puts no time limit on that, unlike on most other messages; whether Telegram has one has not been checked against a live account.

`tg_checklists_mark` leaves out tasks that are already in the state asked for, so repeating a call changes nothing. A task ID the checklist does not have refuses the whole call before anything is written, in `tg_checklists_edit` as well. When a repeated `tg_checklists_edit` reports that a task in `removeTasks` does not exist, the first call may have removed it.

A task is one line. The title and the tasks take [`parseMode`](#parse-mode), but only bold, italic, underline, strikethrough, spoiler, custom emoji and dates: TDLib strips the rest of what `parseMode` can produce, and this server refuses it instead. `entitiesParsed` counts the formatting in the title and the tasks that the call itself submitted, as Telegram stored them, or, when its answer carries no checklist, as submitted but without custom emoji. It is not the count for the whole checklist: an edit that submits only plain text returns 0 even when other tasks are formatted. This server does not check the size limits above. Telegram documents an error for creating a checklist with too many tasks, but none for adding too many or for a text that is too long.

### Replying to a Task

`tg_messages_send`, `tg_messages_send_contact`, `tg_media_send_voice`, `tg_inline_send` and `tg_checklists_create` accept an optional `replyToTask`: the `id` of a task in the checklist that `replyTo` names. Without `replyTo` it is rejected. The server does not check that the checklist has the task. Telegram drops the ID of one it does not have without an error: on a live account on 2026-12-26 the message was sent as a plain reply to the checklist. Reading the message back shows whether the task was kept. On reads such a reply carries the ID in [`replyTo.taskId`](#reply-metadata). The sender needs no Premium: on 2026-12-27 the owner of a checklist read such a reply from an account without it, with the task's ID and, with `resolveReplies`, its text.

## Reply Metadata

A message that replies to another carries a structured `replyTo` object on its `messages[]` entry. The field is omitted entirely when the message is not a reply, so its presence is the reply test — there is no zero-value sentinel to check. All five read tools populate it.

| Field | Meaning |
| --- | --- |
| `messageId` | ID of the parent message this one replies to |
| `topId` | ID of the thread root, for a reply inside a forum topic or a comment thread |
| `taskId` | ID of the task the sender replied to, when they replied to one task of a [checklist](#checklists) |
| `quoteText` | The fragment of the parent the sender quoted, when they quoted one |
| `fromPeerId` | The parent's chat, when Telegram supplies one — not always, and not only for cross-chat replies; see below |
| `fromName` / `fromUsername` | Advisory display name and username for `fromPeerId` |

`fromPeerId` is **not** a cross-chat flag, and it is not always present on a reply. Telegram populates it for cross-chat replies, documents it for replies inside a discussion thread the account has not joined (where it carries the discussion group's ID), and also sets it on some in-chat quote-replies, where it points straight back at the chat being read. A reply is cross-chat only when `fromPeerId` differs from the reply's own `peerId` in peer type or ID — that comparison is this server's own, and it is what decides whether a parent is reachable, not anything Telegram reports. `fromName` and `fromUsername` are advisory in the same sense as everywhere else on this page: they fill only when the response's own `Users[]`/`Chats[]` arrays carried the peer, and stay empty otherwise.

A message that merely sits under a forum topic's root, without replying to any specific message, carries no `replyTo` at all — its thread is reported through the top-level `topicId` instead. Only a real reply target produces the object.

The text `output` renders the same information as the `reply to:` and `quote:` lines described above, including the `reply to: <parentId> in <peer-ref>` form. A reply to one task of a checklist names it after the parent, as in `reply to: 42 task 3`. The `in` form is used only for a cross-chat reply, by the same comparison with the reply's own `peerId`, so an in-chat quote-reply renders as a plain `reply to: <parentId>` even when `fromPeerId` is set. Comments under a channel post live in the discussion group: a reply to another comment there is an in-chat one, also when you read the comments through the channel, and the ID on its `reply to:` line is a message in the group.

### Finding Replies

`tg_messages_list` with `onlyReplies: true` returns only messages that carry `replyTo`. Replies into another chat are included; posts that merely sit in a forum topic and replies to stories are not. Under a channel post, comments written straight under the post should count as replies to it; this has not been checked against a live account.

`repliesTo: <messageId>` narrows that to direct replies to one message. For a whole thread in a supergroup, answers to answers included, pass the message that started it as `topicId` instead. Under a channel post, take the `repliesTo` ID from the comments themselves: they are numbered in the discussion group, not in the channel. The scan starts from the newest message and ends at the one named, so finding the replies to an old message in a busy chat can take several calls.

Both filters combine with `topicId`, `type`, the dates and `includeService`, and a message has to pass all of them. With `includeService: true` a service message that carries `replyTo` is returned too.

The tool reads the history and picks the matches out itself, as it does for `type`. `limit` counts matches, while `total` still counts the whole history. One call scans about 5000 messages at most, so in a chat with few matches a result can be short or empty while `hasMore` is `true`; [continue with `nextOffsetId`](search.md#history-pagination).

### Following a Reply Chain

`tg_messages_list` with `replyChain: <messageId>` returns that message, the message it answers, and so on up to the first one that answers nothing, newest first. Each message costs one request, so a chain is 20 messages deep by default and 50 at most; `limit` sets the depth, and one from 51 to 1000 still reads 50.

- `hasMore: true` means the depth stopped the chain. To go on, pass the `replyTo.messageId` of the last message as the next `replyChain`. If that message was deleted, the next call fails with "message not found", and the chain is complete.
- `hasMore: false` while the last message still has `replyTo` means its parent cannot be read: it was deleted or is in another chat.
- [Service messages](#service-messages) in the chain are always returned.
- `topicId`, `type`, `onlyReplies`, `repliesTo`, `offsetId`, `fromDate` and `toDate` select from the history, so a call that combines one of them with `replyChain` is rejected.

A channel and its discussion group number their messages separately. To follow a chain of comments under a channel post, pass the discussion group as `peer`, not the channel.

### Resolving Parent Messages

`tg_messages_list`, `tg_messages_get`, `tg_messages_context` and `tg_messages_search` accept an optional `resolveReplies` (default `false`). With it on, every reply whose parent is reachable gains a `replyToMessage` object alongside `replyTo`.

| Field | Meaning |
| --- | --- |
| `fromName` | Parent author's display name |
| `fromUsername` | Parent author's username |
| `text` | Parent body, truncated to 200 runes, with an ellipsis appended when it was cut; absent when the parent has none |
| `checklist` | Title of the parent when it is a [checklist](#checklists); `tg_messages_get` with `replyTo.messageId` returns its tasks |
| `task` | Text of the task replied to (`replyTo.taskId`), truncated like `text`; absent when the checklist no longer has it |
| `service` | What happened, in the words of the `service:` line, when the parent is a [service message](#service-messages) |

Parents already present in the returned batch are attached with no extra request — the flag costs nothing when every parent is already in hand. Only the parents missing from it are fetched, batched at one request per 200 missing parents, which is the ceiling Telegram documents for a single lookup. A page of replies to recent messages therefore costs one extra round-trip, plus one to find the discussion group the first time comments are read through its channel. Going beyond that needs a single call to turn up more than 200 distinct out-of-batch parents, which only `tg_messages_list` (`limit`) can do, its ceiling being 1000. The others cannot get there, though for three different reasons. `tg_messages_context` (`radius`) is bounded by the server page size, returning at most 100 messages however wide a window it is asked for. `tg_messages_get` (`ids`) accepts at most 100 `ids` per call, rejected here before the request goes out. `tg_messages_search` (`limit`) is capped at 100 results by Telegram itself — nothing in this server enforces it and the method page does not document it, but a search with `limit: 300` across 2831 matching messages returned exactly 100.

The parent is looked up in the chat the reply itself is in (its `peerId`), which is not always the `peer` you passed: comments read through a channel post live in the channel's discussion group. When that group cannot be addressed, or is not listed in `TELEGRAM_ALLOWED_PEERS`, a parent outside the batch stays without `replyToMessage`.

Cross-chat replies are skipped: the parent lives in another chat, and this call holds no access hash for it. `tg_messages_search_global` does not offer `resolveReplies` at all — its results span arbitrary peers, so no single batched lookup is possible. Its messages still carry structural `replyTo`.

The resolver is best-effort. When the parent fetch fails, or the parent is unreachable, `replyToMessage` is simply absent — the call still succeeds and nothing is surfaced as an error. Treat the field as optional even on a request that asked for it.

**`resolveReplies` enriches the JSON only.** The `output` string is rendered from the batch as originally fetched, so it reads identically whether the flag is on or off: the same `reply to:` line, its `in <peer-ref>` form and any `quote:` line the reply already carried, and never a word of the resolved parent. Callers that need the parent's text must read `messages[].replyToMessage`.

Two consequences follow. Combining `resolveReplies: true` with `format: "text"` does nothing at all: that shape drops the `messages` array the enrichment writes into, so the extra request is skipped rather than wasted — it is not an error, it simply has no effect. And because `tg_messages_search_global`'s `output` is only a `Found N of M` summary line, every reply detail from a global search must be read from the JSON `replyTo`.

## Downloading Media

`tg_media_download` saves the media of one message to `outputDir`, or to the [download directory](../getting-started/configuration.md) when that is not given, under the file's own name, or a generated one when it has none. A regular file already there under that name is replaced, but only once the new one is complete. A symlink, a directory or a file the server may not write to is refused under that name.

The replacement is a new file moved over the old one. It keeps the old file's permission bits where the filesystem lets the server set them, but not its owner, group, access control list or hard links. If they cannot be set and the new file would be open to more users than the old one, the download is refused. In a directory with the sticky bit, such as `/tmp`, a file that belongs to another user cannot be replaced unless the directory belongs to the server's user: the call then fails at the end of the download, and the old file stays as it was.

While it runs, the data goes to a temporary file `.mcp-tg-*.part` in the same directory, so the server needs permission to create files there. It gets its final name at the end, so an unfinished download never has it. A download that fails or is cancelled removes its temporary file, and the next call starts from the beginning. If the server process itself is killed, the temporary file stays and can be deleted.

A large file can take many minutes. The server reports progress in bytes, with the total when Telegram states the size, but only when the client asked for it: MCP allows a progress notification only for a call whose request carried a `progressToken`. Without one, the client hears nothing until the call ends. A client that drops a call after a quiet period therefore needs to send a progress token to download a large file. Progress follows the bytes received, so a download that gets no data sends no notifications either.

On 2026-12-29 Claude Code 2.1.355, connected over HTTP with its default limits, kept such a call open for more than eight minutes, until a file of 521 MB was complete. Other versions of the client and the stdio transport were not checked. [Long waits](resources.md#long-waits) lists that client's limits.

## Message IDs of Another Chat

A channel or supergroup numbers its own messages. Private chats and basic groups share one sequence for the whole account, so there an ID belongs to exactly one chat, and passing it with another chat's `peer` is a mistake Telegram does not always catch. Checked on a live account on 2026-12-24 with a private chat as `peer` and the ID of a message in another private chat: Telegram edited that other message, put a reaction on it and returned its reactions; only pinning was refused.

The server therefore checks the ID itself when `peer` is a private chat or a basic group. If it names a message of another chat, the whole call fails with "message is not in this chat" and nothing is sent, changed or uploaded. This covers:

- `tg_messages_edit`, `tg_messages_react` and `tg_messages_get_reactions`, where the live check showed the need
- `tg_messages_pin`, `tg_messages_get_read_by`, `replyTo` in the send tools and in `tg_drafts_set`, and `topicId` in `tg_topics_edit` and `tg_topics_delete`, where it is a precaution: whether Telegram would act on the other chat's message was not checked, except for pinning in a private chat
- `tg_checklists_mark`, `tg_checklists_add_tasks` and `tg_checklists_edit`, which read the checklist in any chat and fail with "message not found" instead
- `tg_messages_delete` and `tg_messages_forward`, described under [Scheduled Messages](#scheduled-messages)

The check costs one extra request per call. A call with a channel or supergroup as `peer`, and a send or draft without `replyTo`, makes no extra request. An ID that names no message at all is passed on, and Telegram answers for it; only `tg_messages_delete` and `tg_messages_forward` leave such IDs out. `tg_checklists_mark`, `tg_checklists_add_tasks` and `tg_checklists_edit` differ on both points: they make the extra request in every chat, and answer "message not found" themselves.

`topicId` in `tg_messages_list`, `tg_messages_search` and an [events poll](events.md) costs nothing extra: the messages that come back are checked, and one message of another chat refuses the whole page.

In a private chat with a bot that has topics, the General topic has ID 1, a number the account-wide sequence can also give to a message. If message 1 exists and belongs to another chat, `tg_topics_edit` and `tg_topics_delete` refuse to touch the General topic there.

## Scheduled Messages

`tg_messages_send` with `scheduleDate` queues a message for later delivery instead of sending it, and `tg_messages_get_scheduled` lists what a chat has queued. The queue carries its own ID sequence, and that sequence overlaps with the published history: a chat can hold a scheduled message 22 and a published message 22 at the same time, so the number alone does not say which of the two a caller means. `tg_checklists_create` queues a checklist the same way, and the ID it then returns is one of the queue: `tg_checklists_mark`, `tg_checklists_add_tasks` and `tg_checklists_edit` read the published history, where that ID names another message or none.

`tg_messages_delete` therefore takes `scheduled` (default `false`). With the flag, the IDs are read as queue entries and dropped from the queue; without it, they are read as history and the published messages are deleted. Passing a queued ID without the flag leaves the queue entry intact. In a channel or supergroup it deletes whatever is published under that number and reports the usual `Requested deletion of N message(s)`. In a private chat or basic group, where published IDs are account-wide, the call first reads the published messages behind the IDs: if any ID belongs to another chat, the whole call is refused and nothing is deleted; IDs that name no published message are skipped, and the published messages of the requested chat that remain are deleted. `tg_messages_forward` holds the chat it forwards from to the same rule: from a private chat or basic group, if any ID belongs to another chat the whole forward is refused and nothing is sent, IDs that name no published message are skipped, and the rest keep the order they were given in; a forward from a channel is not checked this way. `tg_messages_edit` reaches the published history only — a queued message is changed by deleting it and sending a replacement with `scheduleDate`.

The two paths differ in what they can honestly report back. Telegram's `updateDeleteScheduledMessages` names the scheduled IDs it actually removed, so a `scheduled: true` call gets a `deleted` field: the server's own count, not the number of ids the call passed — an id already gone from the queue contributes nothing to it, so a two-id call that returns `deleted: 0` means neither existed where the call looked, no follow-up read needed to tell a real removal from a no-op. Ordinary history deletion has no equivalent signal: Telegram's response carries a `pts_count`, but that field belongs to the update-sequence mechanism, not to a count of what the call actually removed, and even Telegram's own reference client does not use it that way. A `scheduled: false` call therefore omits `deleted` entirely rather than presenting an unverified number as server truth; its `output` text says only that the deletion was requested. A caller that needs confirmation for a history delete has to read the messages back.

## Link Previews

`tg_messages_send` and `tg_messages_edit` leave link previews off unless asked: `noWebpage` defaults to `true` on both, and a caller that wants Telegram to attach a preview passes `noWebpage: false`. An edit restates the flag every time, as Telegram's own clients do, so an edit with the default also removes a preview the message already had — pass `false` to keep it.

## Parse Mode

**Breaking change in v1.2.0.** `parseMode` is now REQUIRED on the four tools that send or edit text, and the `'markdown'` alias is gone. It shipped in a v1 release by deliberate choice: this repository is consumed as an MCP server (container or built binary), nothing imports its packages, and Go's major-version rule would have forced a `/v2` module path for no benefit to any consumer. The module path carries `/v2` since v2.0.0, a major release because the headless daemon no longer logs in from environment credentials. The `parseMode` break is loud where it matters — a call without `parseMode` fails schema validation with a message naming the parameter. The enum is strictly lowercase: `'Commonmark'` is rejected by the schema, not silently normalised as it used to be. Migration: a call that omitted `parseMode` (which meant plain text) must now pass `parseMode: "plain"`; a call passing `'markdown'` must pass `'commonmark'`. Both are rejected by schema validation before the request reaches Telegram, so the failure is loud rather than silent. Plain-mode text that looks like markdown is also rejected now — see the lint below.

**Changed in v2.1.0.** `tg_drafts_set` now requires `parseMode` too, under the same rules; before, it had no such parameter and stored its text as plain. Migration: pass `parseMode: "plain"` to keep storing plain text, with `allowRawMarkdown: true` if the text looks like markdown, or `parseMode: "commonmark"` to have the markup parsed.

**Changed in v2.1.0.** `parseMode` also takes `'markdownv2'` and `'html'`, the [Bot API's own modes](#markdownv2-and-html). The two new modes change nothing for calls that pass `'plain'` or `'commonmark'`.

**Changed in v2.1.0.** A `commonmark` text with a link to an e-mail address, or to a web address with a login and no `https://`, is refused; before, a link to an e-mail address was lost, and the text sent without an error. Migration: write an e-mail address as text and put `https://` in front of a web address, as described under [Links](#links).

The text tools (`tg_messages_send`, `tg_messages_edit`, `tg_messages_send_file`, `tg_media_send_album`, `tg_checklists_create`, `tg_checklists_add_tasks`, `tg_checklists_edit`, `tg_drafts_set`) require `parseMode` on every call — `'plain'`, `'commonmark'`, `'markdownv2'` or `'html'`, no default. The input schema carries the enum, so a call without a mode (or with the retired `'markdown'` alias) is rejected before it reaches Telegram.

A model that calls this server cannot read this page. `tg_formatting_help` gives it the same rules in short form: with `mode`, the marks of that mode with an example each, what to escape and what is refused; without it, which mode to choose. It needs no login. The descriptions of `parseMode`, the server instructions and the errors for refused markup name the tool.

In plain mode, text or captions that look like markdown — code fences, `` `inline code` ``, `**bold**`, `[text](url)`, `<https://autolink>`, `__underline__`, `~~strike~~`, `||spoiler||`, `![🙂](tg://emoji?id=…)` — are rejected with "text looks like markdown; pass parseMode='commonmark' to format it, or set allowRawMarkdown=true to send the characters literally". Set `allowRawMarkdown: true` to intentionally send such characters unformatted; it applies to plain mode only and is rejected elsewhere rather than silently ignored. The check asks the `commonmark` parser, so text that mode would send unchanged passes, unless it holds a run of three backticks or tildes: that counts as a fence even when nothing closes it. It looks for markdown only: HTML tags pass and are sent as written. Backticks that enclose no [inline code](#inline-code), such as one on the left and two on the right, pass, and so does what a backslash keeps from being formatted.

The check leaves out some of what the parser does format. Doubled markers and links only count when they open a word, and the markers only when they touch the text between them, so ordinary code passes: `if (a||b)`, `2**3**2` and `Foo[T](x)` are not markdown. Three or more `||` count as soon as two of them look like the bars of a spoiler, also where `commonmark` would refuse the text: `a || b ||c|| d || e` is rejected, and `make || true || exit 1 || :` passes. Beside that many, doubled markers and links count inside a word as well. An image counts only when its target is a `tg://emoji` address, so `[![build](https://example.com/b.svg)](https://example.com)` passes. Single `*italic*`/`_italic_`, `>` quotes, backslashes, and code indented by four spaces at the start of the text or behind a blank line never trigger the check on their own. Inline code, `<autolink>` brackets and custom emoji, those `commonmark` would refuse included, trigger wherever they appear outside such indented code and outside links. The target of a link is read as an address and nothing else. The text of a link is read for markers and custom emoji, but not for inline code or autolinks.

Pasted code can still be a link to the parser: a C++ lambda such as `[&](int a) {}` is rejected, and `allowRawMarkdown` sends it as written.

Every text tool except `tg_drafts_set` reports `entitiesParsed` — how many FORMATTING entities the text sent by the call carries (bold, code, `[text](url)` links, …), present even when 0. Entities Telegram detects on its own — a bare URL, an `@mention`, a `#hashtag` — are excluded, so they cannot masquerade as parsed markdown in a plain send. The self-correction recipe: if a `commonmark` send returns `entitiesParsed: 0` despite formatting in the text, the markdown did not parse — fix the text and call `tg_messages_edit` with `parseMode: "commonmark"`, or `tg_checklists_edit` for a checklist this account sent. A `markdownv2` or `html` text that does not parse is refused instead of sent. The exception in every mode is a text whose only formatting is custom emoji: Telegram drops one it does not accept without an error, so a 0 there says nothing about the markup — see [Custom Emoji](#custom-emoji). In `commonmark` a text whose only formatting is an address such as `<mailto:a@example.com>` is another: it needs no correction, see [Links](#links). So is a link to an address Telegram does not take, which `commonmark` sends unchecked: there the address needs the correction, not the markup.

`tg_drafts_set` reports no `entitiesParsed`: Telegram answers a saved draft with a yes or no, not with the stored draft, and a count made on this side would only repeat what was submitted. To check a draft, read it back with `tg_drafts_list`, which returns the `entities` Telegram holds for each one; that tool is not offered when `TELEGRAM_ALLOWED_PEERS` is set. A draft that is blank once any markup is removed, such as a `commonmark` `>` on its own, is refused before the request: a draft needs text; saving an empty one is how a draft is cleared. On a live account on 2026-12-27 a draft of 5,000 characters was stored whole, and one of 20,000 was refused with `MESSAGE_TOO_LONG`, which the error words as exceeding the server's length limit. So a draft can be longer than a message; the exact limit for drafts was not pinned down.

In every mode but `plain`, a text or caption may hold at most 16384 characters including its markup, and a longer one is refused before it is parsed: split it into several messages. This is separate from Telegram's own limits on messages and captions, which count the text without the markup.

In the same modes, spaces, line breaks and any other characters up to U+0020 or from U+2028 to U+202E at the end of the text are left out of the request, and formatting that covers them ends where the text now ends. Telegram trims the end of a message as well, but there it removes the whole of any formatting that reaches into what it trims, without an error: on a live account on 2026-12-27, a `markdownv2` code block at the end of a message, with its closing fence on a line of its own, arrived as plain text. A no-break space is kept. A text of nothing but such blanks counts as empty: it is refused, except as the caption of a file that is being sent, which then goes out without one. An edit that leaves a caption with such blanks alone is refused before the request; whether Telegram would have removed the caption was not checked. In `plain` the text is sent as written.

### MarkdownV2 and HTML

`parseMode: "markdownv2"` and `parseMode: "html"` follow the [formatting options of the Bot API](https://core.telegram.org/bots/api#formatting-options), so text written for a bot can be sent unchanged, unless it holds something the Bot API takes and this server refuses, as described below. Apart from the syntax, they differ from `commonmark` in this:

- They are exact and unforgiving. A text with a mistake is refused before the request, with an error such as `markdownv2: line 1, column 5: the character "." is reserved here: write \. to send it`. Columns count characters. `commonmark` is forgiving: what it does not recognize goes out as text, within its known limitations, listed at the end of this page.
- Formatting nests to any depth, where `commonmark` drops the inner one of `**bold *italic***`.
- They add expandable quotes, mentions of users by ID and dates. In `commonmark`, a link to `tg://user?id=…` stays a link.

Both take the source limit above and the rules on what may stand inside what: bold, italic, underline, strikethrough and spoiler hold each other and stand inside anything but code and dates; a link and a custom emoji hold no link, custom emoji, code, quote or date; a quote holds no quote; code and dates hold nothing, except that `<pre>` and `<code>` pair up in `html`. Where a text breaks these rules, the Bot API sends it without some of its formatting; this server refuses the text. Code or a date inside bold, italic, underline or strikethrough is allowed and splits that style in two, as in the Bot API, so `entitiesParsed` can be higher than the number of spans written. Inside a spoiler it is refused: the Bot API splits the spoiler too and shows the code or the date to everyone. Write the spoiler without code, or the code without a spoiler.

The Bot API runs on TDLib, and what its documentation leaves open follows the TDLib source. In both modes:

- An address without a scheme gets `http://`, the ASCII letters of the scheme and the host are put in lower case, and an address without a path gets a `/`: `example.com?a=b` is sent as `http://example.com/?a=b`. The exception is a `tg` or `ton` address with parameters, so `tg://resolve?domain=example` stays as it is. The schemes are `http`, `https`, `tg`, `ton` and `tonsite`, and the host of a web or `tonsite` address needs a dot unless it is an IPv6 address, as in `https://[2001:db8::1]/`. An address TDLib would not take is refused, where the Bot API sends the text without the link. An address without `://` that has an `@` before its first `/`, `?` or `#` is refused too, where the Bot API makes it a link to a website with a login: so `mailto:a@example.com` and `a@example.com` are refused, and `https://a@example.com/` is sent as it is. Write an e-mail address as text, without a link: Telegram links it on its own.
- A link without an address, `[example\.com]` in `markdownv2` or `<a>example.com</a>` in `html`, takes its text for one.
- A link to `tg://user?id=123456789` mentions that user, by ID and without a username. Telegram needs the user's access hash for it, which this server looks up as it does for a [numeric peer](peers.md). A user who is not a contact and has no chat with this account cannot be mentioned until the server has seen them, for example in a list from `tg_groups_members_list`; until then the text is refused with an error that names the ID. A link to `tg://user` without a valid ID is refused too. With `TELEGRAM_ALLOWED_PEERS` set, a mention of a user who is not on the list is refused. In a checklist a mention is refused like any other link.
- The emoji of a custom emoji is held to the [placeholder rules](#custom-emoji) of `commonmark`, except that it cannot be left empty.
- A link, a custom emoji or a date around no text is refused. So is a spoiler around no text or around blanks alone, which are spaces of any width, the no-break space included, tabs and line breaks, but not zero-width characters: it hides nothing, and is mostly a sign of marks written twice around a text that should be hidden. Any other formatting around no text disappears, except an expandable quote in `markdownv2`, which is [refused](#markdownv2).
- Carriage returns are removed from the text after the markup is read, so in `markdownv2` one can keep two markers apart, like the empty bold does. In a link's address, and in a text that stands for one, a carriage return counts as a part of it, except that blanks at the end of a path are dropped.

A date carries a unix time, and its format tells the reader's client how to show it: either `r`, for a relative time, or up to three letters in this order: `w` for the day of the week, `d` or `D` for a short or a long date, `t` or `T` for a short or a long time. Without a format the text itself is shown. The unix time has to be positive. On reading, a date is an entity of the type `date_time` with `unixTime` and `dateTimeFormat`, and a mention by ID one of the type `mention_name` with `userId`. An expandable quote reads back as a plain `blockquote`.

Telegram documents limits on dates that this server does not check: the text of a date may be at most 31 UTF-16 code units long with a format and 127 without one, and its time at most 1098 days ahead. What happens to a date beyond them was not observed.

What the parsers produce is checked against the published documentation and the TDLib source. The following was also seen on a live account on 2026-12-27, in messages sent to Saved Messages and read back:

- `*b* _i_ __u__ ~s~ ||h||` in `markdownv2` was stored with all five kinds of formatting, and `<b>a <code>c</code> d</b>` in `html` as bold, code and bold, with `entitiesParsed` 3.
- A date in `html` kept its time and its format, and a `markdownv2` mention by ID of the account itself kept the ID.
- An expandable quote of two lines in `markdownv2` was stored as one quote.
- Telegram joined two italics with nothing between them: `_a_`, a carriage return and `_b_` in `markdownv2` became one italic over `ab`, with `entitiesParsed` 1. So `entitiesParsed` can also be lower than the number of spans written.
- In `html`, `&lt;b&gt; &amp;` arrived as `<b> &`, and `&amp;` in the address of a link as `&`.

A draft set in `html` kept its italic, and one with an expandable quote and a date was stored with a `blockquote` and a `date_time`. A checklist task reworded in `html` kept its bold. A `markdownv2` mention by ID of another user, sent to that user in a private chat, was stored as a `mention_name` with the user's ID. Not observed: a date, an expandable quote or a mention by ID in a caption, a mention by ID in a draft, a date in a checklist, and what Telegram does with a mention in a chat the user is not in. Compare `entitiesParsed` with what was written, or read the message back.

#### MarkdownV2

All of its syntax, in one message that parses as it stands. Before sending it, put the ID of a user this account knows in the mention:

````text
*bold*, _italic_, __underline__, ~strikethrough~, ||spoiler||
*bold _italic bold ~italic bold strikethrough~_*
[link](https://example.com/)
[mention of a user](tg://user?id=123456789)
![👍](tg://emoji?id=5368324170671202286)
![22:45 tomorrow](tg://time?unix=1647531900&format=wDT)
`inline code`
```
code block
```
```python
code block in Python
```
>quote
>its last line

>expandable quote
>its last line||
````

- Any character with a code from 1 to 126, which is every printable ASCII character, may have a `\` before it, and is then sent as it is. In text, each of ``_*[]()~`>#+-=|{}.!`` needs one unless it is markup, and so does a `\` that should be sent: `C:\dir` arrives as `C:dir`, and `C:\\dir` as `C:\dir`.
- Inside code, only `` ` `` and `\` need one. In the address of a link, only `)` and `\` do.
- `__` is always read as underline. Where italic ends right before underline does, put an empty bold between them: `___italic underline_**__`.
- A quote starts with a `>` at the start of a line, where any more of them right behind it are dropped, and ends at the first line without one. A line break inside code or an address does not end it, and a `>` behind that break is a part of the code or the address; neither does a line break behind a `\`. The line break at its end is a part of the quote, unless the message ends there. A `||` at its very end makes it expandable. Formatting opened in a quote has to close in it.
- A `||` at the very end of a quote hides nothing unless a spoiler is already open there: it only makes the quote expandable. In `>SECRET||` the text is sent readable. Begin a spoiler in front of its text, on the same line, as in `>||SECRET||`. Two forms that the Bot API takes are refused here: an empty spoiler, as in `||||SECRET||||`, and an expandable quote without text, such as a line that holds `>||` alone. Blanks do not count as text in either.
- An image is a custom emoji or a date, nothing else. Without the `!`, `[👍](tg://emoji?id=5368324170671202286)` is an ordinary link.
- The word right behind the opening fence is the language, when a space, a tab or a line break follows it. A line break right behind it, or right behind the fence when there is no language, is dropped.

#### HTML

All of its tags, in one message that parses as it stands. Before sending it, put the ID of a user this account knows in the mention:

```html
<b>bold</b>, <strong>bold</strong>
<i>italic</i>, <em>italic</em>
<u>underline</u>, <ins>underline</ins>
<s>strikethrough</s>, <strike>strikethrough</strike>, <del>strikethrough</del>
<tg-spoiler>spoiler</tg-spoiler>, <span class="tg-spoiler">spoiler</span>
<b>bold <i>italic bold <s>italic bold strikethrough</s></i></b>
<a href="https://example.com/">link</a>
<a href="tg://user?id=123456789">mention of a user</a>
<tg-emoji emoji-id="5368324170671202286">👍</tg-emoji>
<tg-time unix="1647531900" format="wDT">22:45 tomorrow</tg-time>
<code>inline code</code>
<pre>code block</pre>
<pre><code class="language-python">code block in Python</code></pre>
<blockquote>quote</blockquote>
<blockquote expandable>expandable quote</blockquote>
```

- Any other tag is refused, `<br>`, `<p>` and `<span>` of another class included. A line break is written as a line break.
- `<` has to be written as `&lt;`. The named entities are `&lt;`, `&gt;`, `&amp;` and `&quot;`; numeric ones such as `&#128077;` and `&#x1F44D;` work too, up to nine characters before the semicolon, except half of a surrogate pair, which is refused. End every entity with its semicolon: without it, a letter or digit right behind can be read as part of the entity, so `&ltb` is sent as written and `&#605` is one character, not `<5`. When anything else follows, it is still decoded, in an address too: there `&lt=5` stands for `<=5`, and the parameter is written `&amp;lt=5`. Any other `&` is sent as written, so `AT&T` and `&nbsp;` stay as they are.
- Tag names are read in any case, attribute names in lower case only. An attribute the tag does not have is ignored. A value may stand without quotes when it holds only letters, digits, periods and hyphens, but then it is put in lower case, so `format=wDT` is read as `wdt`: write the quotes.
- Every tag has to be closed, the last one opened first. `</>` closes the last one opened, whatever it is.
- A language is taken from `<code>` only when it stands alone inside `<pre>`, or around it.

### Custom Emoji

In the `commonmark` and `markdownv2` modes a custom emoji is written as an image whose target is the emoji's document id. The rest of this section is about `commonmark`; `html` has a [tag](#html) for it:

```text
Deployed ![🤖](tg://emoji?id=5384247740446315685) and done
```

The text goes out as `Deployed 🤖 and done` with a `custom_emoji` entity over the `🤖`, and reads back with the same id in `customEmojiId`, a decimal string because the id does not fit the numbers of a client that parses JSON numbers as `float64`. It works wherever text is parsed: `tg_messages_send`, `tg_messages_edit`, `tg_drafts_set`, the captions of `tg_messages_send_file` and `tg_media_send_album`, and the title and the tasks in `tg_checklists_create`, `tg_checklists_add_tasks` and `tg_checklists_edit`.

The id is the `id` that `tg_stickers_get_set` returns in `stickers` for each entry of a custom emoji pack, which is a sticker set and is read by its short name. `tg_stickers_search` with `type: "custom_emoji"` finds packs by keyword, and `tg_stickers_list_sets` with the same `type` lists the ones this account has installed or, with `source: "featured"`, the ones Telegram features; both return that short name as `name`. The text output shows the same number as `fileID`. The `emoji` next to each id is the one the pack's author assigned to it.

`tg_custom_emoji_search` finds single custom emoji without going through a pack: `query` takes keywords, `emoji` takes one or more plain emoji separated by spaces, and at least one of the two is required. On an account without Premium a search by keyword returned results on 2026-12-27 and one by `emoji` returned none; why was not looked into, so try a keyword when `emoji` finds nothing. The results are in `customEmoji`, in the same shape as the entries of a pack. When the result carries `nextOffset`, pass it back as `offset` to get the next page.

`tg_custom_emoji_get` goes the other way: `ids` takes up to 200 custom emoji ids as decimal strings, and each result says which plain emoji it stands for. Ids Telegram returned no custom emoji for are listed in `notFound`, and so is the id of an ordinary sticker. A result names its pack in `packName` only when Telegram's reply refers to the pack by its short name; when it refers to the pack by number, no name is given, and the tool neither sends a second request to find one nor returns the number. The custom emoji that `tg_custom_emoji_search` and `tg_stickers_get_set` return carry `packName` under the same rule.

The emoji between the brackets is the placeholder: what a client that cannot draw the custom emoji shows, and what a notification preview prints. The rules for it were observed on a live account (2026-12), in Saved Messages:

- It must be exactly one emoji. Telegram's documentation says the entity "must wrap exactly one regular emoji", and the server enforced that silently: a letter, a word and two emoji in a row each arrived as bare text, the send succeeded, and `entitiesParsed` did not count them. A placeholder that holds a letter, a space, ASCII text or markup is therefore rejected before the request, with exceptions for the emoji that contain such characters, `ℹ️` and keycaps such as `1️⃣`. A complete `[text](url)` link between the brackets is not refused: it is sent as that link, and the characters around it as text. Telling one emoji from two is left to Telegram.
- It does not have to be the emoji the pack assigns. The documentation asks for that one, but an unrelated emoji kept its entity.
- An empty placeholder, `![](tg://emoji?id=…)`, is sent as `🙂`: Telegram rejects an entity of zero length.

A custom emoji cannot be part of a link's text: `[![🤖](tg://emoji?id=…) docs](https://example.com)` is rejected before the request, because the Bot API's nesting rules let neither contain the other. Put the emoji before or after the link.

A link to a custom emoji, the same spelling without the `!` or with the `!` escaped, is rejected too: `tg://emoji` means nothing outside an image. To show the spelling itself, escape the bracket, as in `!\[🤖](tg://emoji?id=…)`, or put it in a code span.

An id that is not a positive decimal number is rejected before the request. A well-formed id that names no custom emoji fails the whole send with Telegram's `DOCUMENT_INVALID`.

Telegram limits how many custom emoji one message may carry and publishes the number in its client configuration as `message_animated_emoji_max`; the example in its documentation says 100. This server does not check the limit, and what happens to a message above it was not observed.

Custom emoji are a Telegram Premium feature, apart from those a pack offers to everyone. Telegram drops one sent by an account that may not use it, without an error: on 2026-12-27 a custom emoji that is not `free`, sent to a private chat by an account without Premium in `commonmark`, `markdownv2` and `html`, arrived as the plain emoji with no entity. `entitiesParsed` was 0, also for an edit of that message, with the same text or another. `entitiesParsed` is the check: every custom emoji that survived counts as one, so a result lower than the number of spans written means some were dropped. When the reply does not list the entities or cannot be read, custom emoji are left out of the count because nothing confirms them. The same goes for an edit that Telegram answers with `MESSAGE_NOT_MODIFIED`. In those cases a lower count does not mean one was dropped. Reading the message back shows what it carries.

Each entry of a custom emoji pack, and each result of `tg_custom_emoji_search` and `tg_custom_emoji_get`, carries `free`, Telegram's own flag for whether non-Premium users can send it. It repeats what Telegram says about the emoji and does not promise that a send succeeds; this server does not refuse a send because of it. When Telegram answers a request with `PREMIUM_ACCOUNT_REQUIRED`, the error says that the action is only available to accounts with Telegram Premium.

Reactions spell a custom emoji differently, as `custom:<document_id>` — see [Reactions](reactions.md).

### Links

The target of a `[text](url)` link may contain parentheses as long as they balance: `[docs](https://example.com/x_(y))` links to `https://example.com/x_(y)`, and so does the same link with a backslash before either parenthesis of the pair. When they do not balance, or whitespace stands between the first `)` and the one that would balance, the target ends at the first `)`; write a lone parenthesis as `%28` or `%29`, or put the target in angle brackets. A lone closing one can also be written as `\)` when the target is a URL with `://` before it; in any other target the backslash is taken as part of it, so that a path such as `C:\dir\` can end a link.

A target may stand in angle brackets, which are not sent: `[docs](<https://example.com/a b)c>)` links to `https://example.com/a b)c`. With two or more `||` between the parentheses the brackets, like the quotes of a title, do not protect a `)`: the target ends there, so that the text of a spoiler does not end up in the address. A title in double or single quotes after the target, as in `[docs](https://example.com "Title")`, is dropped, because a Telegram link has no place for one. A title in parentheses is not recognized and stays in the target, so that a file name such as `report (1)` works.

A target that has an `@` before its first `/`, `?` or `#` is refused before the request, as in [`markdownv2` and `html`](#markdownv2-and-html), so `[mail](mailto:a@example.com)` and `[mail](a@example.com)` are refused. On a live account such links arrived as their text alone, without an error. Write an e-mail address as text, without a link: Telegram links it on its own. For a web address with a login, put `https://` in front: `[site](https://a@example.com/)` is not refused. Unlike those two modes, `commonmark` does not check whether any other web address is one Telegram takes. An address in angle brackets without a text, `<mailto:a@example.com>`, is not refused either: it is sent as the text `mailto:a@example.com`. On a live account on 2026-12-27 Telegram dropped that link and marked `a@example.com` as an `email` on its own, so `entitiesParsed` was 0 and the text needs no correction. Such an address is left out of the count too when the reply does not list the entities or cannot be read, and for an edit that Telegram answers with `MESSAGE_NOT_MODIFIED`.

A line break between the parentheses makes it no link, and so does a code block there: the brackets are sent as text and the block as a block.

Bold, italic, underline, strikethrough and spoiler work inside the text of a link: `[**docs** page](https://example.com)` is sent as a link over `docs page` with `docs` in bold. A pair has to open and close inside the brackets. A marker counts there only when it touches the text it formats, so `[2 * 3 * 4](https://example.com)` keeps its asterisks, and it does not count between a letter or digit outside the pair and punctuation inside it: `[v2**(beta)**](https://example.com)` is sent as written, as CommonMark has it. The search for the closing marker stops at the first one of the same kind, even one that does not count, so `[*2 * 3 = 6*](https://example.com)` is sent as written too; escape the inner asterisk to get the italic.

### Inline code

Inline code ends at the next run of as many backticks as it began with, so code that holds a single backtick is written between two: ``` ``a ` b`` ```. To begin or end such code with a backtick, put a space there: when there is a space on both sides, one is dropped from each. Code between single backticks keeps its spaces, and a backslash before a backtick inside it keeps the code open; both characters are sent.

Code inside a spoiler is refused before the request, as in `markdownv2` and `html`: Telegram stores the spoiler split around the code, and everyone reads the code. On a live account on 2026-12-27, ``||probe `c` tail||`` was stored as a spoiler, the code outside of it and another spoiler. A code block inside a spoiler is refused too; what Telegram does with one was not observed. Write the spoiler without code, or the code without a spoiler. Two `||` that hide nothing can make a spoiler around code as well, as in ``a || run `b` || c``: write them as `\|\|`. Code around a whole spoiler, such as `` `a ||b|| c` ``, is code and is sent. The check sees only what the parser takes for code; a `||` inside the backticks can still end the spoiler, see the limitations at the end of this page.

### Code blocks

A fence is a run of three or more backticks or tildes. The block ends at the next run of the same character that is at least as long, so a block fenced with four backticks can show one fenced with three, and backticks do not end a tilde block. A fence that nothing closes does not start a block.

The indentation of a fenced block is not part of the code: in a list item, the spaces before the opening fence are dropped from the message and removed from the lines of the block. Lines indented further keep the difference. When the fence stands on the line of a list marker, such as `-` or `1.`, the marker stays in the message and the lines lose up to as many spaces as everything before the fence takes up: the marker, its own indentation and the spaces after it. This applies to a fence with nothing but whitespace, or nothing but list markers and spaces, before it on its line, after a quote prefix if there is one; a block opened behind other text keeps the indentation of its lines. Whitespace before a closing fence that stands on its own line is dropped too.

A line indented by four spaces that holds a fenced block after other text is not an indented code block: the rest of the line is sent as ordinary text, and markup in it is parsed.

Windows line endings (CRLF) are read as line feeds, in code and outside it.

## Messages as Markdown

`tg_messages_list`, `tg_messages_get`, `tg_messages_context`, `tg_messages_search` and `tg_messages_search_global` accept an optional `includeMarkdown` (default `false`). With it on, a message carries `textMarkdown`: its `text` with the formatting from its `entities` written as `commonmark` source. Pass that to a tool that takes [`parseMode`](#parse-mode) with `parseMode: "commonmark"`, and it is parsed into the same text with the same formatting; `markdownv2` and `html` have another syntax and do not read it that way. The checklist tools take [less formatting](#writing-checklists) than that and refuse the rest. A message in `messages[]` then looks like this:

```json
{
  "text": "Run a*b now",
  "entities": [{"type": "code", "offset": 4, "length": 3}],
  "textMarkdown": "Run `a*b` now"
}
```

Characters of the text that could be read as markup are escaped, so `2 * 3` becomes `2 \* 3`, also where the parser would have left them alone. Links, mentions and hashtags that Telegram finds on its own are not formatting: they stay plain text in `textMarkdown`, and Telegram looks for them again when the text is sent.

The server parses every `textMarkdown` before returning it and compares the result with the message. When anything differs, **the field is absent**; read `text` and `entities` then. An absent field therefore does not mean that the message has no formatting. A message without text has no `textMarkdown` either. For any other, the reason is usually one of these:

- Formatting that `commonmark` has no syntax for: a mention of a user by ID (`mention_name`), a date (`date_time`), a collapsed quote, and any kind that `entities` does not show.
- A link to an address that `commonmark` [refuses](#links), such as an e-mail address.
- Formatting entities that overlap without one containing the other, unless one of them is a quote.
- A quote that does not cover whole lines, and two quotes on consecutive lines.
- Code inside a spoiler, and two or more spoilers of which one has a blank at its edge or touches a word on the outside: with three or more `||` in the source, `commonmark` takes none like that. That is also the form in which Telegram stores a spoiler with code in it.
- Formatting inside inline code or a code block, except a quote over whole lines of inline code.
- Formatting that the parser could read in another way next to the characters or the markup around it. Examples are bold right after bold, an underline that begins in the middle of a word, and inline code inside the text of a link. Not every message like these is affected.
- A message with more than 200 formatting entities or with more than 10 inside each other, not counting a quote, and one whose source would be longer than the parser accepts. The first two limits keep the time a read takes in check.

On a live account on 2026-12-27, a message with bold, italic, underline, strikethrough, a spoiler, inline code, a link and a quote was read with `includeMarkdown`, and its `textMarkdown`, sent back as `commonmark`, gave the same text with the same eight entities. A message with a date and one with a collapsed quote came back without the field.

`textMarkdown` covers `text` and nothing else. The title and the tasks of a [checklist](#checklists), the words of a [service message](#service-messages), a poll and the text in `replyToMessage` do not have it. It costs no request to Telegram, only the time to write and parse each message. The text `output` is the same with and without it, and with `format: "text"` the parameter does nothing, because that shape has no `messages`. [Events](events.md) and the [chat messages resource](resources.md#resources) never carry it, because a caller has no parameter there to ask for it.

## Markdown — Known Limitations

The CommonMark subset supported via `parseMode: "commonmark"` covers most everyday formatting, but a handful of CommonMark spec features are intentionally not implemented. The first three are captured as commented-out tests in `internal/telegram/markdown_audit_test.go`, ready to be unblocked when work begins; tests in the same directory pin what is sent for the rest.

- **Nested blockquotes** (`> > x`). The inner `>` is treated as literal content of the outer blockquote rather than producing a nested level, in a fenced block inside the quote too. Telegram renders any depth of `>` as a single quote bar visually, so the practical loss is minor.
- **Nested emphasis** (`**bold *italic***`). The inner italic is dropped and its asterisks are kept as literal characters. The other way round, `*a **b***`, works. Implementing the full delimiter-run algorithm from CommonMark §6.4 would be a rewrite of the inline parser.
- **Hard line breaks via two trailing spaces** (CommonMark §6.7). Telegram has no break entity; a plain `\n` already renders as a line break. Stripping the trailing whitespace would be silent data corruption when the user did not intend a hard break, so the spaces are sent as they are, except at the end of the message. The other form, a `\` at the end of a line, gives the line break: the backslash is dropped like any other escape.
- **Inline code and autolinks inside a link text**. ``[`name`](https://example.com)`` is sent as a link over `name` with its backticks, and `[<https://example.com>](https://example.org)` keeps its angle brackets: the Bot API's nesting rules let a link contain neither code nor another link. Both are plain text there, so a backslash in them is read as an escape and dropped.
- **Blanks to fill in**. A run of four or more underscores opens nothing, so `name: _____ date: _____` goes out as written. Shorter blanks are read as markers: `name: ___ date: ___` goes out as `name: _ date: _` with an underline. An opening `_` or `__` before a blank can close on the blank, even when its own closing marker follows: `_Name: _____ (print)_` goes out as `Name: ____ (print)_` with `Name:` in italics, and `__Name: _____ (print)__` as `Name: ___ (print)__` with `Name:` underlined. In these cases escape the underscores of the blank (`\_\_\_`).
- **A loose `||` beside a spoiler**. Write a spoiler as `||text||`, with no blank right inside the bars, and every `||` that hides nothing as `\|\|`. Two `||` with a text between them make a spoiler, whatever was meant: `a || b || c` hides ` b `, and `**a || b** and **c || d**` hides ` b and c ` and is bold from end to end. Backticks around a loose one work as well, but only if no other `||` stands before them: ``a || use `b || c` `` loses the code and hides `` use `b ``, and ``a \|\| use `b || c` `` keeps it. Inside a spoiler write `\|\|`, and not in backticks or in an address: `||use x\|\|y here||` hides all of it.

  With three or more `||` outside of code, links and addresses, a guess could send hidden text readable, so the server does not guess. It takes pairs out of them: two `||` next to each other, with no blank at the edges of the text between them and no letter or digit right outside. If there is exactly one way to do that and leave no more than one `||`, the pairs are spoilers and the one left is text. `a || b ||secret||` hides `secret`. Otherwise the message is refused before the request, and the error says how to write it: `a || b ||secret|| c || d` has two `||` too many, and in `|| one || and || two ||` the blanks inside the bars leave no pair. A text such as `||secret ||, b||` is refused too: the comma behind the second `||` makes it look like the end of a spoiler and not like the start of one.

  A letter right outside does not count if its script puts no blanks between words, so `是||a||和||b||。` hides both. These are the scripts: Han, for Chinese and Japanese; Hiragana and Katakana, for Japanese, with the sound mark `ー` and its half-width form `ｰ`, which Unicode counts to neither of the two; and Thai, Lao, Khmer and Myanmar, whose lines need a dictionary to be broken ([UAX #14](https://www.unicode.org/reports/tr14/#SA), class SA). The rarer scripts of that class are left out, and so is Korean, which has blanks. The price is that a `||` right next to such a letter can be paired with the wrong one, and one letter is enough: `||密secret码||s -||` hides `s -` and sends `密secret码` readable, and `甲||乙||秘密||丙||丁` hides `乙` and `丙` and sends `秘密` readable.

  Other texts can also be read in one way only and still not in the one that was meant, when a loose `||` touches the text on one side: `a ||b (||"secret"||) d|| e` hides what stands around `secret`.

  Spoilers are paired before `*`, `_` and `~`, so one of these that opens on one side of a spoiler's edge and closes on the other stays as written: `2 * 3 ||5 * 7||` hides `5 * 7`. A pair around the whole spoiler works, and inline code around one shows it as code. Inline code, links and addresses in angle brackets that open before a spoiler and close inside it open it up: ``a ` b ||c ` d||`` sends the `c` as code. A backtick or bracket inside the spoiler that has its other half behind it is read as text in most cases, so ``||it`s here|| it`s`` hides `` it`s here ``; escape it to be sure (`` \` ``). A code block is read before the spoilers, so one that begins inside a spoiler and ends behind it takes the closing `||` with it, and nothing is hidden.
- **An unpaired `*` before another list item**. The search for the closing `*` does not stop at the end of an item: `* 5*x one` followed by `* 5*x two` goes out as `* 5x one` and `* 5x two`, with an italic from the first `x` to the second `5`. Lists written with `-` do the same. Put globs and products in backticks or escape the asterisk (`\*.go`).
- **Underscores next to a letter or digit**. `_` and `__` open nothing after a letter or digit of any script and close nothing before one, so text written without spaces, such as Chinese or Japanese, needs `*` and `**`, which work inside it. An italic whose text holds an identifier is not found: `_a_b c_` goes out as written. Write the outer pair with asterisks around an identifier: `*a_b c*`.
