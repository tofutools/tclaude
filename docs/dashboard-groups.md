# Groups

Find a team, see who's waiting and open the right terminal. If you're new,
[start one agent](learn/start.md). If someone has disappeared, try the
[view filters](#what-view-controls).

![Follow the question mark through webshop to the agent waiting for you](assets/group-glance.png)

To [add a reviewer or a team](learn/use-the-library.md), drag a profile or template from the Library on the right onto a group header.

## The toolbar

Type a group name, agent title, branch or directory into **Filter groups & members**.
Clear the filter before counting the team. If **+ new group** or ⚙ seems to
be missing, check the top of the [library](dashboard-library.md) on the right.

Use **▾ view** to choose columns, **$** for costs and
**search conversations** for [past work](#searching-conversations).

### What ▾ view controls

**show offline** and **show ungrouped** are on by default. The others are off:
**show retired**, **show conversations**, **show replaced generations**,
**show offline scribes** and **show offline stewards**. The last two settings
are independent. A scribe or Steward group with an online member stays visible.
Your choices are saved by the daemon. A group's ⚙ menu
overrides **show offline** for that group: click 💤 to cycle through the tab
default, shown and hidden.

Below them, **Columns** lists what you can hide: ID, State, Process, Last, Age,
CWD, Branch, Role, Task link and Description. ID is off by default. Click a column header to sort.

### Bottom of the page

Check **Ungrouped** for agents without a team. Turn on **show retired** for
old agents or **show conversations** for sessions you can turn into agents.

## Searching conversations

Enter at least three characters in **search conversations**. Try a phrase
from a test failure or the first message of the session. This searches the
current machine. Try a narrower phrase if you hit the time or result limit.

| Match | Next step |
|---|---|
| A past session | **promote** it, then wake it on its new row |
| A retired agent | **reinstate** it |
| An existing agent | **copy id** to identify the conversation |

For posts in a team thread, [search Chat](learn/find-work.md) instead.

![Recover earlier work from Groups](assets/keep-back.png)

## A group

Click the name to expand the team. Hover over the quick options for labels.
Use the group's gear menu to pin them. Start with **Agents** for people and
[Resources](#resources) for their pages, boards and shells. Open
[Task board](taskboard-guide.md) for what comes next or
[Automations](dashboard-automations.md) for scheduled work.

The power buttons on the **Agents** line affect the whole group. **Shut down**
can interrupt work. **Power on** includes agents already offline before the
shutdown. See [Stop and wake a team](learn/stop-and-wake.md).

### The group ⚙ menu

Use **settings…** to set a shared folder or give everyone the same
opening instructions. Use **+ add member** for an existing agent.

![Set a startup brief for a group](assets/team-brief.png)

<details markdown="1">
<summary>All group actions</summary>

| Item | What it does |
|---|---|
| `⚙ settings…` | Name, description, default directory, startup context, spawn profile, saved prompts, sandbox profile, environment, member cap, notifications, remote policy, link |
| `+ add member` | Add an existing agent |
| `⏰ schedule…` | Set up a [cron job](dashboard-automations.md#cron-jobs) for this group |
| `📋 standing orders…` | Set up [standing orders](dashboard-automations.md#standing-orders) |
| `✉ message` | Write to the group, or to some of it |
| `🗂 view messages` | Open the group's folder in [Messages](dashboard-messages.md) |
| `📋 set startup context…` | What every agent joining the group is told |
| `☆ make directory auto-join default` | This group wins when bare `tclaude` finds several groups for the directory (needs a default directory) |
| `🔑 group permissions…` | Grants for every member |
| `⇄ cross-harness spawns…` | This group's harness spawn rules |
| `🔔 notifications: on` | Mute or unmute the group |
| `📱 remote policy: inherit` | The default for new agents: opt-in, deny or inherit. A spawn's own setting still wins. |
| `📌 pin quick options open` | Keep the quick options expanded |
| `rename`, `📂 nest under…`, `⧉ clone…` | Organize the group |
| `⧉ save as template…`, `⤓ export…` | Reuse or move it |
| `🧹 cleanup` | Bulk cleanup for this group |
| `↓ pull repositories…`, `↻ sync repositories…` | [Update its repositories](#pull-or-sync-group-repositories) |
| `🧹 cleanup worktrees…` | [Review and remove worktrees](worktrees.md#dashboard-cleanup-sweep) |
| `🪟 windows…` | Focus or hide its agent windows |
| `🖥 open web terminal` | A shell in the default directory (needs one) |
| `delete group` | Delete it |

</details>

### Drag and drop

Drag a member to move it. Drop a group header onto another to nest it,
or on the edge to reorder. Hold Ctrl (⌘ on Mac) while dragging a header to
clone the group. Check the destination group's permissions before moving an agent.

Dropping an agent on **Retire** interrupts its work. Check its worktree and
unsaved changes before confirming. Drag a queued draft there to discard
it. Drag from **Retired** into a group to bring someone back.

## The member row

Hover over the status dot to check the agent. Clicking it stops a running
agent or wakes an offline one. Read across the row for **State**, **CWD** and
**Branch** before you open a terminal.
If a row looks stale, look for a [refused callback](#badge-glossary).

### The agent ⚙ menu

Open the gear on the agent's own row. To see the same menu while working,
use the gear on its [terminal tab](dashboard-terminals.md#working-with-tabs).

<details markdown="1">
<summary>Find an action by name</summary>

| Group | Items |
|---|---|
| Look | `view messages`, `terminals & windows…`, `summary…` (online agents), `export debug info` |
| Change | `edit`, `make owner` / `revoke owner`, `permissions`, `+ sudo`, `✦ make Steward…`, notify on/off, remote on/off, `📱 Open in Claude app ↗` (Claude Code), `⚡ enable fast mode` (Codex), `⏰ schedule…`, `💰 usage budget…` |
| Restart | `compact` (where the harness can), `reincarnate`, `↻ restart`, `⚠ restart without sandbox` / `🔒 restore sandbox + restart`, `🧩 sandbox implementation / profile…` |
| Send elsewhere | `move to…`, `teleport to…`, `clone to…` (`clone…` without a fleet), `📸 snapshot…`, `⤓ export (PAF)…`, `morph…`, `⌂ recall home…` (when visiting) |
| Remove | In a group: `remove`, `retire`. Ungrouped: `retire`, `delete`. |

</details>

**Export debug info** can include local paths and the launch environment.
Check it for sensitive data before sharing.
For a fresh start, [compare ways to restart](learn/keep-agents-going.md).

### Opening a terminal

- **The focus icon** jumps to the agent's web pane, or its native window when
  **Default terminal** is set to native in
  [Config › Terminals & windows](dashboard-config.md#terminals-windows).
- **The hide icon**, when turned on, detaches a native window. The agent keeps
  running.
- **`terminals & windows…`** gives all four choices: **Open session window**,
  **Open session in browser**, **Shell in its directory** and **Shell in
  browser**.

![Read a running agent's last command](assets/working-terminal.png)

### Badge glossary

Hover over a badge first. Check ⚠ before sending sensitive work, and
use [Logs](dashboard-diagnostics.md#logs) for 🚫.

<details markdown="1">
<summary>All row badges</summary>

| Badge | Meaning |
|---|---|
| 🤖+N | N sub-agents still running |
| ⚙+N | N background shell commands still running |
| 👁+N | N monitors still watching (log tail, CI poll, websocket) |
| ⑂+N | N Claude Code forks (`/fork`) of this agent are running in the background. Hover to list them, each working, idle or needing input. Only a working fork keeps the agent from showing as idle. |
| 🚫 | agentd has refused N callbacks from this session; see below |
| 🔒 | Sandbox confined |
| ⚠ | Sandbox off, unknown, not enforced or partly enforced. Hover for the details. |
| 📱 | Remote control on (Claude Code, best-known state). Click to open the session. |
| ⚡ | Codex fast mode. Click to turn it off. |
| 🔓 | N active sudo grants. Click to manage them. |
| 💰 | Usage budget |
| ◆ | Running on a subscription sent from another node |
| ⌂ | Visiting from another node, or back home |
| `⇢ morph` | A morph is in progress |

</details>

If confinement is missing, check the sandbox profile. Turning the sandbox
off temporarily restarts the agent with full access to the machine.
See [Sandboxing](sandboxing.md).

### The context meter

Hover over the five bars to see how much of this conversation still fits
and whether the maximum is estimated. A red meter is a good time to
[save context](learn/keep-agents-going.md). For subscription quota open
[Usage](dashboard-usage.md).

### PR, CI and review pills

- **PR pill** (`#1234`, or `!7` for a merge request): colored by open, draft,
  merged or closed. Rest the pointer on it for a details card: title, author,
  branches, diffstat and the start of the description. A merge request's card
  is read from the GitLab API and names its project; on an instance without
  the diffstat fields it leaves the counts out.
- **CI pill** (`✓ 12/14`): glyphs ✓ ✕ ◐ ·, not counting skipped checks. Hover or
  focus it for a checks panel, failures first, with live timers and a link to
  GitHub (the pipelines tab, for a GitLab merge request). On merged and closed PRs it only shows when the final run failed,
  unless **CI on finished PRs** is on in
  [Config › Appearance](dashboard-config.md#appearance).
  A re-run check counts once, by its newest run, as in `gh pr checks`. A PR
  with more than 400 checks gets a dashed `? 400/400+` pill: agentd read only
  part of the checks, so it gives no verdict unless one it read failed, and a
  click opens the PR's checks on GitHub.
- **Review pill**: a person icon on open, non-draft PRs. Green with a count is
  approved, red with a count is changes requested, amber means a review is
  required, grey means none yet. Only human reviews count. Hover for each
  reviewer's latest review. A GitLab merge request gets the same pill: its
  approvals, its reviewers' change requests, and amber while the project's
  approval rules want more approvals. GitLab records no time on an approval,
  so its rows show no age. An instance older than reviewer states (GitLab
  added them after approvals) shows approvals only. agentd notes, per
  instance, which newer fields an instance lacks (reviewer states, the
  details card's diffstat, the recently closed query) and stops asking for
  them until it restarts. After upgrading GitLab, restart agentd to get them.

### Open PRs

Click **Open PRs** in the footer. Start with **Needs attention** for failed
checks and requested changes. **Ready to merge** finds approved changes with
passing CI. Check the forge for branch rules before merging. **Unattached**
helps find work without an agent.

### Open MRs

For GitLab, open **Open MRs** beside **Open PRs**. Choose **Mine** for your
requests or a project to see the whole team. Expand the date range for a
recently closed request. If the button is missing, check the
[GitLab settings](dashboard-config.md#git-forges).

## Starting agents

Start with one small task. You can [queue](#the-spawn-queue) a second
agent or give each a [separate branch](learn/parallel-worktrees.md).

### Creating a group workspace

**+ new group** opens **Create group**. **Start from** is **Blank**, an existing
**Group**, or a **Template**. Then set the name, where to place it, and the
**Workspace**:

- **Use existing directory** points the group at a folder.
- **Clone repository** clones from GitHub over SSH or HTTPS, using the daemon's
  own credentials, and makes the checkout the default directory. It creates
  missing parent folders. If a clone fails, the dialog stays open so you can
  retry. If only some files couldn't be written, the repository stays, and the
  message says where it is. The repository URL can be stored as the group's link.

### The spawn dialog

In the dashboard:

1. Click the person with a plus on the group's **Agents** line. Name the agent
   `alice` and enter “Read the README and list the steps to run the tests.”
2. Check the directory, **Worktree**, harness and model. Review the
   [profile and prompts](dashboard-library.md) the group supplied.
3. Click **Spawn**, then find alice's row. Check the directory on the new row.

![Start alice in hello](assets/learn-dashboard-spawn.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent spawn hello --name alice --worktree alice \
  --initial-message "Read the README and list the steps to run the tests."
```

</details>

Choose **Add to queue** to save a draft for later.
[Spawning and lifecycle](spawning-and-lifecycle.md) covers the other options.

### The Spawn queue

If you clicked **Spawn** and the team is at its
[capacity limit](spawning-and-lifecycle.md#capacity-limits-and-the-spawn-queue),
check the queue above the groups. Wait for room or use **cancel**. Check
the requester first. Cancelling a peer's request refuses it.

A manual draft saved with **Add to queue** waits for you to start it manually.

### Task forces

A group deployed from a template with a mission shows a task force card. **🎯
hide info** folds it, and **↻ re-brief**, **⏻ stand down** and any **▸ advance**
for phases act on the whole team. See
[Teams at scale](teams-at-scale.md).

## Agents and processes

Hover over an agent to see which steps it handles. Hover over a step
to see who's responsible. Under **Automations**, use **＋ → New process**
to sketch a workflow. Check the [process](processes.md#in-the-dashboard)
and its inputs before starting a run.

### Resources

Click **＋** on **Resources** for a [drawing board](drawing-boards.md),
[live page](live-page.md) or shell. Use its open action to bring it into Collab.
If a page is closed, choose **Reopen** after checking its server is running.

For a board, page or process, click the lock to switch from **agents can edit**
to **agents: read-only**. Agents with `groups.resources.lock` can still change
the locked item.

Check a shell before ending it. Killing the session can discard unsaved work.
See [background sessions](dashboard-terminals.md#background-sessions).

## Moving and saving agents

For a split or a merger, [follow the webshop team through a reorganization](changing-organization.md).

![Move ben to the checkout team and check the new roster](assets/group-move.png)

To take work to another machine, export a file. To keep a recovery point
on this machine, take a snapshot.

### Exporting and importing

In an agent's ⚙ menu, **⤓ export (PAF)…** downloads a [PAF](paf.md) file. Choose
whether the conversation travels, as **Native history**, **Harness-neutral
context** or both. If the credential scan finds something, the download waits
until you tick *Export anyway; I have checked the findings* or use **Redact…**,
which previews what it masks and downloads a redacted copy.

On the destination, drop the file on **Groups** or choose **import…**.
Review the directory, credentials and sandbox. **Import (offline)** lets you
inspect the fork first. For a group, review each name collision too.

### Snapshots

**📸 snapshots…** in the toolbar ⚙ menu opens this node's snapshot library. An
agent's **📸 snapshot…** opens it with the create form filled in, or use **+ take
snapshot…**. Each row shows the agent, harness, size, expiry and credential
findings, with these actions:

- **Spawn…** starts a new agent from the snapshot.
- **⤓** exports it as a [PAF](paf.md).
- **Share…** puts it on a [Board](federation-boards.md) for named members. You review a
  consent summary and type `share`. A snapshot with suspected credentials must be
  redacted first.
- **Publish…** makes a public copy, always masking credentials, paths and
  identity. You preview it and acknowledge before the `.public.paf` downloads.
- **✕** removes it. **prune expired** removes every expired snapshot.

## Pull or sync group repositories

Update the checkouts in your group directories without leaving the dashboard. In
the command palette, use **Pull all repositories…** or **Sync all
repositories…**, or search `pull <group>`. A group's ⚙ menu has **↓ pull
repositories…** and **↻ sync repositories…**.

**Pull** fetches and fast-forwards. **Sync** also prunes stale remote-tracking
references. Neither ever pushes, rebases or merges diverged history.

Review the default-branch checkouts in the preview. Clear **Switch to default
branch first** to pull the current branch's upstream. Select only repositories you trust. Leave **Discard uncommitted changes** off to skip
dirty checkouts. Turning it on resets tracked edits and removes untracked
files with `git clean -fd`.

Press Ctrl Enter (⌘ Enter on Mac) to run. Check each result. A diverged
branch or an in-progress merge can block an update. A failed operation may
already have switched branches or discarded files. Inspect the checkout
before retrying.

<details markdown="1">
<summary>Which hooks, filters and credentials apply?</summary>

Hooks and filters of a repository run only once you allow them, as for a
[worktree](worktrees.md). For a pull that's its `post-merge` hook, `post-checkout`
when it switches branches, and the filters in use. A filter that isn't allowed
leaves its files as they are stored. Git LFS works as usual. Your own global
hooks (`core.hooksPath` in `~/.gitconfig`) don't run here; a `git pull` on your
command line runs them.

The fetch uses your own login and settings. A repository's own `core.sshCommand`,
such as another key, is used once you allow it. Its `credential.*` and `http.*`
settings aren't: put them into your `~/.gitconfig`, for one folder with
`includeIf`.

</details>
