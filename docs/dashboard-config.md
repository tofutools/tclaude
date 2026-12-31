# Config tab

Search **Config** by setting name, option or file key. Bookmark a section
such as `/config/notifications` to return directly to it.

## Using it

Try changing where notifications go.

In the dashboard:

1. Type `notification` in **Search settings…**. Select a section with a hit.
2. Open **More…** for details. Change a switch and look for the dot marking
   pending edits. Press Esc to clear the filter.
3. Choose **Save changes…**. Read the diff, confirm it and check the badge
   on the setting. **Refresh**, **agentd restart** and **next launch** tell
   you when to expect the change.

> **You, to the Steward:**
> **“I want an alert when someone asks me a question. Show me which notifications
> are already on and what I would need to change.”**

**Reload** discards unsaved edits across sections. The form writes
`~/.tclaude/data/config.json`. [Launch](#launch) and installation actions can
take effect as soon as you click.

## On a peer's page

Check the node name before editing. The peer needs to grant `node.config.read`
for the tab to appear. A read-only row explains which grant you need or
says **Change on the node itself**. Backups and shell commands are local.

Secrets show only **set** or **unset**. **Replace** supplies a new value,
**Clear** removes it. Check the names in the save dialog.
See [Remote Config tab](federation-admin.md#remote-config-tab).

### In a fused view

Use **Config of** to pick the machine. Switch back to this node before
changing your own settings.

## Appearance

If the Groups table is crowded, try **Horizontal scroll**. Turn on
**Collapse empty Usage views** to hide an empty selector. You can also change
[themes](dashboard.md#themes) here.

## Terminals & windows

Pick a default terminal and choose how windows tile. Turn on **Stay after
last close** to keep [Collab](dashboard-terminals.md) open after closing
the final tab.

## Keyboard

Find an action by name and check whether it works in a focused terminal.
Use **Reset** to recover an editable binding. See [Default keys](dashboard.md#keyboard-shortcuts).

## Voice

Choose distinct wake phrases for the agent and the Steward. Check the send phrase
before enabling [hands-free dictation](companion.md#voice-and-dictation).

## Notifications

Choose which messages, permission requests and PRs interrupt you.
[Messages](dashboard-messages.md) keeps the mail even with alerts off.
For delivery, see [Notifications](notifications.md).

## Agents & spawning

For agents started from a terminal, check **Auto-join** and **Auto-create**.
If spawning fails, inspect **Spawn restriction**, allowed groups and rate limits.
Review **Default permissions** before widening access for every agent.

## Launch

If the wrong model comes back after a resume, check the **Relaunch policy**
row for that input. Each change saves immediately and applies at the next
relaunch. Check [profile overrides](dashboard-library.md#agent-profiles) too.

<details markdown="1">
<summary>How each launch input is chosen</summary>

The **Relaunch policy** table lists every launch input with the reason it
behaves as it does. Group environment, group remote-control policy and sandbox
profile contents have a **Re-resolve | Reuse** switch, and the harness-config
posture has a three-way choice. Every other row shows its rule as a pill:
**Copied at spawn**, **Fixed**, **Live**, **Re-read** or **Spawn only**.
**Reset to defaults** puts every row back to its default. Changing the table
needs `relaunch-policy.manage`. Without it, and always in a peer node's view,
the table is read-only. What each mode means is in
[Launch resolution](launch-resolution.md#relaunch-policy).

</details>

## Context & sessions

Adjust the warning before compaction and the prompt an agent receives when
it resumes from a summary. Check **Transcript retention** before shortening
how far back you can [search](learn/find-work.md).

## Usage & costs

Turn on **Show cost on subscription** for an API price estimate.
Use **Open usage limits & budgets…** to decide when to intervene.
Check the result in [Usage](dashboard-usage.md).

## Ask & scribe

Set defaults for [one-off questions](ask.md) and the scribes that
summarize work.

## Steward

Check [what the Steward may do](companion.md#what-the-steward-may-do)
before asking it to manage a team. Disabling it removes its dashboard button.

## Chat

Fold long posts in [Chat](chat.md) or change how long you have to undo
a picked answer. If the tab is missing, check the Chat switch under
[Experimental](#experimental).

## Git & forges

Review **Allowed remotes** and **Protected branches** before granting
[credential proxy](proxies.md) access. Changes apply on the next proxy call.

- **Default** protects `main` and `master`. **None** turns protection off.
- When you add a custom GitLab instance, include `gitlab.com` too if you
  still use it. If Save fails, fix the row the form names. A bad entry can
  prevent saves in unrelated sections.

**Hooks and filters of repositories** lists code that could run on checkout.
Inspect it under **Look and allow** and use **Take back** to withdraw trust.
The switch to run hooks and filters without asking acts immediately.
Leave it off to review repositories individually. See [Repository hooks](worktrees.md#hooks-and-filters-of-the-repository).

## Daemon & network

To keep a bookmark working across restarts, choose an unused **Dashboard
port**. If the port is taken the daemon can't start. Leave the local bind
address alone for normal use. Follow [Operating remotely](remote.md) to
reach the dashboard from your phone.

## Installation

Open **Show details** for an installation status. Launch and service actions
can apply immediately. Update preferences use **Save changes…**.

### Start automatically

Check which service starts agentd and compare its flags with the launch
profile before using **Start on login…**. These buttons take effect immediately.
**Remove…** only removes a service tclaude installed.

### App launcher

Use **Add to app menu…** to open the dashboard from the desktop.
If the flags are read-only, change them in the launch profile.

### Updates

Choose **Notify me** if a package manager owns your installation. Automatic
updates are opt-in. The update buttons edit the form. Confirm with **Save
changes…**. **Turn off** keeps the method but stops automatic updates.

Before scheduling an update, choose **Wait while agents are working** if you
want to avoid interrupting them. Check the running version after the next restart.

## Backups

Check the time of the last successful [backup](backup.md) before changing
machines. The Git copy is readable by anyone who can read that repository.
Use the encrypted backup for confidential data. Edit these settings locally.

## Logs & housekeeping

Raise **Log level** for a short investigation, then restore it. Check file
size and retention before enabling verbose hook recording. Review retired
agents before scheduling cleanup.

## Processes

Enable **Refuse unsigned workflows** if you require a signature on imported
[processes](processes.md).

## Experimental

Try **Images in terminals** for supported agents or **Command palette in
terminals** for keyboard navigation. Check the badge for when a flag takes effect.

## Advanced

**Sudo (raw JSON)** sets policy for temporary access. For a single job,
[grant sudo](dashboard-access.md#sudo) on the Access tab.

## Settings with no form

The form preserves keys it doesn't display. Back up `config.json` before
editing by hand.

<details markdown="1">
<summary>Keys stored only in the file</summary>

These keys only exist in `config.json`. The form keeps them when it saves.

- Top level: `status_snapshot`, `host`, `experimental_harnesses`, `conv_watch`,
  `session_watch`, `audit`, `federation`, `updates.scripts`,
  `updates.harnesses`, `snapshots`, `routes`, `capacity` ([Capacity limits and
  the spawn
  queue](spawning-and-lifecycle.md#capacity-limits-and-the-spawn-queue)), `tmux`
  ([control mode](sessions.md#control-mode), on by default), `taskboard` ([Task
  boards](taskboard.md) retention, and the idle check's global defaults
  `idle_check` and `idle_grace`).
- `features`: `taskboard` (on; `false` turns it off, see [Task boards](taskboard.md)).
- `agent`: `branch_history_pr_enrichment`, `resource_delegation_dir`, `morph`,
  `spawn_legacy_injection`, `spawn_inline_max_chars`, `message_inline_max_chars`,
  `notice_gap_seconds` ([one notice at a time](agents-and-groups.md#one-notice-at-a-time)),
  `linear_proxy`, `awb_proxy`, `http_proxies`, `model_proxy_disabled`.
- `session`: `tmux_name_style`, `auto_name_from_prompt`.
- `notifications`: `known_types`, `push` ([Notifications](notifications.md)).

</details>
