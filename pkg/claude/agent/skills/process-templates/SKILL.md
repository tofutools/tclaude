---
name: process-templates
description: >-
  Create, inspect, validate, and safely CAS-edit tclaude ProcessTemplate YAML
  through `tclaude agent process-templates`. Use when a human asks an agent to
  design a process from scratch, change an existing process flow, add or revise
  nodes/performers/params/edges, preserve editor layout during conversational
  edits, or resolve a stale process-template save conflict. Covers the complete
  authoring shape, distinct process.templates.read/manage permissions, the
  show-edit-validate-save workflow, and execution-safety boundaries.
---

# Author process templates

Treat a process template as untrusted, declarative YAML. Authoring and saving
never starts a run, spawns an agent, or executes a program. Use only the
agentd-backed commands below; do not write directly into the process store.
To start, watch, unblock or report on runs of a saved template, use the
process-runs skill.

## Permissions

A scribe needs both independent slugs:

- `process.templates.read` for `ls`, `show`, and `validate`. The optional
  default-permission installer grants this low-risk read slug. When it is
  absent, use `--ask-human 30s` on the individual read command for one-shot
  approval instead of asking the human to run the command manually.
- `process.templates.manage` for `save` and `import`. It is not
  default-granted. Ask the human to grant it, or use `save --ask-human 30s`
  for one-shot approval.

Manage does not imply read. Owning a group does not imply either one — group
ownership confers only the read-only `process.runs.read`, never template
authoring. Do not request execution, group-template, or other
permissions for authoring. A 403 names the missing slug; do not loop on it.

A grant may also be **scoped**. `process.runs.manage` in particular can be
narrowed to named templates (`--scope process_template=release-train`), so an
agent that holds it for one template gets an ordinary 403 on another — the
grant simply does not cover that action. `tclaude agent permissions ls` shows
each grant's scope; when yours is narrower than the work, ask the human to
widen it instead of retrying.

## Safe workflow

### Discover what exists

```bash
tclaude agent process-templates ls          # human table
tclaude agent process-templates ls --json   # {"templates": [...]} on stdout
```

Prefer `--json` when you are deciding programmatically: it emits the whole
bounded listing as one document, so never scrape the table columns. Each entry
carries:

