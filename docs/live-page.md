# Live pages

Try an agent's prototype in [Collab](dashboard-terminals.md). Draw an arrow
where a button should go and watch the agent try the change before it edits
a file. **The agent can read what you type on the page**, so use test data.

## Showing a page

Try a small site or a server the agent already started.

In the dashboard:

1. Ask the agent to show the checkout page in Collab.
2. Click **Open** on the notification. Check the agent, worktree and source
   above the page.
3. Try the form, then [mark the change you want](#drawing-on-top).

> **You, to the Steward:**
> **“Ask the agent working on checkout to show me a private preview named
> checkout. Use sample orders and show the built folder so it works on my phone.”**

<details markdown="1">
<summary>With commands</summary>

Run one of these in the agent's session. Use `--private` for a review between
that agent and the operator.

```bash
tclaude agent show ./dist --name checkout --private
tclaude agent show ./mock.html --name checkout --private
tclaude agent show :5173/cart --name checkout --private
```

</details>

Showing the same name again updates the open preview. Saving a static file
reloads it. If you see **Retry**, check that the server still answers or that
the agent can still read the files. See [Page sources](#page-sources).

When you're done, close it from the dashboard or run
`tclaude agent page close checkout`. To check for a saved copy use
`tclaude agent page ls --all`. **Delete permanently removes the saved
marks and patches.** Use `tclaude agent page rm checkout` only after you've
kept everything you need.

### Sharing a page with the group

An agent with one group shares there by default. With several groups, name
one explicitly. Check the audience printed by `show` before adding notes.
Changing the audience removes previous marks.

```bash
tclaude agent show :5173 --name app --group web
tclaude agent page ls
```

A second member can run `tclaude agent page marks agt_1234/app` with the owner
ID from the list. Sharing requires current membership on the same node.

<details markdown="1">
<summary>Who can read or change the preview?</summary>

Group members normally have `groups.pages.read` for marks, snapshots,
DOM reads and patch history, and `groups.pages.patch` for CSS, text,
removal and resetting patches. Check [Access](dashboard-access.md) for denies.

`groups.pages.manage` allows closing the page, running code and applying HTML
or attributes that can contain scripts. A group owner needs this grant too.
Check broad `groups.admin` grants, which include it. A lock blocks takeover.

</details>

### A page the operator creates in a group

For an idea without a prototype, use **Groups → Resources → ＋** to create a
blank page. Draw a form on it, send your marks, then tell a member which page
to read. A blank page has no agent to notify.

For a page named `sketch` in `crew`, the member can build the design and take
over the page with the same marks.

```bash
tclaude agent page marks crew/sketch
tclaude agent show :5173 --adopt crew/sketch
```

Adoption requires `groups.pages.patch`. If the agent already has a page of
that name, close it first. Check for an operator lock if adoption fails.

## In the dashboard

![A Collab page with the agent, worktree and sandbox indicator](assets/live-page-tab.png)

A new page opens in a background tab with a dot. Click the agent's name for
its terminal. Use **View → Open in overlay** to compare both. Choose **File → Reload**
for a fresh view.

**File → Close page** tells the agent and ends access at the old address.
Open **Groups → Resources → Reopen** for a saved group page. Its owner must
still be active in the group and the source available. A private page ends
on close or daemon restart. Ask the agent to show it again. Deleting the
owner removes its saved pages.

### On a phone

Open **Now → Pages** or the agent's **⋯ → Pages**. Tap ⟳ after a change.
Use Back to return to the list. The **⋯** menu can also close the page.
Use a desktop to draw on it.

### Drawing on top

1. Choose **Draw**. Box the field, add an arrow and type “Move this above
   the order total.”
2. Press **Send to agent**. The agent gets the marks, note, location and
   information about what was under the pointer. To send just a note, leave
   the drawing empty.
3. Switch to **Interact** to scroll, click and try the change. Marks stay
   where you drew them.

![Box a field and send an arrow and a note to its author](assets/live-page-draw.png)

The page supplies the element names and text snippets. Check them against
the picture before acting on them.

### Live patches

If the header says **live patch**, use **View → Without live patches** to
compare the original. Toggle again to see the proposed change. Tell the agent
which version to keep and ask it to [edit the source](#live-patches-for-the-agent).
Check the result again after the patch is cleared.

### The page token is the key

Treat the frame address like a password. Anyone with the token and network
access to the regular listener can reach the page until it closes. Keep the
frame URL out of screenshots, logs and chat. If it leaks, **close the page**,
then reopen it to get a new token. Reloading alone keeps the address.

### Viewing pages from another machine

Open the dashboard on the other device and choose the page there. A local
`*.ui.localhost` link points back to the device opening it. Use a DNS name or
IPv4 address for the dashboard. A bare IPv6 address won't work here.

<details markdown="1">
<summary>When the HTML loads but the JavaScript or styles are missing</summary>

Read the base path printed by `tclaude agent show`. A dev server that uses
absolute paths needs the remote prefix. For Vite, use the `--base` path the agent sees. Replace the placeholder
locally and keep the token private.

```bash
vite --base /p/<remote-token>/
```

Show the same name again at the path printed by `show`. The prefix stays
valid while the page keeps the same kind of source.
A static build with relative links needs no server flag. Keep the original `Host` when proxying the dashboard.
If the page is blocked after a redirect, remove `..` from the start path. For a proxy with its own login, see below.

</details>

### Behind a login of your own

If Cloudflare Access or another proxy asks the frame to log in, ask for
a static build. The dashboard can fetch the files with your session and put
them together into one document. If your login expired, reload the dashboard.

Bundle scripts, fonts and images locally. Runtime requests such as `fetch`,
dynamic imports and nested frames fail in this view. Read the line under
the page for skipped assets. For a dev server use the daemon's own machine
or a VPN.

## Page sources

| If you have | Show | If it fails |
|---|---|---|
| A self-contained mockup | `./mock.html` | For separate styles and images, serve the folder |
| A static site | `./dist` | Check for `index.html` and relative asset paths |
| A running app | `:5173/cart` | Have the agent start its own server on `127.0.0.1` and check the port |

Keep files in the agent's startup directory. Hidden paths and symlinks are
refused. For a single file, keep its styles and scripts inline.
The daemon checks the server belongs to the agent. A server listening only
on `::1` or one started by someone else can fail that check.

## The stage: how a page is kept away from the dashboard

Hover over **sandboxed** to see the rules. Page scripts run in
a restricted frame. The dashboard keeps its cookies and API away from them.
Pop-ups, downloads, navigation away from the page and external resources can
fail. Check the message below the frame, bundle any missing assets and try again.

**The agent serving the page can read what you enter.** Group members with
read access can also inspect the page. Use sample credentials and check
the [audience](#sharing-a-page-with-the-group) before you test.

## Marks, snapshots and DOM reads for the agent

Try these from the agent that showed `checkout`. Read the operator's last
note, capture what they circled, then inspect the element.

```bash
tclaude agent page marks checkout
tclaude agent page snapshot checkout -o checkout.png
tclaude agent page dom checkout 'button.pay' --text
```

A snapshot renders the page again in Chrome. It includes the latest marks.
Use `--no-marks` for a clean copy. Use an installed Chrome or Chromium browser.
If detection fails, set `TCLAUDE_CHROME` to the browser executable. DOM reads require an open view. Ask the operator to
open the tab if the agent sees no view.

If static files appear but reads fail, check the sandbox. Without a verified
view of those files, the agent receives your marks and note but loses DOM
details and snapshot access. Try a server started by the agent. Keep your
sandbox enabled.

## Live patches for the agent

Try a larger button and a clearer label in every view of the page.

```bash
tclaude agent page css checkout 'button.pay { font-size: 20px }'
tclaude agent page dom checkout 'button.pay' --set-text 'Pay now'
tclaude agent page patches checkout
```

If a framework redraws the button, the label can revert. CSS survives
re-rendering. `page eval` runs once in one open view and can read page data.
Review scripts before granting permission.

Copy the approved change into the project files. Use
`tclaude agent page patches checkout --reset 2` to remove just patch 2 or
omit the number to clear all patches after review. A saved group page can
bring its patches back on reopen. Verify the header says **source** and
test the real build again.
