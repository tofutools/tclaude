---
name: taskboard
description: >-
  Read and work a group's Task board via `tclaude agent taskboard`: see what
  your group is doing now and next (ls, show, activity, comment), capture and order tasks
  (add, edit, move, promote, demote, block, drop, done), track your own work
  (add it assigned to yourself), take an unassigned task or have one assigned
  to you, and report done or failed on it (take, release, report), and give
  the operator a task your work waits on (add --assignee operator --blocks),
  or ask the operator a question with choices on a task and get the answer
  back (ask-operator <task> [--wait]).
  Use when a `[taskboard]` mail arrives in your inbox, when the
  operator or your lead says "put it on the board", "what's next for the group",
  "take the next task", "track your work on the board", or when you finish or give up on a task you were
  assigned. Not the backlog: long-term work belongs in the external tracker
  (awb, Linear or similar). Not for Collab drawing boards (that is agent-drawing-board)
  or the task-reference link (agent-task).
---

# Task board

The group's Task board is the short-term view of what is happening now and next (about ten tasks). It is not the backlog. The backlog is the external tracker (awb, Linear or similar). Add a ref when you create a task from the tracker. If a task is paused for longer, drop it from the board and park it in the tracker; its ref stays in the board's history. Report done or failed on tasks assigned to you; reporting does not end your session.

## The loop

```bash
tclaude agent taskboard ls                 # your group's board: the queue (next), then ideas (--backlog: the parked tasks too)
tclaude agent taskboard ls --mine          # the tasks assigned to you, in every group
tclaude agent taskboard show tk_1a2b3c4d   # brief, ref, dependencies, who holds it, and its dashboard link
tclaude agent taskboard take tk_1a2b3c4d   # take an open, unassigned task yourself (an idea is promoted)
# … do the work …
tclaude agent taskboard report done --note "merged #4126"
tclaude agent taskboard report failed --note "CI image lacks bubblewrap"
tclaude agent taskboard release tk_1a2b3c4d   # give it back without a report
```

- When a task is assigned to you, an inbox message from the assigner
  (`[taskboard] assigned to you by …: <group> · tk_… "title"`) carries the brief
  and the exact report commands. You don't need anything else.
- So when you assign one, put everything into the brief and send no message besides:
  the assignee would read it all twice. Add to it later with a comment, which reaches them too.
  Assign it before they begin: only who holds a task can report on it. If you forgot, assign it
  now, or they `take` it.
- If the board has a custom column such as *In review* or *In CI*
  (`tclaude agent taskboard columns ls <group>`), move your task there when
  you open its PR and are waiting on review, CI or merge:
  `tclaude agent taskboard move tk_… --stage in-review`. A task in a custom
  column never raises "went idle without reporting". Report done when it
  merges. A cordoned column (`columns ls` marks it) takes no new task; a
  hidden one still takes moves but the board does not draw it.
- `report` names the task with `--task`. You can leave it out when exactly one
  live task is assigned to you.
- `done` closes the task. `failed` gives it back and counts a failure; after
  three failures the task is blocked for the lead to decide. A repeated report
  is acknowledged, not counted twice. A report after you were unassigned is
  refused (`not_assignee`).
- Reporting never ends, retires or stops you. You stay in the group and can
  take the next task.
- If you sit idle on an assigned task without reporting (5 minutes by
  default), the task shows as stalled, whoever assigned it is told, and you
  get a `[taskboard] you went idle without reporting: …` nudge. Report, or carry
  on if you are still on it; starting a new turn clears it. Nothing fails or
  is taken from you.
- A task can carry files (screenshots, logs, specs). `show` and the brief list
  them; `tclaude agent taskboard attachments tk_… --save <dir>` writes them out
  for you to read.
