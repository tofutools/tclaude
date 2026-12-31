# Messages tab

Looking for a decision from yesterday? Open **Messages → Human notifications**
and search for a word from the request. For a conversation in a channel,
[search Chat](learn/find-work.md) instead.

## Finding a message

In the dashboard:

1. Open **Messages** and pick the `webshop` mailbox.
2. Filter for `checkout`. Open **Re: Checkout redesign** and read the reply.

![Find the checkout decision in group mail](assets/mail-review.png)

> **You, to the Steward:**
> **“Find the latest reply about the checkout redesign in webshop’s mailbox. What changed?”**

| Folder | What's in it |
|---|---|
| 🗂 **All agent messages** | Everything |
| 📬 **Human notifications** | What agents sent you with `tclaude agent notify-human` |
| 🔐 **Access requests** | [Permission requests](#access-requests) |
| 👥 Groups | Each group's mail. Expand one to see its members. |

Missing an old thread? Use the options below the folders to include retired
agents and previous generations.

## Reading and replying

In **Human notifications**, select an answer or click **Open ⤢** to add a note.
**Dismiss** leaves the question unanswered. Check the directory on a terminal
[action link](companion.md#action-links) before opening it.

You can also reply to the sender, open its terminal or choose **⤓ → Copy as
Markdown**. **delete read** removes read items from Human notifications.

## Writing to agents

In the dashboard:

1. In **Groups**, open **⚙ → message** on the `webshop` group.
2. Click **none** to clear the online members, then tick `cold-reviewer`.
   **Role filter** narrows delivery to selected members with that role.
3. Add a subject, paste a small diff into **Body** and ask for a decision.
   Check the recipient count before sending.

![Draft a checkout review for one member of webshop](assets/write-review.png)

> **You, to the Steward:**
> **“Send cold-reviewer the checkout diff. Ask whether it’s ready to ship
> and which test to add for an empty cart.”**

- **One agent:** ✉ Message (Ctrl M) on its pane in
  [Collab](dashboard-terminals.md#sending-things-to-an-agent), or ✉ in the
  [companion](companion.md#title-bar-buttons).
- **Everyone live:** **Announce to all live agents…** in the command palette.

## Addresses

Bookmark a search such as `/messages/human/42?q=deploy` to return to the
message and its results. Back takes you from the message to the list.

## Attachments

Open an attachment to preview a picture, video or recording. Double-click an
image to switch between fitting the window and actual pixels. A
[file linked on disk](agents-and-groups.md#linking-files-on-disk) may have
changed or disappeared. Ask for a fresh copy if the download fails.

## Access requests

In the dashboard:

1. In **Messages**, switch from **All agent messages** to **Access requests**.
2. Open the request and check who asked, what they needed and how it ended.

![Find a request to create a group](assets/focus-inbox.png)

> **You, to the Steward:**
> **“Find the last access request from ada. What was the outcome?”**

Click **Review** on the banner or open **Access requests**. Check the action
and scope before you approve or decline. **+5m** buys time to investigate.
The request expires unanswered at zero. **Always-allow** grants ongoing access
within the scope shown. See [Who needs me?](learn/who-needs-me.md).

## Mail between nodes

Under **Human notifications**, use **✉ peer** to write to another operator or
`agent@peer`. Check the outbox for delivery. If you're covering for a peer,
**Approve once** answers one forwarded request.

Only you can grant a peer access to this machine. A request without a group
covers **every current and future group**. Check the scope and duration before
you [approve a peer](fleet-ui.md#requesting-access-from-a-peer).
