# Terminals and Collab

Open two agents side by side to compare their work, send a file to one, or
step in when an agent needs help. Check the name on the active tab before
typing. Your keystrokes go straight to that session.

## The home

Open **Collab** with no tabs and choose a waiting agent, or **Open side panel**
if you see **Nothing open**. You can also start a [drawing board](drawing-boards.md)
or review a [live page](live-page.md) here.

## The side panel

Use **Filter ▾** to show agents that need you. Expand a group, then click
a name. If someone is missing, clear the filter and check **Background**.

Use **＋ New ▾** for a shell, agent or board. Right-click a row for actions.
Dragging an agent into another group changes the team it belongs to.
Check the destination before dropping it. **Kill session…** ends a shell
and can discard work. Use **Attach** first to see what is running.

## Opening a terminal

To see what an agent is doing, open its existing session.

In the dashboard:

1. In **Groups**, click the eye beside ben to open his running session.
2. Read the last command and its output. Close the tab to leave ben working.

![See what the agent is working on in Collab](assets/working-terminal.png)

> **You, to the Steward:**
> **“Open ben's running session in the browser so I can read the last test failure.”**

For a separate shell, use the group's **⚙ → open web terminal** or search for
`shell hello` in the [command palette](dashboard.md#command-palette).

On your phone, open the agent’s terminal from **Groups**. Read the prompt
before using the keys below it.

![Open a terminal from a phone](assets/phone-terminal.png)

## Working with tabs

Drag tabs to reorder them or drop one on another to group them.
Right-click for grouping, moving and window options. Drag a tab off the strip
to float it over the dashboard.

To rename a board or page, double-click its tab or press F2.
Press Enter to save or Escape to cancel. Reloading clears tab groups.

Click **!** for the latest unread notification or the key for an
[access request](dashboard-messages.md#access-requests). The agent's ⚙ menu
works as it does in [Groups](dashboard-groups.md#the-agent-menu).

Closing a tab can leave a session [running in the background](#background-sessions).
Check there before starting another copy. To compare a terminal with
a diff, choose **Open in overlay** where available. To return to the strip,
use **Open in the Collab tab**.

## Sending things to an agent

Choose **✉ Message** (**Ctrl M**) to queue an instruction while the agent
is working. Use **Insert prompt…** for [saved text](dashboard-library.md#saved-prompts).
For an interactive choice, press the requested key in the terminal itself.

Drop a file or paste it with **Ctrl V** (**⌘ V** on Mac). Wait for the path to
appear in the prompt, add your instructions and send. Folders are skipped.
Plain shells accept only PNG, JPEG and WebP images.

## Copying text

Drag over the text. It is copied when you let go.

Gemini in its full-screen mode (`ui.useAlternateBuffer`) doesn't copy that way.
There, hold **Option** on Mac or **Shift** on Linux and Windows while you drag.
Then use your browser's Copy command.

## Images

*Experimental, off by default.* Turn on **Images in terminals** under
[Config › Experimental](dashboard-config.md#experimental) and restart the agent.
Claude Code then draws a small picture under a message with an attached image, in
fullscreen mode; click it to enlarge. Clicking a link to an image file still shows only the
file's name and size, because Claude Code sends no picture for that.

If the preview is missing, check that Claude Code started in the background
and outside tclaude's own sandbox. You can still send the file path.

## When a terminal drops

**Waiting for … to start** usually clears by itself. After about 30 seconds,
check [Groups](dashboard-groups.md) for a failed start before clicking **Reconnect**.

| Status | What to do |
|---|---|
| **Reconnecting…** | Give the dashboard a chance to retry. |
| **Detached** | Check for the session on another screen before reconnecting here. |
| **Session ended** | Resume the agent or start another shell. |

To keep the workspace after closing the final tab, use
[Config → Terminals & windows](dashboard-config.md#terminals-windows)
and choose **Stay after last close**.

## Background sessions

Tick **Background** under **Filter ▾** to see how long each session has been
idle. Choose **Attach** to inspect one. **Kill session…** ends the session and
can discard unsaved work.

Under **Other sessions**, hover over a session the dashboard cannot attach
to find its tmux command. Check why it is locked before connecting.

For a drawing board, **End agents' sessions…** keeps the
[board](drawing-boards.md#drawing-board-sessions).

## Terminals on other nodes

A remote terminal has the node's pill on its tab and a chip in its header naming
the peer and the mode, `⌨ interactive` or `👁 watch-only`. A watch-only view takes
no input or files. When someone else is attached you see `Also attached on
<peer>: …` with **Take over**. **Files** in the header browses, previews and
downloads files there.

## Processes in terminals

A pane whose agent is in a process run shows run icons at its top right and on
its tab. An icon opens the run's mini-graph, with actions to decide, reassign,
promote, pause and resume. See
[Processes](processes.md#in-the-dashboard).

## Dictation

Click the microphone at the top right. Check your draft before sending it.
In an agent terminal, “send now” sends a message and automatic sending can be
enabled in [Voice](companion.md#voice-and-dictation).

In a shell, **Paste** puts the text on the command line. Read it before pressing
Enter. Switching tabs stops the microphone and leaves the draft in its terminal.