- Talk about a task on the task itself: `tclaude agent taskboard comment add tk_… "markdown"`
  (`--body "…"`, `--file note.md`, `--stdin`, `--attach f`). `activity tk_…` shows the comments and every change,
  oldest first. A `[taskboard] … comment by …` mail means someone commented on a task you hold
  or created; answer with `comment add`. You can edit or remove only your own comments
  (`comment edit|rm tk_… #id`).
- A comment goes as a message to the agent that has the task and the one that made it, by itself, and a
  report to the agent that assigned it to you. So don't send them the same again with `agent message`: it
  wakes them twice. `comment add` names who got it (not with `--peer`). Anybody else you want to tell you
  can still write to.
- You can take any open, unassigned task, an idea included. A task assigned to
  someone else is theirs: ask whoever leads the group to reassign it.
- A task can be given to you without being started: `[taskboard] an idea for
  you to triage` or `[taskboard] queued for you`. It sits in your lane, shows
  `@you (not started)` in `ls`, and never stalls. `taskboard start tk_…` starts
  it (in progress); `taskboard hold tk_… [--idea|--next]` puts a started one
  back; `release` gives it back.

## Tracking your own work

When you are asked to track your work on the board, put each piece of work you
start on it, assigned to yourself, and report on it when it ends:

```bash
tclaude agent taskboard add <group> "fix the flaky retry test" --ref tcl-a1b2c3   # assigned to you, in progress
tclaude agent taskboard block tk_… --reason "waiting on review"                  # your own task
tclaude agent taskboard report done --task tk_… --note "merged #4200"
```

As a member you hold `taskboard.own` on your group's board: what you add is
assigned to you, and you change only your own tasks. Adding an unassigned
task (`--next`, an idea), importing, reordering and changing others' tasks
need `taskboard.write`, which owners have. If you hold write, `add --mine`
assigns the new task to you.

## When your work waits on the operator

Blocking your task does not reach the operator: *Blocked* only means
blocked. The operator sees what is assigned to them (their lane, *You*, and
the questions asked of them). When you need the operator to answer something
or do a step before your task can go on, give the operator a task and make
yours wait on it, in one call:

```bash
tclaude agent taskboard add <group> "Which colour for the lane?" --body "amber or purple; see the mock" \
  --assignee operator --blocks tk_mine
```

The new task lands in the operator's lane on the dashboard ("You"). Your task
gains it as a dependency and is blocked with the reason `waiting on operator:
<title>`. When the operator closes it as done, your task is reopened and you
get a `[taskboard] unblocked: tk_… is done` mail with the operator's closing
note; read their comments with `taskboard activity tk_…`. The operator's
comments on it come to you as mail too.

- Something for the operator to look at when it can, that nothing waits on:
  `add <group> "…" --assignee operator --idea` puts it in the operator's
  ideas, not counted as waiting on them. `--next` queues it, still waiting.
- To ask a question with choices and get the answer back, ask it on your
  task: `ask-operator tk_mine "question?" --option "A: why" --option B
  [--recommend 1] [--multi] [--block] [--wait 10m]`. It is an entry of the
  task's activity (Q1, Q2…) and shows in the operator's lane; `--block`
  blocks your task until the answer. The answer is recorded under the
  question and comes as `[taskboard] answered Q1: …` mail (picks, words,
  JSON); `--wait` prints it, or exits 6 when it does not come in time.
  Without options the operator answers in words. A question can also be
  dismissed (`[taskboard] dismissed Q1: …`): nothing was chosen, so take no
  option as decided. Your task is open again; go on without it, or ask
  something else. Withdraw an open question
  by deleting its entry (`comment rm tk_mine <#id>`). `ask-operator <group>
  "question?" [--blocks tk_mine]` makes a new task for the question instead.
- To show the operator an image (a screenshot, a mock) with a question,
  attach it: `ask-operator tk_mine "Which layout?" --attach a.png --attach
  b.png --option A --option B`. The files land on the task and the Answer
  dialog previews them with the question; `--attach-existing '#13'` names
  one already on the task. Never paste a local path into the body instead:
  the operator reads the board in the dashboard, maybe on another device,
  and cannot open it.
