# Live pages

Try an agent's prototype in [Collab](dashboard-terminals.md). Draw an arrow
where a button should go and watch the agent try the change before it edits
a file. **The agent can read what you type on the page**, so use test data.

## Showing a page

Try a small site or a server the agent already started.

In the dashboard:

1. Ask the agent to show the checkout page. Click **Open** on the notification
   or find the shared page in **Collab**.
2. Check the agent, worktree and source above the page. Use sample data
   for the form.
3. Choose **Interact** to use the page and **Draw** to [mark the change](#drawing-on-top).

![Find the checkout preview and switch from interacting to drawing](assets/read-preview.png)

> **You, to the Steward:**
> **“Ask the agent working on checkout to show me a private preview named
> checkout. Use sample orders and show the built folder so it works on my phone.”**

<details markdown="1">
<summary>With commands</summary>

Run this in the agent's session after building the checkout site.
`--private` keeps other agents out of the preview.
An agent with one group automatically shares the page there if you omit
this flag. For a folder, check that every file in it is safe to show.

```bash
tclaude agent show ./dist --name checkout --private
```

</details>

Showing the same name again updates the open preview. Saving a static file
reloads it. If you see **Retry**, check that the server still answers or that
the agent can still read the files. See [Page sources](#page-sources).

When you're done, close it from the dashboard or run
`tclaude agent page close checkout`. To check for a saved copy use
`tclaude agent page ls --all`. Deleting a page permanently removes its marks and patches. Use `tclaude agent page rm checkout` only after you've
kept everything you need.

### Sharing a page with the group

An agent with one group shares there by default. With several groups, name
one explicitly. Check the audience printed by `show` before adding notes.
Changing the audience removes previous marks. Lock the preview under **Resources**
to stop agents replacing or adopting it. A member with lock rights can still
change the lock.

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
removal and resetting patches. Check [Diagnostics → Access](dashboard-access.md) for denies.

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

![Mark the shipping fields and review the note before sending](assets/page-note.png)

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
frame URL out of screenshots, logs and chat. If it leaks, **close the page**.
Show it again to get a new token. Reloading alone keeps the address.
The remote-access listener also requires a client certificate.

### Viewing pages from another machine

Open the dashboard on the second device. A `*.ui.localhost` link points back
to the device opening it. For remote viewing, use a DNS name or IPv4 address
for the dashboard. Bare IPv6 addresses cannot load the frame.

<details markdown="1">
<summary>When the HTML loads but the JavaScript or styles are missing</summary>

Read the base path printed by `tclaude agent show`. A dev server that uses
absolute paths needs the remote prefix. For Vite, replace the placeholder
locally and keep the token private.

```bash
vite --base /p/TOKEN/
```

Show the server again with the same name at `:5173/p/TOKEN/`. The token stays
valid while the page keeps the same kind of source. Use relative asset paths
for a static build. With a reverse proxy, preserve the dashboard's `Host`
header and check that redirects stay under that prefix.

Check redirects and remove dot segments from the start path.

</details>

### Behind a login of your own

If Cloudflare Access or another proxy asks the frame to log in, ask for
a static build. The dashboard can fetch the files with your session and put
them together into one document. If your login expired, reload the dashboard.

Bundle scripts, fonts and images locally. Runtime requests such as `fetch`,
dynamic imports and nested frames fail in this view. Read the line under
the page for skipped assets. For a dev server use the daemon's own machine
or a VPN.

In the dashboard:

1. Open the preview in **Collab**. Click the pencil beside its title.
2. Check that agents have read access during review. Click again to restore normal editing permissions.

![Switch a preview to read-only and back](assets/focus-lock.png)

> **You, to the Steward:**
> **“Check who can still edit the checkout preview during review.”**

## Page sources

The agent can serve static files from its worktree or point to its own
HTTP server on loopback. Keep the source small and bundle the assets locally.
A site that relies on another host, cookies or external fonts can look broken
inside the frame.

| If you have | Show | If it fails |
|---|---|---|
| A self-contained mockup | `./mock.html` | For separate styles and images, serve the folder |
| A static site | `./dist` | Check for `index.html` and relative asset paths |
| A running app | `:5173/cart` | Have the agent start its own server on `127.0.0.1` and check the port |

Keep files in the agent's startup directory. Hidden paths and symlinks are
refused. For a single file, keep its styles and scripts inline.
The daemon checks the server belongs to the agent on each connection.
A server listening only on `::1` or one started by another user can fail that
check. Try an HTTP server started from the agent’s terminal on `127.0.0.1`.

## The stage: how a page is kept away from the dashboard

Hover over **sandboxed** for the rules. Page scripts run in a frame that
keeps dashboard cookies, storage and API access separate. Pop-ups, downloads,
navigation outside the preview and external requests can fail. Check the
message below the frame and bundle missing resources.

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

A snapshot loads a new copy in Chrome at the last viewport and scroll
position with the latest marks. Unsaved form input may differ.
Use `--no-marks` for a clean copy. Install Chrome or Chromium on the host.
If needed, set `TCLAUDE_CHROME` to the browser executable. For a DOM read,
ask the operator to keep the preview open.

If static files appear but reads fail, check the sandbox. Without a verified
view of those files, the agent receives your marks and note but loses DOM
details and snapshot access. Try a server started by the agent. Keep your
sandbox enabled.

## Live patches for the agent

Patches change what everyone looking at the page sees. Tell the operator
what you plan to try first.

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
omit the number to clear all patches after review. Check before resetting, as changes affect every open view.
Saved group pages can bring patches back on reopen. Verify the header says **source** and
test the real build again.