| Field | Always present | Meaning |
|---|---|---|
| `id` | yes | Stable template key. |
| `name`, `description` | no | Omitted when the template declares neither. |
| `versionCount` | yes | Number of stored versions. |
| `latestVersion` | yes | The current head version (see below). |
| `versions` | yes | Every stored version, newest first; `[]` when there are none. |
| `listed` | yes | `true` for a library template; `false` for a draft saved to a group but not published (what the human has open in a group's inline editor). `ls` lists both; `--library` leaves drafts out. |

A version object carries `ref`, `semanticHash`, `sourceHash`, and `storedAt`.
It also carries `actor` and `authoredAt`, but **both are optional and omitted
for legacy or hand-written versions** — treat a version without attribution as
normal, never as malformed, and never require those keys.

`latestVersion.sourceHash` is a listing snapshot, not a CAS token: always take
the `sourceHash` you save with from a fresh `show`.

### Edit an existing template

Always start from the current head and preserve the complete document:

```bash
tclaude agent process-templates show release-flow > /tmp/release-flow.yaml
# Read the leading "# tclaude sourceHash: ..." comment, then edit the YAML.
tclaude agent process-templates validate --file /tmp/release-flow.yaml
tclaude agent process-templates save --file /tmp/release-flow.yaml \
  --expect-source-hash <hash-from-show>
tclaude agent process-templates show release-flow
```

`show` emits valid YAML. Its three leading comments carry `currentRef`,
`sourceHash`, and `semanticHash`; comments may remain in the edited file.
Run `validate` before `save` and read its findings. After saving, re-show and
verify.

### Save work in progress

A template does not have to be finished to be saved. Graph and semantic errors
(a node without a performer, parallel branches that never join, a missing
route) are advisory on save: the version is stored with its diagnostics, shows
up in the dashboard's process editor, and simply cannot run until the errors
are fixed. Saving never starts a run. When a human is co-editing with you,
save each agreed step as a draft so the step reaches their editor. Unsaved
edits in your local YAML file are invisible to them. A saved version is
merged onto an open inline editor, and applied to an open full editor that
has no unsaved edits; with unsaved edits it is offered as *Review on canvas*. Do not hold back a requested edit just
because the template still has errors, and do not pile unrequested fixes onto
it to make it validate. Report which errors remain, and offer to fix them.

Some errors still block a save, because the store keeps a canonical
re-encoding and would otherwise silently drop the content: unknown fields,
duplicate keys, YAML merge keys, graph-size/budget limits, and an invalid id.
Fix those before saving.

CAS compares `--expect-source-hash` with the current head under the store lock.
On `process_template_conflict`, never retry with an empty or guessed hash and
never blind-overwrite. Re-show, merge the human's requested changes into the
new YAML while preserving unrelated fields/layout, validate, and save using
the new `sourceHash`. `semanticHash` identifies executable semantics;
`sourceHash` also changes for editor-only layout changes.

### Create a template

Write a complete YAML document, omit `layout`, then:

```bash
tclaude agent process-templates validate --file /tmp/new-process.yaml
tclaude agent process-templates save --file /tmp/new-process.yaml
tclaude agent process-templates show <new-id>
```

Omit `--expect-source-hash` only for creation. An empty expectation conflicts
if that id already exists, preventing an accidental overwrite.

## YAML shape

Use exactly:

- `apiVersion: tclaude.dev/v1alpha1`
- `kind: ProcessTemplate`
- a lowercase id matching `[a-z0-9][a-z0-9._-]*`
- top-level `start` naming an entry in `nodes`
- explicit `type` on every node
- inline `next` outcome-to-node mappings
- uniform `performer` blocks with a required `kind`

Top-level fields:

| Field | Purpose |
|---|---|
| `id` | Stable template key and route id. |
| `name`, `description`, `doc` | Optional human-facing prose. |
| `params` | Map of parameter ids to `{type, name?, description?, doc?, required?, default?}`. `type` is `string` (the default), `number`, `integer`, `boolean`, `object` or `array`, and a `default` must be a value of that type (`default: false`, not `"false"`); validation refuses anything else. A run binds each from `--param name=value`. |
| `start` | Entry node id. A separate start-typed node is optional. |
| `nodes` | Map keyed by stable node id. |
| `fallback` | Default for agent steps nobody can take; see Performers. |
| `overseer` | Who oversees its runs unless a run names one: `lead` (default), `starter`, `operator` or `role:<role>`. |
| `patience` | How long a step may stay stuck (blocked, no performer, unreported) before the engine raises a concern to the overseer, e.g. `45m`. A step's own `patience:` overrides it; default 30m, and unreported steps are only watched with an explicit patience. |
| `layout` | Optional editor-owned node positions; follow the preservation rule below. |

Parameter references use `{{ params.issue }}` and must name a declared param.
They are active in performer `prompt`, `ask`, `run`, and `args`; validation
warns when placed in inert fields such as profile, timeout, or backoff.

### Node types

- `task`: require `performer` (`agent` or `program`: a person's step is a
  `decision`), and exactly one route, e.g. `next: {next: review}`. A task
  does not branch, on failure either: a failed task fails the run (or
  retries, with `retry`); put a decision after it to branch. Optionally add
  `plan`, ordered `checks`, `review`, `retry`, and `captures` (outputs: a
  plain agent task's performer reports each with `--output name=value`, and a
  later prompt reads it as `{{ outputs.name }}`; params stay `{{ params.x }}`).
- `decision`: require a decider `performer`; each possible verdict needs an
  exact outcome key in `next`. For an agreement gate, give `deciders` (2..8
  agent or human performers) and `agree: <outcome>` instead of `performer`:
  all must choose `agree` for the gate to take it, else the first dissent's
  outcome in decider order wins; a gate's `loops` need `onExhausted`. All
  deciders vote at once, so a gate is how several reviewers review in
  parallel and must all approve; on a dissent that goes back, the re-run
  work is told every decider's vote and note.
- `wait`: require `wait.duration` and/or `wait.until`, plus exactly one `next`.
  `duration` counts from when the step starts (`90m`, `2h`, `3d`, `"3 days"`,
  `"1 hour 30 minutes"`); `until` is an RFC3339 time. With both, the wait
  ends at whichever comes first. Both may use `{{ params.x }}` (bound at run
  start) and `{{ outputs.x }}` (bound when the step starts). A time that
  cannot be worked out fails the step and the run. The deadline survives
  restarts, and the clock keeps running while a run is paused. `wait.signal`
  does not execute yet.
- A `wait` can instead wait for a criterion with `wait.check` (no
  `duration`/`until` beside it), checked again and again: exactly one of
  `when` (a rule condition, e.g. `outputs.state == "ready"` or
  `steps.build.result == succeeded`; re-checked at each interval and as soon
  as the run changes) or `performer` (`kind: program`: exit 0 yes, 1 not yet,
  else a failed check; `kind: agent`: verdict `yes`/`no`). Knobs: `every`
  (required), `backoff: fixed|exponential` with `factor` (default 2) and
  `maxEvery`, `timeout` (per program check), `maxChecks` and/or `within`
  (at least one), `maxFailedChecks` (in a row, default 3), and `onLimit:
  fail` (default: the step fails, naming it) or `timedOut` (then `next` has
  exactly `met` and `timedOut`). The first check is made straight away;
  `skip-wait` ends it as met (between checks, not while one is out).
- `parallel`: fan out to concurrent branches, one `next` outcome per branch,
  which all meet at one node carrying `join: all` (wait for every branch) or
  `join: any` (the first wins):

  ```yml
  together: {type: parallel, next: {docs: write-docs, tests: write-tests}}
  write-docs: {type: task, performer: {...}, next: {next: merge-up}}
  write-tests: {type: task, performer: {...}, next: {next: merge-up}}
  merge-up: {type: task, join: all, performer: {...}, next: {next: done}}
  ```

  Branches are tasks, so they report no verdict: for parallel reviewers who
  vote, use an agreement gate instead.
- `subprocess`: run a nested graph as one node, inline or by `templateRef`.
- `start`: optional explicit entry marker; require `next`.
- `end`: no `next`; optional `result` such as `success`, `failed`, or
  `canceled`.

### Steps and failures

Model the steps the designer describes, no finer. Work an agent can keep at
until it is done ("implement it, and keep going until CI passes") is one
step whose prompt says so: the agent iterates inside it. Whether CI, a test
run or a check is a step of its own is the designer's choice: when their
spec names it as a step, model it; when it does not, leave it inside the
agent's step. Do not push either way.

Give a failure its own branch only where the spec expects that failure and
handles it differently ("if CI fails, send it back to the implementor"): a
task with `mayFail: true` and a rule decision after it on
`steps.<id>.result`, or a decision someone takes. A step that fails with no
such handling stops the run at that step (it shows as failed); do not add retries, `mayFail` or failure branches
the spec did not ask for.

Branching on a param or on an earlier result (a setting the operator gives
at run time, such as "merge only if auto-merge is on", or "only if CI
passed") is a rule decision: `performer: {kind: rule, cases: [{when:
<condition>, then: <outcome>}, ...], else: <outcome>}`, decided by the
engine with nobody asked. A condition reads `params.<name>`,
`steps.<id>.result` (succeeded, failed, skipped), `steps.<id>.exitCode` (a
command step) and `outputs.<name>`, compared with `== != < <= > >=` and
joined by `and`, `or`, `not`; a bare boolean param means it is true. Give
the step it reads `mayFail: true` when its failing should reach the rule
instead of failing the run. A rule's loop needs `onExhausted`. Where the
branch needs judgment ("only if the gap is minor"), let a rule check the
setting and route to a decision a person or agent takes. See "Rule
decisions" in `docs/processes.md`.

What the engine executes today (sequences, decisions, parallel joins,
program and agent tasks, retries, loops) is in `docs/processes.md`, "What
executes today"; validation errors name anything outside it.

Keep node ids stable during ordinary edits. Every non-end reachable node needs
a route that the runtime can take. Use bounded `retry.maxAttempts` for retry
loops and validate reachability, outcome vocabulary, and loop budgets.

### Review loops (going back for another round)

The graph is acyclic except where a decision sends work back. Bound that
outcome in the decision's `loops`, keyed by outcome:

```yml
decide:
  type: decision
  performer: {kind: human, ask: "Approve the change?"}
  next: {approved: merge, changes: implement, escalate: ask-owner}
  loops:
    changes: {maxIterations: 3, onExhausted: escalate}