- Two steps work too: `add … --assignee operator`, then
  `block tk_mine --on tk_…`. A task blocked with a plain `--reason` is not
  reopened for you; you only get mail.
- This complements `notify-human` and `--ask-human`; use it for something that
  can wait on the board rather than a popup now. A `notify-human` question
  (options, or a subject ending in `?`) and a pending `--ask-human` prompt
  also show on your current task (or a new operator task) as a mirror: the
  answer still comes to you only the usual way, and you do not withdraw the
  mirror on the board.
- You may ask about your own work under `taskboard.own`. Handing the operator a
  task someone else holds needs `taskboard.assign`.
- You can edit, block or drop (withdraw) an operator task you asked. Only the
  operator (or a `taskboard.assign` holder) closes it as done; you do not
  `report` on it.
- `operator` always means the operator of the node that holds the board: with
  `--peer bob` it is bob's operator.

## Capturing and ordering

```bash
tclaude agent taskboard add <group> "title" [--ref tcl-a1b2c3|LIN-12|URL] [--next] [--body-file brief.md] [--attach shot.png]…
tclaude agent taskboard edit tk_… --resolve-ref   # link a Linear (or awb) ref that has no link yet
tclaude agent taskboard add <group> "title" --assignee <agent>      # starts in progress (assigned); --blocked "why" starts blocked; --done logs finished work
tclaude agent taskboard assign tk_… --to <agent> --note "First of all, look at the log."   # your words, first in their message and a comment (add --assignee takes --note too)
tclaude agent taskboard add <group> "title" --thread po_…           # out of a chat thread: the thread then shows the task and its stage
tclaude agent taskboard attach tk_… <file>…   ;   detach tk_… <name>   # at most 10 files, 4 MiB each
tclaude agent taskboard move tk_… --top | --before tk_… | --after tk_…
tclaude agent taskboard promote tk_…   ;   tclaude agent taskboard demote tk_…   # one step: backlog ⇄ idea ⇄ next
tclaude agent taskboard backlog tk_…   ;   move tk_… --stage idea   # park a task, and bring it back
tclaude agent taskboard block tk_… --reason "waiting on review"   ;   unblock tk_…
tclaude agent taskboard drop tk_… --reason "parked in awb"
tclaude agent taskboard reopen tk_… [--next|--idea] [--assignee <agent>|--unassign]   # a done task needs more work
tclaude agent taskboard archive tk_… [--reason "…"]   ;   unarchive tk_…   ;   ls <group> --archived   # out of the history, kept
tclaude agent taskboard archive <group> --done [--dropped] [--older-than 7d]   # tidy the done / dropped tasks (taskboard.write)
tclaude agent taskboard move-to-group tk_… <other-group>[@<peer>] [--clone] [--stage next]   # @peer: created there, then dropped here
```

### Briefs and comments are Markdown

A brief (`--body` / `--body-file`), a comment, and an `ask-operator --body`
render as Markdown wherever the board shows them: headings, bold and italic,
lists, task lists (`- [ ]`, `- [x]`), quotes, code spans and blocks, tables
and links. A file you `--attach` to the task (or to the comment) shows
inline where you write `![name](file.png)`, by its name. Write a brief so it
scans on the card:

```markdown
## Goal
The lane tint reads as *yours* at a glance.

## Done when
- [ ] amber tint on the operator's lane
- [ ] screenshot in the PR

![mock](mock.png)
```

```bash
tclaude agent taskboard add <group> "Tint the operator's lane" --body-file brief.md --attach mock.png
```

With `taskboard.write`, new tasks land unassigned in the ideas unless you pass
`--next` (or `--mine` / `--assignee`). Keep the board short.
When something will not happen soon, make sure the tracker has it, then
`drop` it.

### A task that follows a process

