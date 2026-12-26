# Shared Folders

A chat folder can be shared by an invite link, `t.me/addlist/<slug>`. Whoever opens it gets the folder and joins the chats they pick from it.

## Sharing a Folder

`tg_folders_invite_link_create` takes a `folderId` and the `peers` to share, and returns the link. Name every chat yourself: whoever holds the link can see and join the chats it shares, private ones included, so the tool does not share a whole folder by default. `tg_folders_invite_link_list` lists a folder's links, `tg_folders_invite_link_edit` changes a link's name or its chats without changing the link, and `tg_folders_invite_link_revoke` stops anyone new from joining through it.

- Only channels and supergroups can be shared. They must be public, or your account must be allowed to manage their invite links.
- A basic group is refused and nothing is shared. Telegram would convert it to a supergroup to share it, and that cannot be undone. Run `tg_groups_upgrade` first if you want that.
- Creating a link turns the folder into a shared one, marked `shared` in `tg_folders_list`. A shared folder lists its chats one by one: no rules such as "all channels" and no excluded chats.
- A revoke first looks for the link in the folder's own list, so a mistyped link is an error and never reads as revoked. Revoking a link a second time is the same error.
- Edit and revoke take the whole link or its slug alone, and send Telegram the slug. A live account accepted that for both.
- Revoking the last link of a folder left the folder in place and no longer shared on a live account. A folder that is not shared lists no links; an ID you have no folder for is an error.

## Joining a Folder

`tg_folders_invite_check` shows what a link shares without joining anything. `missing` holds the chats not taken from the link yet, `already` the ones that were, and `folderId` is present once your account has the folder. A chat with `accessible: false` is one Telegram reports as closed to your account, or does not describe.

`tg_folders_join_invite` takes the link and the `peers` to join. Each one must be a chat the link shares, and not one marked `accessible: false`; otherwise the call is refused and nothing is joined. If your account already has the folder, the same call adds chats to it, so checking the link again is how you find chats the owner added later. Repeating a join of chats already taken joins nothing and reports the folder, with no error and an empty `joined`. `tg_folders_invite_check` and `tg_folders_join_invite` take the whole link or its slug alone.

The following was seen on a live account with another account's link to a folder of two public channels. Before the join, the check listed both under `missing` with the folder's title and no `folderId`. Joining one of them added the folder, and the result had its ID; the check then listed that channel under `already` and the other under `missing`. Joining the first channel again was answered as already taken, with no error and an empty `joined`. Joining the second through the same link added it to the same folder. The slug alone was accepted in place of the whole link.

If Telegram's reply to a join does not name the new folder, the link is checked again for the ID; if that fails as well, `folderId` is left out and the join still stands.

When a create or a join ends in a connection or server error, this server's own retries leave it alone: a second copy could leave a second link or a second folder. The Telegram client library can still send it again, for example when Telegram resets the session. List the links or check the link to see whether it took effect.

## Leaving a Folder

`tg_folders_leave` deletes a shared folder. Your account stays in its chats, except the ones you name in `leavePeers`, which must be in the folder. Use `tg_folders_delete` for a folder that is not shared.

On a live account, leaving a folder joined through another account's link, with both its channels in `leavePeers`, deleted the folder and left both channels; a check of the link then showed the folder as not joined. Leaving a folder that account had shared itself deleted the folder too, its links then answered `INVITE_SLUG_EXPIRED`, and the chat in it stayed in the dialog list. Leaving a second time is refused, because the folder is no longer there.

## Limits

Telegram limits how many links a folder can have and how many shared folders an account can have; both limits are higher with Telegram Premium. The current values are the `chatlist_invites_limit_*` and `chatlists_joined_limit_*` parameters of its [client configuration](https://core.telegram.org/api/config). When you reach one, the error says which.

## Not Verified

Telegram does not document these points, and they have not been checked against a live account:

- How Telegram refuses a link to a folder with chat-kind rules or excluded chats. The server passes Telegram's error on, with an explanation when it knows the code.
- What Telegram itself answers to a second join, revoke or leave of the same thing. The tools answer those repeats from their own checks.
- What happens to a chat in the link whose admins approve new members. Check the chat itself before relying on having joined it.