```

- `maxIterations` (2..100) is the most rounds the work between the target
  (`implement`) and the decision runs. Each round re-runs that whole body as
  fresh attempts; the decider's evidence note is handed to the re-run agent
  step, in the same performer session when it can.
- `onExhausted` names another outcome of the same decision to follow when the
  rounds are used up. Without it, the outcome that goes back is refused after
  the last round and the decider has to pick another one.
- Every cycle needs a bounded outcome; an unbounded one is a `graph_cycle`
  error. A poison-escalation `retry` edge is exempt. The body is entered only at the target, left only through decisions,
  holds no `join: any`, and two loops nest or are disjoint. So a side path
  that should rerun the work ("adjust, then build again") goes back to the
  loop's own target through a decision of its own, never into the middle.
- A decider, agent or gate voter, is told the decision's outcomes and picks
  one; its prompt need not list them.
- Only decisions take `loops`. Rename or delete the outcome together with its
  `loops` entry.
- The decider may be an agent (`performer: {kind: agent, role: reviewer,
  prompt: ...}`). It reports `tclaude process report succeeded --verdict
  <outcome> --note "<reasoning>"`, and the note is what the next round is told.

### Performers

Every performer starts with `kind` and may use shared `profile`, `timeout`, and
`contact` (`cadence`, positive `budget`, `escalationTarget`). Kind-scoped fields:

- `kind: agent`: require `prompt`; optional `model`, `effort`. Who performs
  it is at most one of `assignee` (a specific agent by name or id), `role`
  (any group member with that role), `anyone: true` (anyone in the run's
  group, idle first), or `lead: true` (the group's lead: role `lead`, else
  an owning member); with none of them, `profile` is the role (legacy).
  Constraints on top (not with `assignee`): `sameAs: <step>` (the agent that
  performed that step, e.g. back to the implementor) and `differentFrom:
  [<step>, ...]` (an agent that performed none of them, both ways: an
  independent reviewer).
  `fallback` says what happens when nobody can take it: `{action: spawn,
  profile: P}` (no profile = the group's default spawn profile), `{action:
  wait}`, or `{action: fail}`. A top-level template `fallback` sets the
  default for every agent step. Prefer `fallback` over the legacy `spawn:
  allowed` (spawn with `profile`); never set both on one step.
  A spawn's `lifetime` says how long the new agent stays: `run` (default:
  kept for later steps, which pick it with `sameAs`, and retired when the run
  ends), `step` (retired once its step is done, after its loop if it is in
  one; the default for a gate's deciders) or `keep` (never retired by the
  run). E.g. `fallback: {action: spawn, profile: sonnet-dev, lifetime: run}`.
- `kind: human`: require `ask` or `prompt`; optional `profile`, `assignee`,
  `choices`. Decision choices route through exact `next` outcomes. On a
  `task` it is a step a person performs (pack the order, check the PR, sign
  the form): `ask` is the one-line instruction, `prompt` the longer one, and
  the person finishes it with `done` or `failed`. Own `choices` need
  `choiceOutcomes` mapping each label to `pass` or `fail`, e.g. `choices:
  [packed, out of stock]` with `choiceOutcomes: {packed: pass, out of stock:
  fail}`. `captures` on it are what the person fills in, read later as
  `{{ outputs.<name> }}`; `retry` and `mayFail` work as on any task. Only
  the operator performs one today: leave `assignee` empty (or `operator`).
  No `timeout`, and no plan, check or review stages on it.
- `kind: program`: require `run`; optional literal `args` and `timeout`.
  Saving still executes nothing. A later run needs its separate explicit
  program-execution opt-in and security review.
- `kind: message` (a task only): sends a message and goes on, without
  waiting for an answer. Require `text` and `to`; optional one-line
  `subject` (default "<process>: <step name>"). `to` lists 1-8 recipients:
  `operator` (a Messages card), `lead`, `group` (every member), `role:<role>`
  or `agent:<name or id>`, all within the run's group. `subject` and `text`
  read `{{params.x}}` and `{{ outputs.x }}` like a prompt. It passes once
  everyone has it; a recipient it cannot reach (no member with that role)
  fails the step and so the run, naming who, unless the step has `mayFail:
  true`. `retry` resends only to who did not get it. For example:
  `{type: task, name: Tell the reviewer, performer: {kind: message, to:
  [role:reviewer], subject: "PR ready", text: "{{ outputs.pr }} is ready for
  review."}, next: {pass: review}}`. Use it to tell someone something; use
  an agent or a decision when the process needs an answer back.

For compound task stages, each `plan`, `checks[]`, and `review` entry requires
an `id` and a `performer`. Only `plan` accepts `approval: human|auto` and
`approvalRetry`. Put retry policy on the stage it budgets.

### Generation example

A runnable review process: the lead agrees the idea with the operator, an
implementor builds it, two reviewers must both approve, CI runs, and a rule
merges it only if the run allows it and CI passed.

```yaml
apiVersion: tclaude.dev/v1alpha1
kind: ProcessTemplate
id: code-change
name: Code change
description: Agree, implement, review, and merge if allowed.
params:
  issue:
    type: string
    required: true
  auto_merge:
    type: boolean
    default: false
start: agree
nodes:
  agree:
    type: decision
    performer:
      kind: human
      ask: Is {{ params.issue }} ready to build as described?
      choices: [build, drop]
    next: {build: implement, drop: canceled}
  implement:
    type: task
    performer:
      kind: agent
      role: dev
      prompt: Implement {{ params.issue }} on a branch and open a PR.
    next: {next: review}
  review:
    type: decision
    agree: approved
    deciders:
      - {kind: agent, role: reviewer, differentFrom: [implement], prompt: Review the PR for correctness.}
      - {kind: agent, role: reviewer, differentFrom: [implement], prompt: Review the PR for security.}
    next: {approved: ci, changes: implement, give-up: failed}
    loops:
      changes: {maxIterations: 3, onExhausted: give-up}
  ci:
    type: task
    mayFail: true
    performer: {kind: program, run: gh, args: [pr, checks, --watch]}
    next: {next: merge-gate}
  merge-gate:
    type: decision
    performer:
      kind: rule
      cases:
        - {when: 'steps.ci.result == succeeded and params.auto_merge', then: merge}
      else: leave
    next: {merge: merge, leave: done}
  merge:
    type: task
    performer: {kind: agent, lead: true, prompt: Merge the PR.}
    next: {next: done}
  done:
    type: end
    result: success
  failed:
    type: end
    result: failed
  canceled:
    type: end
    result: canceled
```

Start with the smallest graph that expresses the request. Add compound stages,
waits, contact schedules, programs, or retries only when the process needs
them. Do not invent execution side effects while authoring.

## Building a process live

Often the human asks you from the dashboard's process editor (its
*With an agent* button) and watches the graph while you build it: each version
you save is merged onto their open canvas, with the steps you added or changed
highlighted and your name shown as editing. Work so that is worth watching:

- **Save a piece at a time.** Add one step or one decision (with its routes,
  and any end node or param it needs), `validate`, CAS-save with the
  `sourceHash` from your last `show`, re-`show`, then the next piece. Route
  the newest step to an end, and re-point that route when the next piece
  goes in. Do not build the whole process locally and save it once at the
  end. An unfinished graph is fine to save (see *Save work in progress*).
  Say in your terminal what each save added.
- **Edit from the fresh `show`.** `show` re-encodes the YAML (key order,
  quoting), so make each edit on its output rather than on your earlier
  file. The `sourceHash` `validate` prints is of your file, not the CAS
  token; save with the one from `show`.
- **Expect their edits in between.** The human edits the same draft, and it
  saves itself, so a CAS conflict usually means their edit: re-`show`, apply
  your next piece on top, and never revert what they changed.
- **Stop when stopped.** If your turn is interrupted, they pressed *Stop*:
  wait for their next message rather than resuming on your own.

The description can come as a short typed list, a long pasted document, or an
attached file (a spec, a runbook, an approval or incident policy). Read an
attached file in full before modelling. Then:

1. Map it to what executes (`docs/processes.md`, "What executes today"): the
   steps become tasks with a performer, the approvals and yes/no checks become
   decisions ("A and B must both approve" is an agreement gate), the parts
   done at the same time become a parallel fork and join, and the "send it
   back" parts become bounded loops. Where the document sets no bound but
   the engine needs one, pick a small one (3 rounds) and say so as an
   assumption.
2. Ask short questions in your terminal where the document is ambiguous — who decides,
   what happens on a rejection, how many rounds before escalating — rather
   than guessing. Keep building the parts that are clear while you wait.
3. When done, list in your terminal what you could not model, each with the engine
   gap that blocks it, for example: "within 4 hours" as a limit on someone's
   work (agent `timeout` does not execute; a wait step can hold the run
   until a time or a criterion, not bound another step), waiting for an external signal (`wait.signal`), "notify the on-call" (no notification step; use an agent
   or program task). Leave such parts as an agent or
   decision step named after what it stands for, rather than dropping them
   silently.

## Preserve editor-owned layout

`layout` is presentation metadata attached to `(id, semanticHash)` and excluded
from semantic identity.

- For a new template, omit `layout`; the editor derives it.
- For an edit, preserve the entire existing `layout` for every surviving node
  id. Never recompute, normalize, or casually delete positions.
- Remove positions only for nodes actually removed. New nodes may omit
  positions so the editor places them.
- A layout-only edit changes `sourceHash` without changing `semanticHash` or
  `currentRef`; it still requires CAS.

Agent saves append actor/source-hash attribution to the version record. This
retains successive layout-only authoring events that share one semantic ref.

## Validation and safety

Every error diagnostic blocks a run, but only the source-fidelity and budget
errors listed under *Save work in progress* block a save. Review
warnings deliberately; do not suppress them by deleting unrelated content.
Unknown fields, duplicate keys, bad ids, unreachable nodes, missing targets,
unbounded retry loops, cycles with no bounded `loops` outcome, undeclared params, wrong-kind performer fields, and
invalid durations all surface through validation.

Saving only persists canonical authoring content, selects a head with CAS, and
records the socket peer's stable actor identity. It must never be used as an
execution mechanism. Use `ls` and `show` to inspect the result through the same
store and REST surface the dashboard consumes.

## Sharing workflows (.pwf)

`export <id> [-o file.pwf]` packs a template and every template its
subprocess steps reference into a Portable Workflow Format file (read slug).
`inspect <file.pwf>` verifies and summarizes one offline. `import <file.pwf>`
shows the review (signer, roles, every command it would run, what changes
here) and stops; only `--yes` imports, and `--replace` is needed to replace a
template that exists with different content (manage slug). `--rename`
imports such a template under a new id instead, `--map-role a=b` maps a role
the workflow asks for onto a local one, and `--group <name>` pins the import
to a group; each is part of the review. Never pass `--yes`, `--replace` or
these choices on an agent's own judgement: show the review to the human and
let them decide. Importing stores templates only and never starts a run.
Prefer roles over `assignee` in templates meant to be shared.