A task can run a saved process (a way of working: review loop, release
train). The run carries the task: its text is the `task` param and its id
`task_ref`. The task card shows the run's step, and the run's end settles
the task: completed → done, failed → blocked with the reason. "Use process
X for this idea" means:

```bash
tclaude agent taskboard add <group> "title" --process X   # adds the task and starts X for it now
tclaude process run X --task tk_…                          # start X for a task already on the board
tclaude agent taskboard edit tk_… --process X|none|default # what it follows once started
tclaude agent taskboard options set <group> process=X      # the board's default way of working (unset by default)
```

With a board default, a new task follows it and the run starts when the task
is taken or started; `--process none` opts one task out. A task runs one
process at a time. Choosing a process needs `process.runs.start` in the
group.

### Deferring: the backlog

The backlog is a stage before the ideas, for work that is deliberately
deferred. Use it when a task waits on time, not on work: a later release,
a migration window, or "after the refactor lands". A parked task is never
started, queued or nudged. It is in no lane, and a plain `ls` hides it
behind a `+N in backlog` line.

```bash
tclaude agent taskboard backlog tk_…              # park it (move --stage backlog does the same)
tclaude agent taskboard add <group> "…" --backlog  # capture it parked
tclaude agent taskboard ls <group> --backlog       # see it
tclaude agent taskboard promote tk_…              # back to the ideas (or move --stage idea|next)
```

Parking a started task holds it: it keeps its assignee, not started. With
`taskboard.write` you may defer any task. Under `taskboard.own` you may defer
only your own. A task that waits on something outside the board (a review, an
answer) is `block`ed, not parked. Work off the board for good is `drop`ped.

### When you are asked for tasks

A `[taskboard] task request from …: <group>` message (the dashboard's
*+ New task › Ask an agent*, or `taskboard ask`) carries a request in prose.
You are asked because you hold `taskboard.write` there. Turn it into one or more well-formed tasks with `taskboard add`: a one-line
title, a short `--body` brief, a `--ref` where there is one, and `--next` only
when it is clearly next. If the request came with files, save them
(`tclaude agent inbox attachment <message id>`) and put each on its task with
`--attach`. Create the tasks only; do not start the work. Then reply to the
message with the task ids.

## Permissions

- Members read their own group's board and track their own work on it
  (`taskboard.own`): add tasks assigned to themselves, change and close their
  own tasks, take unassigned ones, and comment on any. Everything else that
  changes the board needs `taskboard.write`. Owners have it, and a group grant
  of it gives every member of a group the broad rights. `self.taskboard` is a
  deprecated alias of `taskboard.own`.
- If the board is locked (`groups set-taskboard-writers`), only the listed
  writers, owners and agents with an explicit grant may change it or take
  tasks. Reports are never locked.
- Assigning another agent, taking a task back from it, and closing a task
  assigned to someone else need `taskboard.assign`. Group owners have it for
  their groups. Giving the operator a task about your own work (a new task,
  or one you hold) needs only `taskboard.own`; any other task needs
  `taskboard.assign`.
- Moving a task to another group needs `taskboard.transfer` on that group (its
  owners have it) and, on the source, `taskboard.write` for your own task or
  `taskboard.manage` for someone else's. `--clone` needs only read on the
  source. A move drops the task's dependencies and unassigns an assignee who
  is not a member of the new group.
- A board's options (`taskboard options show|set|reset`: the idle check,
  messages and limits) have their own slugs. Members read their own group's
  (`taskboard.options.own.read`); changing them needs
  `taskboard.options.write`, which owners have (`taskboard.manage` implies
  it), or `taskboard.options.own.write` on your own group's board.
  `taskboard.write` does not change them.
- Another group's board needs `taskboard.read` / `taskboard.write`, scoped with
  `--scope group=<name>`. Without access, a task id from that group is reported
  as not found.
- Every changing verb accepts `--ask-human 60s` to ask the operator on a
  denial.

See `docs/taskboard.md` for the full reference.
