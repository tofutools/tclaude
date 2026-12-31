# Collab drawing boards

Draw the design together before anyone writes code. An agent can add a missing
step while you move boxes, then attach the finished diagram to a
[task](#putting-a-drawing-on-a-task).

## In the dashboard

Sketch a request going from an API to a database. Keep the board open while
you ask an agent what could fail.

In the dashboard:

1. In **Collab** open the side panel, then **＋ New ▾ → Drawing board…**.
2. Enter `Release plan` and click **Create**. An existing title opens its
   board, so check the group first.
3. Draw two boxes, label them API and DB and [join them](#connecting-shapes).
4. Open **Share → Invite agent**. Pick a running agent with permission to edit
   and ask it to add a cache between the boxes.

![Create a board and open the agent picker](assets/focus-board.png)

> **You, to the Steward:**
> **“Create a drawing board called Release plan. Draw API and DB as two boxes
> with an arrow from API to DB. Leave room below for notes.”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent drawing-board create plan --title "Release plan"
tclaude agent drawing-board add plan rectangle --x 100 --y 80 --w 160 --h 80 --text API --id api
tclaude agent drawing-board add plan rectangle --right-of api --link --text DB --id db
tclaude agent drawing-board show plan
```

</details>

Look for two labelled boxes joined by an arrow. If the editor
opens far from the drawing, press **Shift+1** to fit everything.

### Drawing

Press **R** and drag out a rectangle. Double-click inside to name it. Drag
from the interior to move it. Hold Ctrl (⌘ on Mac) while dragging to start a
selection inside a shape. Select two shapes to align them or three to space
them evenly.

### Connecting shapes

Drag from the midpoint of the API box's right edge to a point on the DB
box. Move DB to check the arrow follows it. If the arrow stays behind, drag
its end back to the connection point.

Try **elbow** for a right-angle bend. Check the path yourself because an
elbow can cross another box. Deleting a box leaves its lines loose at that
end. Undo to bring the connection back.

### Text on shapes and lines

Double-click an arrow and type “reads”. Press Shift Enter for another line
or Enter to finish. The label follows the arrow. Clear the text to remove
just the label.

### The context menu

Right-click a shape for actions on it. If it belongs to a selection the
action affects everything selected. Right-click a blank spot for board actions.

<details markdown="1">
<summary>Commands by selection</summary>

| On | The menu offers |
| --- | --- |
| A shape | Edit text, change kind, duplicate, copy, cut, front and back, stroke and fill, delete |
| A line or arrow | Edit label, routing, arrowhead on or off, duplicate, copy, cut, front and back, stroke, delete |
| Text or a pen stroke | Edit, duplicate, copy, cut, front and back, stroke, delete |
| Several | Alignment, duplicate, copy, cut, front and back, stroke and fill, delete |
| Blank drawing board | Add a shape or text there, paste there, select all, fit the drawing board to the view, undo and redo |

Arrow keys, Home and End move through it and Enter runs a row. Escape or clicking
away closes it. Bring to front and send to back hold across reloads and for
everyone on the drawing board. Anything you add lands on top; what an agent adds lands
above ordinary elements but under what was brought to front. Where the browser refuses to read the clipboard, Paste uses the
last copy made on this page.

</details>

### Picking a tool

Hover over a button for its key. Click the canvas first if you have several
boards open.

| Action | Key |
|---|---|
| Select or pan | **V** or **H** |
| Rectangle, ellipse or diamond | **R**, **O**, **D** |
| Arrow, line or pen | **A**, **L**, **P** |
| Text or eraser | **T** or **E** |
| Undo | **Ctrl Z** or **⌘ Z** |
| Fit everything or return to 100% | **Shift 1** or **Shift 0** |

### The minimap

Click the small map at the bottom right to jump to a teammate's edit.
Drag the viewport to pan. Scrolling over the map changes its own zoom.
Press **Shift 1** over the main drawing if you've lost your place.

## Permissions

Start with a [group board](#group-drawing-boards) for a team. Check access
before inviting an agent. The global `drawing-boards.read` and
`drawing-boards.write` permissions cover **every board**, including fleet maps
that can reveal task and PR names. The Steward receives both when summoned.

### Group drawing boards are their members'

Active members normally have `groups.resources.read` to inspect and export
the group's boards and `groups.resources.write` to change them. A deny can
remove inherited access. When access fails, check membership, the agent's
[permissions](dashboard-access.md) and the [operator lock](permissions-and-audit.md#the-operators-lock-on-a-resource).
A lock blocks agent edits even with a write grant.

## Agent commands

Use `tclaude agent drawing-board ls` to find the board, then
`tclaude agent drawing-board show plan` to find the shape IDs from the
[release plan](#in-the-dashboard). Try adding a backup and renaming it.

```bash
tclaude agent drawing-board add plan rectangle --right-of db --link --text Backup --id backup
tclaude agent drawing-board text plan backup --text "Nightly backup"
tclaude agent drawing-board show plan --json
```

<details markdown="1">
<summary>Find recent edits, lay boxes out and remove a shape</summary>

```bash
tclaude agent drawing-board show plan --since 12
tclaude agent drawing-board show plan --view
tclaude agent drawing-board layout plan --direction down
tclaude agent drawing-board rm plan backup
```

Replace `12` with the version printed by `show`. Removing a shape also
removes its label. Check the loose ends of any arrows left behind.
An agent has no undo. For a risky edit, [save a copy](#export) first.

</details>

## Drawing board sessions

Closing the tab leaves agent sessions running. To see the names, open the
[background list](dashboard-terminals.md#background-sessions) in Collab.
Choose **Open** to return to the board. **End** closes all agent sessions on
that board. The drawing stays and the next edit starts a new session.

An agent uses `tclaude agent drawing-board open plan` to join and
`tclaude agent drawing-board close plan` to end just its own session.
Participants can still get [activity mail](#drawing-board-activity).

## Export

Select shapes to export a detail or clear the selection for the entire board.
Use **File → Export PNG** for an image or **Export SVG** to enlarge a diagram.
Choose **File → Download .excalidraw** for a copy you can edit.
Use **Import…** in the board list to restore it as a new board. Unsupported
elements such as images can be skipped. Check the result before deleting
the original. **Delete drawing board…** is permanent.

Use `export` for a current rendering. A snapshot shows the last rendering
uploaded by the dashboard and may be stale.

```bash
tclaude agent drawing-board export plan -o plan.png
tclaude agent drawing-board export plan --elements api,db -o detail.svg
```

### Putting a drawing on a task

Choose **File → Attach to a task…** and search by title or ID.
Attaching the same view to the same task updates the file. Select **Post it
as a new comment** for a separate record.
Anyone with task access can see the image. **Edit in drawing board** opens the source.
A peer board has no attachment dialog. Export a reviewed copy first.

```bash
tclaude agent drawing-board export plan --attach-to tk_4f0a --comment "Review the API flow"
```

Replace `tk_4f0a` with the task ID from your [task board](taskboard-guide.md).

### A linked node's drawing boards, for agents

Use `tclaude agent drawing-board ls --node bob` to find shared boards, then
`tclaude agent drawing-board export plan --node bob -o plan.png`. Check the
[node's grants](federation-peers.md#agent-peer-views-lifecycle-and-settings-on-a-peer)
before attaching a copy to a local task.

## Elements and merging

Two people can edit different boxes at the same time. For edits to the
same box, refresh with `show` before trying again. Undo can skip a shape that
someone else has since changed. Agents should read the latest version before
using `patch`.

<details markdown="1">
<summary>Version rules for custom editors</summary>

Changes merge per element. A higher `version` wins. On a tie the lower
`versionNonce` wins. Increment the version when patching an element. Use
`show --since` with the last board version to include deletions. The
`move`, `text` and `rm` commands handle versions for you.

</details>

## Drawing board activity

Online participants receive mail headed `[drawing-board <id>]` when you
edit. If it mentions region 3, the agent can inspect that change with
`tclaude agent drawing-board snapshot plan --region 3 -o change.png`.
If the region has expired, drop `--region 3` for the latest full snapshot.

## Group drawing boards

Pick a group in the editor header. Check membership before you move the board.
Online members get an invitation. **No group** removes group access.
Archiving or deleting the group leaves the board ungrouped.

See [Permissions](#permissions) if an agent can see the invitation but
can't open the drawing.

## A peer's drawing boards

Open the peer in Fleet and look under **Groups** for its shared boards.
Check **Remote drawing board** for the machine, group and edit rights.
If a change is refused it rolls back. Have the peer check the lock and grants,
then reopen. A disconnected peer can leave the last copy on screen.

## Mapping the fleet

Would search go faster with ben’s help? Sketch the idea before changing
anyone’s group.

In the dashboard:

1. Ask the Steward to draw the fleet on a board called `staffing`.
2. In **Collab**, open **Filter** in the side panel. Include **Closed**
   and **Drawing boards**, then open **Staffing**.
3. Choose **Arrow** and drag from ben’s card to the search column.
4. Ask the Steward to read back the proposed moves. Check the list before
   approving any membership changes.

![Propose a move from webshop to search on the staffing board](assets/plan-staffing.png)

> **You, to the Steward:**
> **“Draw the fleet on a board called staffing. Read back the moves I draw
> and wait for me to confirm them.”**

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent drawing-board from-fleet staffing
tclaude agent drawing-board fleet-changes staffing
```

</details>

Reading the proposals leaves the team intact. Drawing the map again
returns cards to their current positions. Both operations need `fleet.read`
and the corresponding global board permission.

## Sketching a process

Run `tclaude agent drawing-board from-process flow review` to sketch the
`review` template. Follow an arrow back from a decision to see where rework
goes. Drawing a second template on the same board replaces the first sketch.
Your own notes stay. Save approved changes in the [process template](processes.md).
Drawing requires `drawing-boards.write` and `process.templates.read`.

## Presence

Check the chips at the top to see who's looking or drawing. Zoom to a
problem area and ask an agent to run `tclaude agent drawing-board show plan --view`
while you stay there. If the view expires, move the canvas and ask again.

## Storage

The daemon keeps the board and undo history. Choose
[Download .excalidraw](#export) for an editable copy. A PNG keeps just
the picture.

## HTTP routes

For scripts, prefer the [agent commands](#agent-commands). A 404 on an
export can mean an unknown element ID. For a 422, check that the selected
region contains something.

<details markdown="1">
<summary>Dashboard and agent endpoints</summary>

The dashboard uses `/api/drawing-boards` (list, create, read, patch, delete, snapshot
upload and download, export, participants, events, view, group and undo), and
`DELETE /api/drawing-boards/{id}/sessions` to end a drawing board's sessions. A federation
peer's dashboard view reaches only the list, create, read, patch, title and
group routes, for the drawing boards of the groups it was granted (see
[A peer's drawing boards](#a-peers-drawing-boards)). Agents use `/v1/drawing-boards`: `GET /v1/drawing-boards`, `POST /v1/drawing-boards`,
`GET /v1/drawing-boards/{id}` (`?since=N`), `PATCH /v1/drawing-boards/{id}`,
`GET /v1/drawing-boards/{id}/snapshot`, `POST /v1/drawing-boards/{id}/export`, and `POST` and `DELETE /v1/drawing-boards/{id}/session`
for the caller's own session.

</details>
