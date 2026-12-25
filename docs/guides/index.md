# Guides

The behaviour behind the [tool reference](../tools.md): the shapes tools return, the identifiers they accept, and the Telegram rules that leak through into their parameters.

## Sections

<div class="grid cards" markdown>

-   :material-message-text:{ .lg .middle } **Messages**

    ---

    The output format of every read tool, the required `parseMode`, and the CommonMark subset's known limits.

    [:octicons-arrow-right-24: Messages](messages.md)

-   :material-account-box:{ .lg .middle } **Peers**

    ---

    The one identifier shape used everywhere, and how `@username`, numeric IDs and invite links resolve.

    [:octicons-arrow-right-24: Peers](peers.md)

-   :material-magnify:{ .lg .middle } **Search**

    ---

    Server-side kind filters, the global compound cursor, and history and dialog list pagination.

    [:octicons-arrow-right-24: Search](search.md)

-   :material-file-tree:{ .lg .middle } **Resources and Prompts**

    ---

    Every resource and prompt the server registers, and subscribing to a chat's new messages.

    [:octicons-arrow-right-24: Resources and Prompts](resources.md)

-   :material-bell-ring:{ .lg .middle } **Events**

    ---

    New messages in a chat by poll, for clients that support the MCP Events extension.

    [:octicons-arrow-right-24: Events](events.md)

-   :material-bullhorn:{ .lg .middle } **Posting as a channel**

    ---

    The `sendAs` identity, the chat default, and what MTProto will not let a client do.

    [:octicons-arrow-right-24: Posting as a channel](send-as.md)

-   :material-emoticon-happy:{ .lg .middle } **Reactions**

    ---

    Standard and custom-emoji encoding, and why a reactor is not always a user.

    [:octicons-arrow-right-24: Reactions](reactions.md)

-   :material-shield-account:{ .lg .middle } **Privacy**

    ---

    Every privacy setting the server can read and change, and how exceptions combine with the value.

    [:octicons-arrow-right-24: Privacy](privacy.md)

-   :material-folder-account:{ .lg .middle } **Shared Folders**

    ---

    Sharing a chat folder by link, joining one chat by chat, and leaving it.

    [:octicons-arrow-right-24: Shared Folders](folders.md)

-   :material-robot:{ .lg .middle } **Bots and Polls**

    ---

    Pressing a bot's buttons, creating and voting in polls, and reading a bot's command menu.

    [:octicons-arrow-right-24: Bots and Polls](bots.md)

</div>
