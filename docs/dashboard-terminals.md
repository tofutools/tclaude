# Terminals and Collab

This tab is where you work inside agents' sessions from the browser. It is
called **Collab**, and [drawing boards](drawing-boards.md) open as tabs here too. It is always shown,
and its badge reads `N +M`: N open terminals plus M sessions running in the
background.

A web terminal is the real thing, attached to the agent's tmux session. There is
no read-only mode here: what you type lands in the agent's session.

## The home

With no tab open on the strip, the Collab view says **Nothing open**. It offers
**Open side panel**, where everything is listed, and it names the agents that
need you: waiting on an approval or on input. Click one to focus it. With none
waiting, it says **No agents need you.**

A group shell that was never started is not listed in Collab. Start it from
its group on the [Groups](dashboard-groups.md#resources) tab.

## The side panel

The right side panel lists what you can open here, by group. It is the same
panel and handle as the palette on the Groups tab. It starts folded: open it with the
handle on the right edge. Each tab remembers its own panel's state.

While a panel is folded, it opens by itself only from a *peek*: its leading
edge sliding in at the right edge, on this tab and on Groups. Moving onto the
peek floats the panel in over the page. The edge alone opens nothing: a
pointer resting or moving slowly by the right edge never changes anything, so
the controls along it stay reachable.

Two motions peek the panel (no button held):

- A pointer flung at the edge peeks it before it gets there. A motion that
  brakes, as one aimed at something on the page does, lets the peek go. Only
  the rightward part of a motion counts. The closer to the panel a motion
  starts, the less speed it needs, and a small move by the edge is too short
  to count.
- A fast snap into the edge zone (within about 32 pixels of the page's edge,
  or the page's scrollbar) from further out peeks it too, even if it runs
  past the window's edge. Where the peek slides in under a pointer already at
  the edge, the next move onto it opens the panel.

A peek holds while the pointer stays by the edge, and goes shortly after the
pointer moves away without opening it. Over another popover, such as the
open-PRs list in the lower right, nothing peeks: the pointer is using that
popover, even where it reaches the edge. With **growing peek** turned on (it is
off by default), the peek widens as the pointer closes in, and crossing where
the open panel's edge would be, or stopping there, opens the panel too.

An open panel goes again shortly after the pointer leaves it, after the same
delay as a popover. The page scrollbar beside it counts as part of it. It
stays while something in it has focus, one of its menus is open, or you are
dragging its scrollbar. **Esc** sends it away. Its handle still unfolds it for
good, even while it peeks, and while the pointer is on the handle the panel
neither opens nor closes by itself.

Moving the pointer out of the browser window, by any edge, freezes all of this:
a panel that is open stays open, a folded one stays folded, and a peek stays
where it is until the pointer comes back. From the first move back in, the
usual rules apply. Back on the page beside an open panel, for example, it goes
after the usual delay. **Esc**, switching tabs and the panel's Hide button still
work while the pointer is outside.

A dialog open above the page freezes it the same way. This covers a
confirmation that an action in the open panel asks for, such as moving an agent
to another group. The panel stays while the dialog is up, even though the
pointer is on the dialog and not on the panel. After the last dialog closes,
the first move decides: on the panel it stays, and on the page it goes after the
usual delay. **Esc** then belongs to the dialog.

To turn this off, uncheck **Side panel at the edge** on the Config tab
(`dashboard.side_panel_edge_reveal`). The peek and its growth have switches of
their own there, and **Advanced** holds the values that tune them. None of
this does anything on touch screens.

- **Filter ▾** picks what is listed. Tick states (Needs you, Working, Idle,
  Background, Open, Closed) and kinds (Agents, Shells, Drawing boards, Pages,
  Processes). Shells are every shell that is not an agent's own session: a
  group's shell and the shells opened in an agent's directory. By default everything but Closed is listed.
  Under **Order**, two dropdowns set the order for every group:
  - **Groups**: **Name A–Z** (the default), **Activity** (a group with an
    agent that needs you first, then groups with something open here, then
    groups with a live agent), or **Groups tab order** (the same order as the
    Groups tab, a parent before its subgroups).
  - **Within groups**: **Name A–Z** (the default), **Activity** (the agents
    first, in the order needs you, working, idle, then by name; then what is
    open here; closed items last), or **Kind** (the agents, then the
    resources, each by name).

  **Not in a group**, then **Other sessions**, always come last. Only
  **Activity** reorders when you open, attach, or detach something. The button
  shows a count of the boxes and dropdowns changed from the default, and
  **Reset** puts them back. The browser remembers the filter and the order. A
  search finds everything, whatever the filter is. It also counts the
  [background sessions](#background-sessions).
- **＋ New ▾** makes something: **Agent…** (the spawn dialog), **Shell…** and
  **Page…** (pick the group), **Drawing board…** (the drawing board list: open one, or create
  one), **New process** and **Open a process…** (an untitled process opened here, or the process list, with Processes on) and **Import
  drawing board…** (an `.excalidraw` file). Each group's header has a **＋** that opens
  the same menu for that group: a **Shell** in its directory, a **Drawing board** and a
  **Page** in the group, and an agent spawned into it.
- An agent's light says what it is doing: green for
  working, amber for idle.
- Each agent goes under one group: the group it was spawned into, or else its
  first group. Agents in no group are under **Not in a group**.
- Click a group's header to fold it. The panel remembers which groups are
  folded.
- Click an item to open it, or bring it forward where it already is; a closed
  page reopens. Drag it onto the tab strip or the home to open it as a tab, or
  anywhere else to float it in a window. A terminal that cannot float stays a
  tab.
- Drag an agent, drawing board or page onto another group's section in the panel to
  move it there, as you would in the Groups tab. An agent goes through the same
  confirm as there. Drop an agent on **Not in a group** to take it out of the
  group it is listed under (it stays in any others), or a drawing board to take it out
  of its group. A page always stays in a group, and only moves to a group its
  agent is in.
- While you drag a row, the Groups tab's bin shows at the right edge. Drop an
  agent on it to retire it, through the same retire dialog as in the Groups
  tab (a linked node's agent only where that node lets you retire it). Drop a
  drawing board or page on it to delete it, or a shell, background session or
  Other session to kill it. Each asks first. A row the bin can do nothing for,
  such as a process, shows no bin. An Other session drags only to the bin.
- Hover a tab to pop it out or close it, and hover a window to minimize it or
  close it.
- **⚙** on an agent, drawing board or page row opens the same edit menu its Groups-tab
  row has. An agent's menu starts with **move to** each other group (or Not in a
  group), then has its Groups ⚙ items for the group it is listed under. A drawing board's
  or page's menu has **Rename…**, **Move to group** and **Delete…**. A drawing board in
  no group is listed under **Not in a group**.
- **⋯** on a row, or a right click, opens its menu: **Attach** or **Open**,
  **Kill session…** for a background session or a group's shell, and on a
  drawing board **Download .excalidraw**, **End agents' sessions…** and **Delete
  drawing board…**. An agent's menu has **Stop…** while it runs or **Resume**
  while it is stopped, as its Groups row's status light, and **Retire…**, as
  its Groups row's retire; a linked node's agent has each only where that node
  grants it. Each destructive one asks first.
- A drawing board, page or process row has a lock at its right end: an amber closed
  lock, always shown, while agents can only read it, and a dim open lock on
  hover or keyboard focus while they can edit it. Click it to lock or unlock;
  see [Groups › Resources](dashboard-groups.md#resources). Agent rows have none.

## Opening a terminal

- **From [Groups](dashboard-groups.md#opening-a-terminal):** the focus icon on a
  row, `terminals & windows…` in its ⚙ menu, or click its directory.
- **From the group:** `🖥 open web terminal` in the group's ⚙ menu, or Ctrl-click (⌘-click on a Mac)
  its default directory.
- **From the keyboard:** Ctrl K (⌘ K on a Mac), then `terminal <group>` or `shell <group>`.
- **In the background:** Ctrl-click (⌘-click on a Mac) opens a pane without switching to it.

## Working with tabs

Each tab shows a live status glyph and, for agents, a **⚙** with the same menu as
the agent's ⚙ in Groups, so you can morph, move or clone without leaving the
terminal. A `!` on a tab opens the agent's newest unread notification. With a
pending permission request, a **🔑** opens the
[approval panel](companion.md#answering-permission-requests).

A tab shows the agent's name. When two open tabs have agents of the same name,
each gets the start of its group in front, such as `t/lead` and `c/lead`. A
terminal's title bar, and the tab's tooltip, have the whole `group/name`.

- **Reorder** by dragging. Drag one tab onto another to make a named, collapsible
  group. Like the tabs in them, groups belong to their browser window and end
  with it, so a reload starts without them.
- **Right-click a tab** (or Shift+F10) for `New group from this tab`, `Add to
  "<group>"`, `Remove from group`, `Open in separate window`, `Close tab`, `Close other tabs`
  and `Close all tabs`. Drawing boards, directory shells, group shells and running local agents add
  `Open in overlay`.
- **Right-click a group** for `Expand group` or `Collapse group`, `Rename group…`,
  `Ungroup tabs` and `Close tabs in group`. Double-click or press F2 to rename.
- **Rename a drawing board or a page** from its tab: double-click the tab or press
  F2 on it, and its name becomes a field. Enter saves the new title, Escape or
  clicking away keeps the old one. A terminal's, shell's or agent's tab has no
  such field (rename an agent the agent way), and neither has a process tab:
  its editor's own name field names the process.
- **Move** a terminal between three places, one at a time: a tab, an overlay window
  and a separate browser window. Each place offers the other two. A tab has **Open in
  overlay** and **Open in separate window**, an overlay window has **Open in the Collab
  tab** and **Open in separate window**, and a separate window has **Open in the Collab
  tab** and **Open in overlay**. Every
  overlay tab's right-click menu has the same two. Dragging a separate window's header
  back works like its button back to the dashboard. A separate window offers **Open in overlay** only while the dashboard that
  opened it is there to take it, and a terminal that can't float any more lands in a tab.
- **Drag a tab off the strip** to float it where you drop it. Once clear of the strip,
  the snap targets an overlay window's drag shows appear: let go on one, a room edge, an
  empty cell's box or a window's marker, and it snaps there instead. What can't float opens in
  a separate window instead: a peer's terminal and an offline agent. Drop it on an overlay window's title bar instead to join that window,
  where a marker shows. Overlay tabs drag back the same way, onto this strip or onto
  **Collab** in the main nav.
- **Float** a directory or group shell with **Open in overlay**. It
  moves, snaps and splits like a drawing board's window, on the same tmux session, and
  **Open in the Collab tab** returns it. Closing the window leaves the shell running. A peer's
  terminal stays a tab.
- **Float** a running local agent with **Open in overlay**. It moves to the
  same terminal window a tab dragged off the companion gets, and leaves the Collab tab: a
  terminal is in one place at a time. **⚙ > Open in the Collab tab**, or the same item on
  its tab's menu, returns it to the Collab tab.
- **`$`** after the last tab shows or hides costs next to agent names. It works
  separately from the one in Groups. Green is API spend, and muted italic `≈$…` is
  a subscription what-if estimate. A tab's tooltip always has its cost.

**⌨** in an agent terminal's floating tools, in this tab and in the companion, opens a
shell tab where the agent is working now: its worktree root, the directory its row shows.
Its tooltip names the directory. This is the same shell a click on that directory opens,
with the same group environment. It runs as you, outside the agent's sandbox, and the
agent can write to that directory, so look before running something it left there. On a
peer's agent the button needs `sessions.shell` on one of the agent's groups, and that peer
showing you the group's members, and is hidden otherwise; a restricted peer does not share
the directory, so the tooltip says where in words. A plain shell has no ⌨, and neither does a pop-out, which has no tabs to open
one in.

**Zoom** a terminal by pinching or Ctrl+scrolling over it or its floating tools,
or with **−**, **+** and **⟲** (reset) in the floating tools in its upper right
corner, which show the current size. The page stays as it is. Each terminal
keeps its size, separately in a Collab tab and in the companion, across reloads.
A zoom changes the rows and columns once the gesture ends, so the harness
redraws to the new size, and a session shared with other viewers fits the
smallest of them. A remote terminal normally fits its font to the peer's grid; a
zoom replaces that fit, scrolling if the grid no longer fits, and reset returns
to it.

A browser attach takes the session over from any other web view. Opening an agent
in the companion closes its pane here, and moving it here parks the companion's
tab until you bring it back.

## Sending things to an agent

- **✉ Message** (Ctrl M) queues a message instead of typing into the pane.
  It has an **Insert prompt…** picker for
  [saved prompts](dashboard-library.md#saved-prompts).
- **Files.** Paste them (Ctrl V, or ⌘ V on a Mac) or drag them in. The dashboard uploads them
  next to the session, inside its sandbox if it has one, and types their paths
  into the prompt. Folders are skipped. A plain shell only accepts PNG, JPEG and
  WebP images.

A slow upload shows a progress card with **Cancel** and **▁** to shrink it to a
small pill. For a remote node, the bar tracks bytes reaching this node, then the
hop to the other node with no percentage.

## Copying text

Select with Option-drag on macOS, or Shift-drag on Linux and Windows, to make a
browser selection. Harness copy commands reach your clipboard through OSC 52
after a supported copy gesture, although not every harness command works that way.
Windows created before passthrough support need `tmux -L tclaude set-option -w
-t SESSION:WINDOW allow-passthrough on`, or a new session.

## Images

*Experimental, off by default.* Turn on **Images in terminals** under
[Config › Experimental](dashboard-config.md#experimental) and restart the agent.
Claude Code then draws a small picture under a message with an attached image, in
fullscreen mode; click it to enlarge. Clicking a link to an image file still shows only the
file's name and size, because Claude Code sends no picture for that.

At launch tclaude briefly attaches a hidden tmux client that says it is the kitty
terminal, because Claude Code checks for image support only when it starts. Web
terminals of Claude Code agents say the same to tmux while the setting is on. It also
turns on tmux's `focus-events` for tclaude's tmux server, which stays on until that
server restarts. Limits:

- Agents in tclaude's own sandbox (tclaude-layer) get no images: Claude Code
  cannot ask tmux from there.
- A terminal without the kitty graphics protocol, such as a native terminal or a
  linked node's view of the same agent, may show odd characters where a picture is.
- Only agents started in the background, as from the dashboard, are set up this
  way. `tclaude session new` in your own terminal leaves it to that terminal.

## When a terminal drops

An agent you open right after spawning, resuming or relaunching it may not have
its pane yet. The terminal then shows **Waiting for <agent> to start…** and
attaches by itself once the pane is up. If the agent has not started within about
30 seconds, the pane says so and offers **Reconnect**.

Reconnecting is deliberately careful. A terminal that drops shows
**Reconnecting…** and redials a few times. A redial never takes the session back
from a terminal you have since opened somewhere else; that one keeps it, and this
pane says **detached**. After that, it only reattaches on its own after a proven
`agentd` restart. Otherwise you get a **Reconnect** button.

A terminal on a linked node's agent behaves the same way. When the agent is
restarted, resumed or reincarnated over there, the terminal shows **Waiting for
<agent> to start…** and attaches to the new session once the peer lists it. An
agent that is no longer running on the peer says **the agent is not running on
the peer**, with **Reconnect**.

`tclaude session attach` waits the same way: right after a launch it prints
`Waiting for session … to start...` and attaches once the pane is up.

When the tmux client goes away, the pane says why: **session ended** (the shell or
agent exited) or **detached** (the session lives on). By default, shell tabs close
when their session ends, because reconnecting would only start a fresh shell.
Agent windows and detached terminals keep their tab. Change this under **Auto-close
tabs** in [Config › Terminals & windows](dashboard-config.md#terminals-windows).

When the last tab closes, the dashboard moves to Groups, or to Chat if that was in view
later, unless you turn on
**Stay after last close** in the same section.

## Background sessions

Sessions running with no terminal attached are counted on the side panel, so
idle ones aren't left running by accident: on its **Filter ▾** button, on the
**Background** box in it, and, while the panel is folded, on its handle. The
count is hidden at zero.

The panel lists them, with **Background** ticked, under their agent's group,
each with its idle time (amber after a few hours).

- Click one, or **Attach** in its menu, to open it as a tab. **Attach all
  background** at the bottom of the Filter menu opens every one that can be
  attached, one at a time.
- **Kill session…** in its menu ends it, after asking.
- A drawing board with [drawing-board sessions](drawing-boards.md#drawing-board-sessions) has **End agents'
  sessions…** in its menu, which removes them and leaves the drawing board.
- Sessions the dashboard cannot attach (an earlier generation, a tmux session
  tclaude did not start, or one that is locked) are listed last, under **Other
  sessions**. Their tooltip has the `tmux attach` command to reach them from a
  shell, and their menu can kill them.

With linked nodes, peers' unattached agents and shells are listed too; which ones
depends on your [grants from that peer](fleet-ui.md).

## Terminals on other nodes

A remote terminal has the node's pill on its tab and a chip in its header naming
the peer and the mode, `⌨ interactive` or `👁 watch-only`. A watch-only view takes
no input or files. When someone else is attached you see `Also attached on
<peer>: …` with **Take over**. **Files** in the header browses, previews and
downloads files there.

To open a peer's shell, click a member's directory on that peer's row, or
Ctrl-click (⌘-click on a Mac) its group's default directory. The peer must grant `sessions.shell`
on the group; without it the path is dimmed and its tooltip says why.

## Processes in terminals

A pane whose agent is in a process run shows run icons at its top right and on
its tab. An icon opens the run's mini-graph, with actions to decide, reassign,
promote, pause and resume. See
[Processes](processes.md#in-the-dashboard).

## Dictation

The [companion's](companion.md#voice-and-dictation) **view**, **🎤** and **✎** float at
a terminal's top right, dimmed until the pointer is on them. Switching terminals,
leaving the tab or losing the connection stops the mic; the draft stays with its
terminal.

- **Agent terminals** work like the companion: the draft goes to the agent as a
  message, you can say "send now", and [send after silence](companion.md#voice-and-dictation)
  applies if you turned it on.
- **Plain shells** and shell sessions show only the mic. Enter or **Paste** puts the
  draft at the prompt as one line with no newline, so nothing runs until you press
  Enter in the terminal. Spoken send and send after silence are off.

The wake phrase works here too, for the terminal with focus.
