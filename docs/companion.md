# Companion and Steward

Keep an agent’s terminal beside a pull request while you review it. The **companion** keeps
that window with you as you switch dashboard tabs. The **Steward** is the agent you can
[ask for a tour](#the-steward).

![Ask the Steward to show where to start an agent](assets/learn-steward-guide.png)

Try asking *“Which agents need me right now? Open the one that has waited longest.”*

## Opting out of stewards

Untick **Stewards** in [Config › Steward](dashboard-config.md#steward) or set `steward.disabled`
to `true`. Refresh the dashboard. This disables summons, handovers and [external access](external-steward.md).
**Retire any running Steward separately.** You can still float terminals and drawing boards.

## Using the companion

Click **✦ Steward** in the footer or press **Ctrl .** to open or minimize the window.
The first time, choose **Summon the Steward**. Hover over a minimized agent to read its last lines
without taking focus from your work. Use the arrow beside the name to
[switch providers](#one-active-steward-and-the-roster) when one hits a limit.

In the dashboard:

1. Open **✦ Steward** and choose **＋** to add a running agent.
2. Pick the agent, minimize the window and reopen it from the dock.

![Keep a second agent in the companion dock](assets/focus-companion.png)

> **You, to the Steward:**
> **“Show me how to keep ben in the companion while I check another group.”**

- Drag the title bar to move a window. Release over a highlighted edge or corner to snap it.
- Pick a second window to fill the gap and drag the shared edge to resize both.
- To float again, drag away from the highlighted targets. Esc cancels a drag.

Use the main local dashboard if you’re in a peer view or a pop-out.

### Title bar buttons

| Button | What it does |
|---|---|
| 🛡 sudo | Shows while the agent has elevated access. On a Steward, opens the [sudo editor](dashboard-access.md) |
| ✦ N | Shows while agents wait on the Steward roster, and opens the roster |
| 🔑 N | Shows while permission requests wait, and opens the [approval panel](#answering-permission-requests) |
| 🔈 / 🔊 | Turn [voice](#voice-and-dictation) on or off for this agent |
| ✉ | Send a queued message (Ctrl M) |
| ⚙ | Everything else, listed below. Type to filter it |
| − | Minimize to the dock (Ctrl .) |
| ⇄ | Open it in the Collab tab. Where it cannot go there (a window with no Collab place), this is □: maximize, or restore the size it had |
| × | Close the window. Its tabs leave the overlay and the dock, and keep running in the background: open them again from the Groups tab, the palette or Collab. On a window holding a running Steward the Steward asks first, then shuts down, like **Shut down…** |

Open **⚙** and type to filter the actions for the current tab.
Look here to [clear context](#clearing-context) or [review access](#what-the-steward-may-do).

### Overlay tabs

Drag a tab along its strip to reorder it, onto another title bar to join windows,
or out of the strip to make a separate window. Mix shells, agents, [drawing boards](drawing-boards.md)
and [process editors](processes.md#in-the-dashboard) in one window.

![Compare three live terminals and two minimized windows](assets/companion-show-all-windows.png)

### The dock

Minimize with **−** and click the pill to return. Drag the Steward pill to
move the row. When space runs out, open **+N** to find the other windows.

![Find a minimized terminal in the footer overflow menu](assets/companion-footer-dock.png)

### Talking to an agent

Type into the terminal just as you would in Collab. To show a problem,
[mark up the page](#marking-up-a-page). For a spoken message, check **view**
before dictating to include the page you’re looking at.

## Answering permission requests

When an agent asks for access, click **🔑 approval** on its pill, **🔑** in the title
bar, **🔑** on its terminal tab, or **Review** on the access banner. A panel titled
**🔑 Waiting for your OK** opens at the right, over whatever you're doing. **🔑 N to
approve** covers agents with no pill.

Each card has a countdown, **+5 min**, **Deny** and **Approve** (or **Approve
plan**). At zero it declines by itself. **Always allow? Open in Messages** takes
you to the full card. Requests that need a closer look, such as those from peers,
are collected in a link to [Messages](dashboard-messages.md#access-requests). Esc
closes the panel.

## Decisions

When an agent asks you to choose (`tclaude agent notify-human --option`, two to
six options), its tab shows a card with the question, thumbnails of attached
images, and up to two options to answer with one click, the agent's
recommendation (**★**) first. **Open ⤢** opens the whole decision: the full
text, every file, all options (keys 1 to 9 pick one), a note, and **Dismiss**,
**Later** and **Send**. Your choice goes back to the agent as mail, even if it's
offline.

Decisions from every agent also wait in one queue: the **◆ N to decide** pill
opens it, as a tab of the Steward's window while that is showing, else in a
window of its own. The [Messages](dashboard-messages.md) reader has a button per
option and **Open ⤢** for the same form.
![Review the recommended answer and open the remaining options](assets/companion-decision.png)

## Action links

An agent can put one button on a message (`tclaude agent notify-human --action`),
in Messages and, while the message is unread, in its terminal window. **×** dismisses it from
that window by marking the message read.

| Action | What the button does |
|---|---|
| `terminal` | Opens a shell in the agent's own directory |
| `drawing_board:<id>` | Opens that drawing board |
| `pr:<url>` | Opens a GitHub PR the agent presented with `present-pr` |
| `tab:<name>` | Goes to a dashboard tab: `groups`, `terminals`, `automations`, `processes`, `plugins`, `access`, `messages`, `usage`, `diagnostics` or `config` |

The list is fixed, so an agent can't offer a free URL or command. It names an action
and the daemon works out the target and writes the button's text. A terminal link
can only be the agent's own tracked directory, and nothing happens until you click.
The click is in the audit log and marks the message read.

A terminal runs as you, outside the agent's sandbox, and the agent can write to its
directory, so check the path on the button first. If the agent moves before you
click, the click is refused and the button shows the new path. A shell already open
for that agent is reused, wherever it is now. The agent never gets the shell's
input or output. If the agent has retired, the drawing board was deleted or the PR is no
longer presented, the button is off and says why.

Action links only work on the node that holds
the message: a peer looking at this node's messages sees no button.

## Voice and dictation

Click **🔈** to hear the agent’s next answer. Typing stops playback.
Speech uses your browser’s voices and needs a transcript, so OpenCode can’t read replies aloud.

Click **🎤** and dictate a draft. Click again to stop and review, then press **Send**.
Saying **“send now”** at the end sends immediately. Disable that phrase in
[Config › Voice](dashboard-config.md#voice) if you prefer to review every draft.

**Check where speech goes.** Chrome sends audio to Google unless on-device recognition is active.
Choose **Download on-device speech** and check the draft’s indicator. If local recognition
fails at startup, Chrome can fall back to Google for that dictation.

Wake phrases keep the microphone open while the tab is visible. Without on-device recognition,
everything said in the room goes to Google while it listens. Use **Pause** at the top.
Use HTTPS or localhost if the microphone is disabled. Sending after silence can send background speech to an agent.

**Hey agent** targets the focused terminal. **Hey stewie** switches to a running Steward.

## Marking up a page

Press **Ctrl Shift .** or **✎**, circle the problem and add a note.
**Ctrl Z** undoes a stroke and **Esc** cancels.

**Send shares an image of the dashboard with your marks and a numbered description.**
Check for visible messages and terminal output first. Marked secrets are masked.
You initiate the share, so the receiving agent can see it even without [capture permission](#capture).

## The Steward

The Steward is an agent for all of tclaude. Summon it by clicking **✦ Steward**,
then **Summon the Steward**. It lives in the `steward` scribe group. Ask it what you
can do on a page, how your groups are configured, or to help set up groups, profiles,
processes or your sandbox.

### What to ask it

- **"Brief me."** It tells you what needs you, most urgent first, and can open the
  agent that's waiting, as an overlay tab.
- **An idea.** It restates the idea, asks what it can't find out itself, writes a
  brief, then starts a worker or a task force once you approve. It follows the work
  through to presented PRs and puts taste calls to you as [decisions](#decisions).
- **Setup.** It inspects first, asks only what it can't infer, shows a numbered plan,
  and asks for the permissions for the whole plan once, for a limited time.

It follows the bundled `tclaude-fleet` and `tclaude-setup` skills. After upgrading,
run `tclaude setup --install-agent-skills` to install new skills.

The Steward can also point at the dashboard. It can see which view you're on,
switch you to another, ring a control with a note, mark things up, and open an agent
as an overlay tab. A cue only points. It never presses anything, and it
can't mark approval or decision controls. It plays once and fades after about 14
seconds. While you're typing or dictating, a hand-over only pins the agent, so your
words still go where you meant them.

### What it knows

The Steward has a [knowledge base](#knowledge-base) of tclaude's docs, pinned to the
build you are running, and uses it before guessing. Its answers match your version,
not whatever it remembers. You can add the source as well, with a download the
dashboard asks you about. If your build has uncommitted changes or names no commit,
the knowledge base says so.

### What the Steward may do

Set this under [Config › Steward](dashboard-config.md#steward). The daemon grants it
when a Steward is summoned, and a running one keeps what it started with, so retire
it to apply a change.

| Setting | Options |
|---|---|
| **Reads** | **Operator level (default)**: fleet, drawing boards, the dashboard view, processes, triggers, usage, costs, host and federation activity. **Fleet and drawing boards only**: just those. Both list every agent and group. |
| **Writes** | **Message agents (default)**: can reach any agent. **Drawing boards and notifying you only**. **Message agents and start workers**: can also spawn and set task links. |
| **Default permissions** | What a new Steward gets beyond Reads and Writes, or is denied from them. Opens the permission editor, and saves from there. |

Use **⚙ → Permissions** or **⚙ → Sudo** for a running Steward. Check the scope before approving.
**This Steward only** is the default. **All future Stewards** saves the grant or deny, including its original expiry.
Only you can lift a stored deny.

A **🔓** shows elevated access. Open the band above the terminal to **End** temporary sudo,
**Revoke…** a direct grant or follow a group grant to its source.
To prevent screen captures, deny `dashboard.capture` for this Steward and in default permissions for future ones.

### Making another agent the Steward

To promote a local agent directly, choose **✦ make Steward…** in its ⚙ menu,
on Groups, the fused fleet view or a terminal tab. **✦** in the Steward's title bar
does the same, and holds the roster. Only you can do this: there is no permission or
sudo for it, so an agent can't make itself or another agent the Steward, even if a
message talks it into trying.

The confirmation shows what changes:

- **What it gains.** Your Reads and Writes levels, default permissions and what you
  stored for all future Stewards, as for a summon, plus the brief, capture guide and
  knowledge base, by message.
- **What it already holds beyond that.** This stays, and becomes part of what the
  Steward can do, so it's listed, with a warning if the agent can hand out
  permissions. A deny on a Steward permission stays too.
- **What happens to the old Steward.** **Keep on the roster**, **Keep as a normal
  agent** or **Retire it**.

The new Steward keeps its conversation, context, harness, working directory, sandbox
and groups, and joins the `steward` group alongside them. The rest of the fleet
doesn't change. A sandboxed agent stays sandboxed: Steward commands reach the daemon
over its socket, and files such as captures have to go where it can write. Any
harness can be the Steward except a plain shell, and an agent visiting from another
node can't. Voice doesn't work on OpenCode, as for any OpenCode agent.

An offline agent can take the role too. Its brief waits until you resume it.

### One active Steward, and the roster

If Claude runs out of usage, you can have a Codex agent take over without waiting
for Claude to answer. [Save an alternative](dashboard-config.md#steward) first.

1. Open the arrow beside **✦ Steward** and choose **Start and check**, or **Check readiness** if the agent is running.
2. Wait for a reply. Choose **Review switch** and check the access and scheduled work that will change. Add a short handoff note if useful.
3. Confirm **Switch to astra** for this example. Read the result before sending new work to `steward`.

![Check a second agent and switch the Steward](assets/steward-switch.png)

The check sends a real request and can use tokens. A usage reading may belong to a
different account. If the check times out, the current Steward keeps the role.
For a stopped agent, [Make current](dashboard-config.md#choose-the-current-steward)
moves the role without starting a session or requesting a reply.

The tab and footer show the agent’s own name. In the example, `pilot` is the
existing role address. After the switch, use either `pilot` or `steward`
as the target of `tclaude agent message` to reach `astra`. A Chat conversation
with the previous agent stays with it.

Each agent keeps its own conversation, pending questions and separate grants.
The new Steward gets the role brief and your optional note. It can read earlier
posts in channels shared with the role. The previous Steward goes on standby.
Its enabled cron jobs and standing orders pause. Check the review for work that
will resume and work that will stay paused.

If you see **Access retained**, review what the extra agent will lose before removing
its role access. In the companion’s **✦** roster, **Stand down** leaves the role vacant.
**×** removes a standby from the roster. It stays an ordinary agent.

### Shutting it down

**⚙ > Shut down…**, or the window's ×, shuts the Steward down, after asking: it stops, and keeps its seat, its
conversation and what it holds. After that, and whenever no Steward is running,
the window and **✦ Steward** offer two ways on:

| Action | What it does |
|---|---|
| **Resume** | Picks up the active Steward’s conversation. Check the name on the button and when that agent last ran. |
| **Start fresh** | Starts a new agent with the current Steward’s harness and working directory and an empty conversation. The old one goes on the roster without Steward access, and its conversation stays in history. It keeps what you gave it separately, as anything leaving the role does, and the window lists that first. |

With no earlier Steward, the window offers only the summon. A detached Steward window
has the same ⏻ in its header. Its **Resume** brings the agent back in that window, and
its **Start fresh** closes the window and the new one opens in the companion. To end
an agent for good, retire it.

### Clearing context

**⚙ > Clear context** gives the agent on the active tab a fresh conversation, after asking: the same
agent, identity and permissions, and it remembers nothing from before. The old
conversation stays in history. It is a reincarnation with no handoff, so it works
on every harness except a shell, and it is also a mode of the **Reincarnate agent**
dialog. A Steward gets its role brief again. Any other agent gets its identity, its
group and profile startup context and a pointer to its original briefing, unless its
group's re-injection setting narrows that.

### Other Steward settings

- **Spawn profile** applies when there is no current Steward. A saved alternative uses its own profile.
- **Start directory** sets the working folder for new agents. Choose an existing folder.
  Changing this default leaves existing agents in their own folders.
- **Startup prompt** adds your instructions to each new Steward’s brief (up to 10,000 bytes).

These settings can only change on this node's Config tab. Agents and linked instances
can't read or write them, and config bundles don't carry them.

Each Steward has its own name. Chat, the Companion and the roster show `pilot`
for an agent named `pilot-3f8ac612`. In Config, expand **Full name** or use
the agent ID to distinguish namesakes. If you already set a second address
with `steward.name`, messages to it still follow the role.

### Messaging the Steward

`steward` reaches the active Steward. If it's offline, the send fails and says so,
unless an [external steward](external-steward.md#mail) can take the message. A second role
address never falls back that way. An agent can answer a message from the Steward with `tclaude agent reply <id>`,
whatever its groups and permissions. Writing to it first, with `tclaude agent message
steward`, needs `message.direct` or a shared group, like any other agent.
For your own messages, both addresses always mean the Steward. If an agent
shares a group with a namesake while the Steward is running, it should use the
recipient’s agent ID to avoid ambiguity.

## Commands behind this

**`tclaude agent steward`** chooses the Steward from your own terminal. It's for you
only: the daemon refuses an agent.

```bash
tclaude agent steward ls                            # the active Steward and the roster
tclaude agent steward set <agent>                   # show what would change
tclaude agent steward set <agent> --then keep --yes # do it; --then is roster, keep or retire
tclaude agent steward step-down [agent]             # leave the role, nobody in its place
tclaude agent steward rm <agent>                    # take a standby off the roster
```

Run `tclaude agent fleet --json` for the same brief an agent with `fleet.read` can request.
`guide view` requires `dashboard.view.read` and `guide show` requires `dashboard.guide`.

Ask *“Show me where to change the spawn profile”* to see a guide cue.
For exact flags run `tclaude agent guide --help`.


```bash
tclaude agent guide show --tab <tab> --target "<visible text>" --note "<note>"
tclaude agent guide show --path <path> --circle "<text>" --underline "<text>" \
  --arrow "<from> -> <to>"
tclaude agent guide show --open <agent>
```

`fleet.read` also lifts the group scoping on `tclaude agent ls`
and shows group default directories in `tclaude agent groups ls`, so the
Steward can name any agent or group you have open. It changes only what is
listed: who it can message is still decided at send, and group environment
values stay with you.

A cue holds up to six marks. A new Steward gets these permissions by default.

### Capture

With `dashboard.capture`, a summoned Steward can run `tclaude agent guide capture -o view.png`.
Keep the dashboard visible. A notice names the agent taking the picture.
If capture fails, focus a dashboard tab in Chrome, Edge or Firefox. Safari refuses the capture.

**The image can expose messages and terminal output.** Passwords and fields marked as secrets
are masked. Close sensitive views before asking for help.

#### Form values as text

With the extra `dashboard.forms.capture` permission, `guide capture --form` reads the whole open form,
including collapsed sections and fields outside the viewport. Passwords stay masked.
Grant this separately, even for the Steward.

### Marks

A mark points at a control and leaves the click to you. Run `tclaude agent guide --help` for the available marks.

### Knowledge base

`tclaude agent knowledge` reads the docs and source of the build the daemon is
running, with `knowledge.read`, which a Steward gets when summoned and other
agents do not.

```bash
tclaude agent knowledge status                     # the pin, and how exact it is
tclaude agent knowledge search "guide mark" -i     # docs first, then source
tclaude agent knowledge read companion.md#capture  # a page, or one section of it
tclaude agent knowledge read pkg/claude/agentd/steward.go --lines 100-160
tclaude agent knowledge ls pkg/claude/agentd
```

If the source seems out of date, check `knowledge status` for the build revision.
An uncommitted change may be missing from the pinned source.

### Filling in forms

`tclaude agent guide fill --form spawn --set agent-spawn-name=reviewer` puts
values into your open form, so an agent can propose them while you stay in charge.
It needs `dashboard.forms.fill`, which isn't given to anyone by default, the
Steward included. Any agent you assign it to can fill, and everything it shows
names that agent. The spawn form and Config take fills. Field ids come from
[`guide capture --form`](#form-values-as-text).

- A fill never submits and presses nothing. You read what landed, then act.
Review each change before submitting. If the form changed since capture, capture it again and check the field IDs.

### Saved captures

`guide capture --save` keeps a capture on this machine
under `~/.tclaude/data/captures`, and `guide captures` and `guide captures get
<id>` read it back, so the Steward can recover what has been going on, for
example after compaction. The newest 50 are kept, up to 256 MiB in all; the
oldest go first.
