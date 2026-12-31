# Dashboard

Use the [tab directory](#the-tabs) to look up a control. Press **Ctrl K**
(**⌘ K** on a Mac) in the dashboard to [find an action by name](#command-palette).

- **Starting out?** [Run your first agent](learn/start.md#1-your-first-agent).
- **An agent needs you?** [Find its question](learn/who-needs-me.md).
- **Returning to a project?** [Find earlier work](learn/find-work.md).
- **On a phone?** [See the mobile controls](#on-a-phone).

[Work with agents](work-with-agents.md) groups the guides by what you want to do.

## Opening it

The dashboard listens on `127.0.0.1` by default. Run `tclaude agent dashboard`
on the machine with the agents. If the browser stays closed, run
`tclaude agent dashboard --print` and use the
one-time link right away. Treat it as a password.

With the default settings a restart can change the port. Run the command again for a fresh link.
To connect from another device, see [Operating remotely](remote.md).

## What you see first

Look for a blue or red badge on **Diagnostics**. Open
[Doctor](dashboard-diagnostics.md#doctor) to check your setup. Then try
[starting an agent](learn/start.md) or ask **✦ Steward** at the bottom right
for a tour.

![Start alice in a group from the dashboard](assets/learn-dashboard-spawn.png)

### Keep a terminal beside Groups

In the dashboard:

1. Open **✦ Steward** and choose **＋**.
2. Add ben, minimize the window and reopen it from the dock.

![Follow an agent without leaving Groups](assets/focus-companion.png)

## The header

Click an activity bot to see who needs help. **By activity** puts questions
first. Pick a name to open the agent. Use **windows…** to manage native windows by team or
role. The bell controls [notifications](notifications.md),
the usage bars open [Usage](dashboard-usage.md), and `live` shows the connection.

**power on all** wakes all offline agents. **shutdown all** interrupts
running agents and can force them to exit after a short wait. For one group,
use the [controls on its Agents line](learn/stop-and-wake.md).

## The tabs

| Tab | Use it to |
|---|---|
| [Groups](dashboard-groups.md) | [Start an agent](dashboard-groups.md#starting-agents), [check its status](dashboard-groups.md#the-member-row) or [stop a team](learn/stop-and-wake.md) |
| [Chat](chat.md) | [Write to a team](chat.md#write-to-your-team) or [find a post](learn/find-work.md). Hidden if you [switch it off](dashboard-config.md#chat). |
| [Collab](dashboard-terminals.md) | Work in terminals and [drawing boards](drawing-boards.md) in the browser. |
| [Automations](dashboard-automations.md) | [Schedule jobs](automations.md#cron-jobs), [respond to events](automations.md#triggers) or [run a process](automations.md#processes) |
| [Plugins](dashboard-automations.md#plugins) | Run shell-step plugins. Hidden until you have one. |
| [Messages](dashboard-messages.md) | Read agent mail and notifications, answer access requests |
| [Usage](dashboard-usage.md) | Track spend and quota. Hidden until there's something to show. |
| [Diagnostics](dashboard-diagnostics.md) | Check Doctor, review [Access](dashboard-access.md) and [Audit](dashboard-diagnostics.md#audit), or inspect logs and performance |
| [Config](dashboard-config.md) | Change settings |

On the right of the tab bar are **⌂** for this node, **nodes ▾**, and **Fleet**,
with a **set up** pill until you've looked at it. See
[Fleet UI](fleet-ui.md) to link machines.

On every tab, the [companion](companion.md) sits at the bottom right.
The footer shows the tclaude version, the last refresh, the age of the
last successful [backup (beta)](backup.md) when enabled,
[Open PRs](dashboard-groups.md#open-prs) and, with a GitLab instance
configured, [Open MRs](dashboard-groups.md#open-mrs).

### Banners

**🔐 An agent is requesting access** with **Review** appears on any tab when an agent
is waiting on you. Spending limits raise their own banner.

## Command palette

Try opening a shell for the group `hello`.

In the dashboard:

1. Press **Ctrl K** (**⌘ K** on a Mac) or click 🔍.
2. Type `terminal hello` and check the folder under **Open terminal in group: hello**.
3. Pick that action. In the new shell, run `pwd` to confirm your location.

![Open the hello group’s shell from the command palette](assets/find-terminal.png)

> **You, to the Steward:**
> **“Open a shell in the hello group's default directory.”**

Try `spawn` followed by a profile name to fill in the spawn dialog. Check the
group before confirming. You can also search for `drawing board hello`,
`page hello` or `pull hello`.

## Keyboard shortcuts

Use **Config → Keyboard** to see your bindings or change a shortcut.
When a terminal has focus, Ctrl K normally clears the line. To use it for
search there, enable **Command palette in terminals** under
[Experimental](dashboard-config.md#experimental).

<details markdown="1">
<summary>Default shortcuts by platform</summary>

<!-- shortcuts:begin -->
| Action | Windows & Linux | macOS | In a terminal |
|---|---|---|---|
| **Anywhere** | | | |
| Open the command palette | <kbd>Ctrl</kbd> <kbd>K</kbd> | <kbd>⌘</kbd> <kbd>K</kbd> | with **Command palette in terminals** |
| Open or minimize the Steward window | <kbd>Ctrl</kbd> <kbd>.</kbd> | <kbd>Ctrl</kbd> <kbd>.</kbd> | yes |
| Mark up the page for the agent in the window | <kbd>Ctrl</kbd> <kbd>Shift</kbd> <kbd>.</kbd> | <kbd>Ctrl</kbd> <kbd>Shift</kbd> <kbd>.</kbd> | yes |
| Show all windows side by side, to pick one | <kbd>Ctrl</kbd> <kbd>,</kbd> | <kbd>Ctrl</kbd> <kbd>,</kbd> | yes |
| Minimize all windows, or bring back the ones it minimized | <kbd>Ctrl</kbd> <kbd>;</kbd> | <kbd>Ctrl</kbd> <kbd>;</kbd> | yes |
| Message the agent in the current terminal or window | <kbd>Ctrl</kbd> <kbd>M</kbd> | <kbd>Ctrl</kbd> <kbd>M</kbd> | yes |
| Next dashboard tab | <kbd>]</kbd> | <kbd>]</kbd> | no |
| Previous dashboard tab | <kbd>[</kbd> | <kbd>[</kbd> | no |
| Switch node: this node, then peers in order | <kbd>Alt</kbd> <kbd>1…9</kbd> | <kbd>Option</kbd> <kbd>1…9</kbd> | no |
| Toggle wizard mode | <kbd>Ctrl</kbd> <kbd>Alt</kbd> <kbd>Shift</kbd> <kbd>W</kbd> | <kbd>Option</kbd> <kbd>Shift</kbd> <kbd>⌘</kbd> <kbd>W</kbd> | no |
| Toggle slop mode | <kbd>Ctrl</kbd> <kbd>Alt</kbd> <kbd>Shift</kbd> <kbd>S</kbd> | <kbd>Option</kbd> <kbd>Shift</kbd> <kbd>⌘</kbd> <kbd>S</kbd> | no |
| **Chat** | | | |
| Search in the open channel. Pressed again in the field: the browser’s own search | <kbd>Ctrl</kbd> <kbd>F</kbd> | <kbd>⌘</kbd> <kbd>F</kbd> | no |
| **Web terminals** | | | |
| Copy the selected terminal text | <kbd>Ctrl</kbd> <kbd>Shift</kbd> <kbd>C</kbd> | <kbd>Shift</kbd> <kbd>⌘</kbd> <kbd>C</kbd> | yes |
| Paste text or files | <kbd>Ctrl</kbd> <kbd>V</kbd> | <kbd>⌘</kbd> <kbd>V</kbd> | yes |
| New line in the prompt | <kbd>Shift</kbd> <kbd>Enter</kbd> | <kbd>Shift</kbd> <kbd>Enter</kbd> | yes |
| Move the focused terminal tab or tab group left | <kbd>Alt</kbd> <kbd>Shift</kbd> <kbd>←</kbd> | <kbd>Option</kbd> <kbd>Shift</kbd> <kbd>←</kbd> | no |
| Move the focused terminal tab or tab group right | <kbd>Alt</kbd> <kbd>Shift</kbd> <kbd>→</kbd> | <kbd>Option</kbd> <kbd>Shift</kbd> <kbd>→</kbd> | no |
| **Dialogs** | | | |
| Submit the dialog or send the message | <kbd>Ctrl</kbd> <kbd>Enter</kbd> | <kbd>⌘</kbd> <kbd>Enter</kbd> | no |
| Spawn dialog: add to the queue | <kbd>Ctrl</kbd> <kbd>Shift</kbd> <kbd>Enter</kbd> | <kbd>Shift</kbd> <kbd>⌘</kbd> <kbd>Enter</kbd> | no |
| Undo in the group and markup editors | <kbd>Ctrl</kbd> <kbd>Z</kbd> | <kbd>⌘</kbd> <kbd>Z</kbd> | no |
<!-- shortcuts:end -->

</details>

## Menus and popovers

Type in an open ⚙ menu to filter, then use ↑, ↓ and Enter. Press Esc or
click outside to close. Keep the pointer over a menu while you read it.

## Links and history

Bookmark a view or copy its address to return to a filtered list.
Back closes a library manager or notification before leaving its tab.

## How it stays current

Refreshes happen every two seconds, or every ten in a hidden tab.
If you see **Disconnected from agentd**, check that the daemon is running.
The overlay clears on reconnection. After an upgrade, copy any unsent terminal
input before accepting a reload.

## On a phone

Open **Now → Needs you** to answer questions and review access requests.
Tap **Problems** for errors or stalled work. **Show all** brings back agents
missing from the short list.

![Answer a waiting question on a phone](assets/working-phone.png)

| To do this | Open |
|---|---|
| Find someone on a team | **Groups** |
| Reply in a thread | [Chat](chat-dashboard.md#on-a-phone) |
| Review requests and attachments | [Mail](dashboard-messages.md) |
| Move a task | [Board](taskboard-guide.md) |
| Check a schedule or open a shell | **More → Automations** or **Open sessions** |

For secure access away from home, start with [Operating remotely](remote.md).

### Installing it as an app

Use HTTPS. Each launch needs a connection to the daemon.
In Chrome on Android choose **⋮ → Add to home screen → Install**. In Safari on iPhone, use **Share → Add to Home Screen** and open
the new icon before turning on push.

### Phone push

Open **More → Phone push → This device** and allow notifications. Use
**Send test** to check delivery. For another phone, use
**Devices → Test**. Pick alerts in **Push me when…**. Choose **Content-free** to hide the details on the lock screen.

If the switch is disabled, check the reason below it. A peer view has no push settings. Use HTTPS and check the
site's notification permission. See [Phone push](notifications.md#push-to-your-phone-web-push).

### Terminal diagnostics

For a slow terminal, switch on **Diagnostics** under **⋯**. Compare the
readout with the same session on desktop via the tab's right-click menu.
Turn it off again on each device when finished.

### Terminals on a phone

Tap **Open** on an agent. **Message** sends an instruction. Use the number
keys and Enter above it for a choice in the terminal. Back returns you to the
list. If the keyboard leaves little room, tap ▾ to hide the bottom bar.

### Settings on a phone

Open **More → Settings**. **This phone** applies to this browser.
Notifications, Usage & costs, Steward and Chat use **Save changes…**. Review
the diff before saving. For other changes choose **Desktop site**.

### Access and Usage on a phone

In the dashboard:

1. Tap **More → Diagnostics → Access**. Open **Requests** to answer an agent.
2. Choose **Agents** and tap **Edit…** beside ada to inspect her permissions.
3. Close with **Cancel**. Use **Sudo** to review temporary grants.

![Find the permission editor for ada on a phone](assets/phone-access.png)

Tap the usage line in **Now** for quota and spending.

### Diagnostics, Plugins and Fleet on a phone

Start with **More → Diagnostics → Doctor** to check the machine. Use
**More → Fleet** to see which peers are online. Use the desktop for trust
changes or plugin editing.

### Views that are desktop only

Choose **Desktop site** for the fleet map, group route map and administration.
Use a wide screen for drawing boards and editing processes.

## Themes

If you see **Parties** where you expected **Groups**, wizard mode is on.
Use the icon in the header to switch back. See
[Appearance](dashboard-config.md#appearance) for the other themes.

## The TUI dashboard

Use `tclaude agentd serve --tui` to start a terminal dashboard. Add a dashboard
flag if you also need the web interface.

To connect to a running daemon, replace `8123` with the dashboard port in
`tclaude agent tui-dashboard --connect-to 127.0.0.1:8123`. Keep the operator
token private.

| Key | Action |
|---|---|
| ↑ ↓ or `j` `k` | Move |
| `enter` | Attach, or resume an offline agent. Remotely, detach with `ctrl-] d`. |
| `n` | Spawn form |
| `s` | Local shell (local only) |
| `delete` | Step from live to offline to retired, with a confirmation |
| `f` | Show only active |
| `r` | Refresh |
| `?` or `h` | Help |
| `q`, `esc`, `ctrl+c` | Quit, with a confirmation. Quitting a `--tui` daemon **shuts down the daemon**. |

With the chat on, *Chat thread* in the spawn form says where the message becomes a
[thread](chat-reference.md#the-thread-of-a-new-agents-task).

The spawn form has Model and Effort fields. Leave them blank to use the profile or
harness default. Text fields take your terminal's paste (`ctrl+shift+v`, `cmd+v` or
tmux's `prefix ]`). `ctrl+v` is deliberately not bound, because the console can be a
pane an agent drives through tmux `send-keys`.

The TUI can spawn, resume, stop, retire and create worktrees. It needs the
regular dashboard listener. The remote mTLS listener only serves the browser.
Over a network, put authentication or a VPN in front of the dashboard. See
[Operating remotely](remote.md).
