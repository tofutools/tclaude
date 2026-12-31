# Wheels of context

This joke feature injects random context into an agent’s conversation.

A wheel of context is a named list of entries that a draw picks one from.
Each entry has a short **subject** and a **text** of up to 16 KB, kept as
written, line breaks included. Wheels have two uses:

- **Reminders that rotate.** A cron job or a trigger can draw one entry from
  a wheel into the message it sends, with a draw per recipient, so each
  agent gets a different reminder rather than the same fixed text every time.
- **An agent's own memory.** An agent keeps wheels of its own, for example
  lessons learned or things to check before opening a PR. It adds entries as
  it goes and draws one back when it wants one, or has a cron job draw for it.

## Drawing

A wheel draws in one of two modes:

- **weighted** (the default): each draw picks an entry with a probability
  proportional to its weight.
- **bag**: every entry comes round before any comes round again. A
  recipient's bag holds each entry's slips, one slip per started ten weight
  (so 1 to 10 slips), and a draw takes one slip out. When the bag is empty,
  a new round is dealt.

Weights run from 0 to 100. Weight 0 **parks** an entry: it stays on the wheel
but is never drawn. **No repeat** never draws the same entry twice in a row for
a recipient, as long as another entry can be drawn. A new entry has weight 50. A
wheel holds at most 500 entries; a subject is at most 200 characters.

Every recipient (an agent) has its own state on a wheel: its bag and the
entry it last drew. A draw with no recipient, such as the operator's manual
draw, uses a shared state of its own.

Adding an entry does not reset the bags: the new entry's slips are shuffled
into every recipient's current round. A change that would make the current
bags unfair resets them, and the next draw deals a fresh round. Such a
change is changing the mode, changing an entry's weight, or removing an
entry. Renaming the wheel and editing an entry's text do not reset the bags.

A **dry run** (a preview) shows the next draws without moving anything on.
Every real draw is logged: the wheel, the entry, its subject and text as
they were when drawn, the recipient, and what drew it (`cron`, `trigger` or
`manual`, with the job or rule id). A cron job's or trigger's draw also
records the message it went out in.

A wheel can be switched off with `tclaude agent wheels edit <wheel> --enabled off`.
A job or trigger whose wheel is off, empty or not readable for its owner sends
nothing, and its run says `wheel_unavailable`. `tclaude agent cron add --wheel
<wheel>` makes a schedule that draws from it.

## Who can do what

A wheel is a group resource, like a drawing board, under the same access
rules (see [Groups › Resources](dashboard-groups.md#resources)):

- The **operator** reaches every wheel.
- The **agent that owns a wheel** reads and changes it with no grant. A
  wheel an agent creates is its own, unless it creates a shared one.
- Anyone else needs `wheels.read` or `wheels.write` (or a `resources.read` or
  `resources.write` grant that reaches the wheel). For a wheel linked to a
  group, `groups.resources.read` and `groups.resources.write` in that group
  are enough, and membership implies them.
- An **operator lock** (resource kind `wheel`) refuses every agent change,
  the owner's included, except by an agent to which you gave
  `groups.resources.lock`. Draws still work.
- What **your own** schedule for a group, or your own trigger, draws goes out
  as your message. As agents can edit a wheel, the drawn text starts with a
  line that names the wheel. Lock the wheel to send its entries as your own
  words, without that line: read them first.
- Drawing for another agent, or previewing its draws, needs write access:
  that is its bag. Drawing for yourself needs read access. A recipient is an
  agent id.

A wheel that a cron job or trigger draws from cannot be deleted. The refusal
names what uses it. Retiring or deleting an agent deletes the wheels it owns,
unless the operator keeps its dependents. A wheel something still draws from
is kept, with a warning. A wheel whose owner is gone without that cascade
becomes the operator's.

## The CLI

`tclaude agent wheels` manages wheels from the command line. A `<wheel>` is
its id (`whl_…`) or its name, looked up among the wheels you can read, your
own first.

```bash
tclaude agent wheels add lessons --mode bag --no-repeat
tclaude agent wheels entry add lessons --subject "Flaky tests" --file lesson.md
echo "Re-read the brief before reporting done." | tclaude agent wheels entry add lessons --stdin
tclaude agent wheels draw lessons            # one entry, for you
tclaude agent wheels draw lessons -n 5 --dry-run
tclaude agent wheels show lessons --draws 10
tclaude agent wheels edit lessons --weight 12=0   # park entry 12
tclaude agent wheels entry rm lessons 12
tclaude agent wheels ls --mine
tclaude agent wheels rm lessons
```

`wheels add` also takes entries: `--entry <text>` (repeatable), or a file
with `--file` or `--stdin`. In a file, entries are separated by lines that
are exactly `---`, and an entry may start with a `Subject: …` line.

## The API

The routes are the same under `/v1` (agents and the CLI) and `/api` (the
dashboard):

| Route | What it does |
| --- | --- |
| `GET /wheels` | The wheels the caller can read (`?group=`, `?owner=<agent id>` or `owner=me`). |
| `POST /wheels` | Create a wheel: `name`, `description`, `mode`, `no_repeat`, `enabled`, `group`, `entries`. An agent passes `owned: false` for a shared wheel; the operator may name an `owner`. |
| `GET /wheels/{id}` | One wheel with its entries, `locked` and `used_by`. |
| `PATCH /wheels/{id}` | Change a wheel. `revision` is required, as a compare-and-set token. `entries` replaces the whole list; an entry with an `id` is kept. A stale revision answers 409 `revision_conflict` with the current wheel. |
| `DELETE /wheels/{id}?revision=N` | Delete a wheel. Answers 409 `wheel_in_use` with `used_by` while a cron job or trigger draws from it. |
| `POST /wheels/{id}/entries` | Append one entry (`text`, `subject`, `weight`), without compare-and-set. |
| `DELETE /wheels/{id}/entries/{entry}` | Remove one entry. |
| `POST /wheels/{id}/draw` | Draw `n` entries (1 to 100) for `recipient` (the calling agent by default), or preview them with `dry_run`. |
| `POST /wheels/{id}/preview` | A dry run of `n` draws (10 by default). |
| `GET /wheels/{id}/draws` | The draw log, newest first (`?limit=`, 500 at most). |

The lock goes through `POST /api/resource-locks` with `kind: "wheel"`, or
`tclaude agent resources lock|unlock wheel <id>` in your own terminal. An agent
cannot set or clear it.
