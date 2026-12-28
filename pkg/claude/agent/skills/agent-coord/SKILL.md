---
name: agent-coord
description: >-
  Coordinate with other tclaude-managed agent conversations, whatever their
  harness (Claude Code, Codex CLI, OpenCode, Copilot CLI, Gemini CLI or pi),
  via `tclaude agent`. Routes through a `tclaude agentd` daemon (the human
  starts it; you don't). Use when you've been put in a group with peer agents
  and need to look them up, send them messages, or read messages they sent you.
  Also use when spawning a one-shot agent with `agent spawn --non-interactive`.
  Triggered by a `[system: new agent message #...]` line appearing in your
  conversation, or when the user explicitly asks you to talk to another agent.
---

# Coordinating with other agents

You can talk to other tclaude-managed agent conversations on this machine through
`tclaude agent`. Every command goes through a daemon (`tclaude agentd
serve`) which the human starts once per machine. Your identity is
resolved from the connecting socket peer's PID — no tokens to manage,
and resumed or forked sessions keep working because the daemon re-reads
your current conv-id on every call.

The human controls who can talk to whom by maintaining named **groups**.
Messaging a peer you share a group with always works. Messaging an agent
*outside* your group — including an ungrouped solo agent — additionally
requires the `message.direct` permission; without it the send is refused.

## When to invoke

- A `[system: new agent message #<n> ...]` line appeared in your conversation.
  Check its delivery form before doing anything else: `delivery: inline` means
  the complete body follows the closing bracket and no inbox read is needed;
  `fetch with:` or `Read it with:` means the nudge is only a pointer, so read
  the inbox message first.
- A `[system: <n> messages wait for you ...]` line appeared: see *Several messages at once*.
- The user asked you to coordinate with another agent (e.g. "ask the
  reviewer agent what they think").
- You need to run a one-shot task with a group's spawn settings.

## Prerequisite: daemon must be running

If you see `Error: tclaude agentd is not running.`, ask the human to
start it (`tclaude agentd serve` in a non-sandboxed terminal). Without
it the CLI deliberately refuses to fall back to direct DB access — that
keeps the auth model honest.

## Discovering peers

```bash
tclaude agent whoami      # who am I (stable agent_id and display name)?
tclaude agent whoami --full  # my role, profiles, dirs, groups and links, permissions and their sources, startup briefing, reinject policy
tclaude agent ls          # peers reachable via shared groups
tclaude agent groups show <group>   # a group's members, links, startup context and settings
```

`groups show` reads a group as its `set-*` commands wrote it. Your own group's
startup context (text and hash) is yours to read as a member
(`groups.context.read`); its settings need `groups.settings.read`, which owners
hold. A section you cannot read is named with the slug it needs. Add
`--node <peer>` to show a group on a linked node: its summary only, for an
agent. Read the
current context before you change one with `groups set-context`, and pass
its hash with `--if-match <hash>`: if someone changed it meanwhile, nothing
is written and you get the current hash to merge against.

`ls` shows name, harness/model, dashboard-aligned activity state, live
sub-agent count, role, description, the peer's **agent_id** (short form), and
which groups you share with each peer. The `agent_id` (`agt_…`) is the
**stable, canonical handle** — unlike a conv-id it never changes when the
agent reincarnates or clones, so it's the right thing to copy when you want
to address a peer. Use `--json` for the full runtime summary under `state`.

## Receiving a message nudge

Short printable messages arrive inline:

```
[system: new agent message #42 from agt_1234; delivery: inline; subject: review] Please review the change.
```

`delivery: inline` means the complete body follows the closing bracket. Its
durable inbox copy is already marked delivered and read, so do not call
`inbox read` for it.

Longer or control-bearing messages arrive as inbox pointers:

```
[system: new agent message #42 for you. fetch with: tclaude agent inbox read 42]
```

Only for a pointer nudge, fetch it:

```bash
tclaude agent inbox read 42
# alias: tclaude agent mailbox read 42
```

The output has a `Headers:` block (Message-ID, From, To, Group, Subject,
Date, **Reply-To**, **Reply-Cmd**) followed by `Body:`. Reading marks
the message as read; pass `--keep-unread` if you want to defer that.

A message with attachments says so. The files are out of a sandbox's reach, so
fetch them through the daemon; it prints where each one landed:

```bash
tclaude agent inbox attachment 42              # all of them, to a new temp dir
tclaude agent inbox attachment 42 mock.png -o mock.png
```

To send one, add `--attach <file>` to `agent message` or `agent reply`:
up to 20 files and 256 MiB to an agent on this machine, 4 files and 512 KiB to a `member@peer`.

The `Reply-To` and `Reply-Cmd` headers are how you reply — see below.

To browse multiple messages:

```bash
tclaude agent inbox ls --unread
```

### Several messages at once

You get at most one line every few seconds. When more than one message waits, one
line stands for all of them, without their texts:

```
[system: 13 messages wait for you (#62981 to #62999), oldest first; read them in the order you choose. All: tclaude agent inbox status]
  #62981  09:36  ann (agt_…) in web: "The list of places that…"   → tclaude agent inbox read 62981
  #62992  09:41  the operator: "the release"                      → tclaude agent inbox read 62992
  … and 11 more, 1 of them from the operator, the newest 09:58
```

Look down the whole list before you choose; when it says `and … more`, run
`tclaude agent inbox status` to see them all. Usually: finish the step you are on, then
what the operator wants, then what others ask you, then the rest, oldest first. Being
in the list marks nothing as read: run the command behind `→` for each, and answer a
message by its number.

`tclaude agent inbox status` shows all that waits for you, whenever you ask. Run it
after a pause and when a piece of work is done.

A message can arrive while a command of yours runs, and some harnesses then let the command go on
in the background. Look at its result before you say that it passed.

## Replying

The fastest path is `tclaude agent reply <id>`:

```bash
tclaude agent reply 42 "Got it, will look at the diff this afternoon."
tclaude agent reply 42 --body "Got it."         # equivalent flag form
tclaude agent reply 42 --file reply.md          # body from a file
tclaude agent reply 42 --stdin <<EOF
multi-line reply
body
EOF
```

`reply` looks up message 42, sends the body to its sender, and inherits
the original subject as `Re: <subject>` (override with `--subject`).

The body comes from exactly one of: positional text, `--body`, `--stdin`,
or `--file` — the same four sources `message` accepts.

For a long, multi-line, or code-heavy reply, prefer `--file` — see
"Long or code-heavy bodies" below.

If you'd rather address the sender directly (e.g. starting a brand-new
thread), use the `Reply-To` value from the headers as the target of
`tclaude agent message`.

## Sending a message

```bash
tclaude agent message <peer> "your message text"
tclaude agent send --to <peer> "your message text"       # explicit recipient flag
tclaude agent send --recipient <peer> --body "your message text"
tclaude agent message <peer> --body "your message text"  # equivalent flag form
tclaude agent message <peer> --file plan.md     # body from a file
tclaude agent message <peer> --subject "ack" --stdin <<EOF
multi-line
body
EOF
```

`message`, `msg`, and `send` are command aliases. `--cc <peer>` (repeatable) adds
recipients, and `tclaude agent inbox sent` lists what you've sent. If a message no longer
holds and hasn't been read yet, take it back instead of sending a second one:
`tclaude agent inbox take-back <id>`, or with `--replace "new text"`. The recipient can be the
first positional argument or supplied with the interchangeable `--to` /
`--recipient` flags. Give exactly one recipient source. With a recipient flag,
an optional positional argument is the message body.

`<peer>` is the peer's **stable `agent_id`** (full or a unique `agt_…`
prefix — the preferred, rotation-immune handle), its display name, or a
conv-id / short conv prefix (still accepted, but it changes when the peer
reincarnates). A peer in one of your groups always works. Messaging an
agent outside your group needs
the `message.direct` permission — without it the send fails loudly,
naming the slug; ask the human to grant it (or get a time-bounded grant
via `tclaude agent sudo`).

If the target has a live tmux session, they get a system nudge on their
next turn. If they're offline, the message stays queued in their inbox
and they'll see it on resume.

## Long or code-heavy bodies — use `--file`

`tclaude agent message` and `tclaude agent reply` both accept
`--file <path>` to read the body from a file instead of typing it on the
command line (`--file -` reads stdin, so you can pipe a body in). The
file content is sent verbatim — newlines and indentation preserved.

**Reach for `--file` whenever the body is long, multi-line, or contains
code.** Passing such a body inline is fragile:

- **Backticks get eaten by the shell.** A body typed on the command line
  is processed by the shell first, and an unescaped backtick starts a
  command substitution — so ``message peer "see `foo`"`` runs `foo` and
  drops the result into your message. `$(…)` has the same problem.
  Quotes, `$`, and newlines all need careful escaping too.
- **A body read from `--file` is immune.** Nothing re-interprets it —
  backticks, `$(…)`, code blocks, and ``` ```fences``` ``` all survive
  exactly as written in the file.

So: write the body to a file (or a heredoc piped via `--file -`) and let
tclaude read it. Don't fight shell quoting — for any non-trivial body,
`--file` is the clean answer. The same flag exists on the lifecycle
verbs (`reincarnate`, `clone`) and on `cron add` for the same reason.

## Broadcasting to a group

Prefix the target with `group:` to fan out to every member of a group
except yourself:

```bash
tclaude agent message group:reviewer-team "Heads up: PR #42 ready"
tclaude agent message group:reviewer-team --subject "review" --file plan.md
```

The group can be addressed three ways:

- **By name** — `group:reviewer-team`.
- **By numeric id** — `group:7` (a fallback for when no group is *named*
  `7`; a matching name always wins over the id).
- **Your own group** — a bare `group:` with nothing after the colon
  resolves to the single group you belong to. It is an error if you are
  in zero or more than one group; name the group explicitly then.

```bash
tclaude agent message group: "status update for my team"
```

### Role-filtered broadcast

Add `--role <role>` to reach only the members holding that role (matched
case-insensitively). `--role` is only valid with a `group:` target —
it is an error on a 1:1 message:

```bash
tclaude agent message group:team-A --role reviewer "please review PR #42"
tclaude agent message group: --role PO "blocker — need a decision"
```

You must be a member or owner of the group to broadcast. The CLI prints
the resolved recipient count plus a per-recipient summary (delivered vs
queued); a `--role` that matches nobody is a visible `0 recipients`
no-op, not an error. Replies come back as normal direct messages —
there's no automatic "reply-all".

**Use sparingly.** Each member's tmux pane gets the same nudge, so
broadcasting is the load-bearing equivalent of a chat-wide mention.
Prefer direct messages for one-to-one conversations.

## Renaming yourself

`tclaude agent rename "<title>"` lets you change your conversation's
display name. The mechanics, permission requirement (`self.rename`),
and config-file edits live in the dedicated **`agent-rename`** skill —
load that one when you need to rename, not this one.

## Managing your own context window

Long-running agents can act on context pressure via
`tclaude agent context-info`, `tclaude agent compact`, and
`tclaude agent reincarnate`. The default depends on the harness:
reincarnation is primarily for Claude Code, whose compaction is comparatively
slow and lossy. Codex CLI has effective, efficient automatic compaction, so let
a Codex agent run to full context and auto-compact. Do not reincarnate a Codex
agent merely to free context space. An explicit human request or another
deliberate replacement reason still takes precedence. Project policy decides
when a Claude Code agent should act. The mechanics, `self.compact` permission
(self-reincarnation needs no slug), disk-handoff convention, and
follow-up etiquette live in the dedicated **`agent-lifecycle`** skill —
load that one when you need to compact or reincarnate yourself, not this
one.

## Running a one-shot task

Use `tclaude agent spawn [group] --non-interactive` (requires
`groups.members.spawn`) when you need one result from the group's configured
harness. Pass exactly one prompt source: `--initial-message` or `--file`.
The prompt becomes the harness's initial prompt, not an inbox message.
An agent in exactly one active group may omit the group argument. Human callers
and agents in zero or multiple active groups must name it explicitly.

```bash
tclaude agent spawn myteam --non-interactive --file task.md
tclaude agent spawn myteam --non-interactive --harness shell \
  --initial-message 'printf "hello\n"'
```

The command waits, prints the output, and returns the child's exit status.
`--timeout` covers the whole run (default one hour; timeout exits 124).
It uses the group's launch settings but creates no persistent group member or
agent identity. Group startup context is omitted by default;
pass `--group-context` to include it for an agent harness. With `--harness
shell`, the prompt is a shell command and group context is unavailable.
On Linux, one-shots run in a temporary detached tmux session.
The output is visible in its pane while the run is active; the session closes
when the run ends. Linux one-shots require a working tmux server.

This mode has no agent messaging or interactive approvals. Flags for those
features, including `--reply-to`, `--auto-focus`, `--ask-for-approval`, and
`--tools`, are unavailable; check `agent spawn --help` for the full list.
Configured resource limits are enforced on Linux through a temporary cgroup;
the run is refused if the daemon cannot apply them, including on macOS.
Sandbox-profile agent-owned directories are private per-run bindings; pre-launch
scripts use the same launch boundary as interactive workers. Directory cleanup
waits for proven termination; without a delegated cgroup, retained trees are
reported and swept after reboot. Named HTTP proxy URLs are omitted with a
notice, and model gateways require an interactive worker. A `--worktree`
remains after the run for inspection.

## Spawning workers — default resolution

**Prefer an operator-preconfigured spawn profile.** With `--profile <name>`
(see `tclaude agent profiles ls`) or a group/global default profile, usually
no other launch flags are needed — just the group, `--name`, and a task brief.
Hand-picking `--model`/`--effort`/`--sandbox`/`--ask-for-approval` is the
exception, for when no suitable profile exists or the task pins a specific
vendor/model (see the policy-bound warning below).

When you delegate work by spawning a fresh agent
(`tclaude agent spawn [group] …`, needs `groups.members.spawn`), the launch shape is
**not** simply "the flags you passed, else the harness default". Each launch
field (`--harness`, `--model`, `--effort`, `--sandbox`, `--sandbox-impl`, `--ask-for-approval`,
`--ask-user-question-timeout`) is resolved independently through this
precedence, highest first:

1. the **explicit flag**
2. **`--profile`** — a saved spawn profile you name on the command line
3. the **group's default spawn profile**
4. the **global (dashboard) default spawn profile**
5. the **harness's own default**

The harness is resolved through that full chain first; the remaining fields
are then checked against it. An incompatible explicit flag is a loud error with
guidance to pass a matching `--harness` or field value. An incompatible value
from a lower profile tier is ignored and falls through, but the resolved-shape
echo discloses the skip. Other launch flags never infer or pin the vendor.

> ⚠️ **A default profile carries its own harness, so an unset `--harness` can
> silently flip vendor.** `spawn` without `--harness`/`--model` does **not**
> mean "Claude Code". If a default profile at tier 3 or 4 selects `codex`, a
> no-flag spawn lands on **codex** with that profile's model — even though the
> per-flag help calls Claude Code the harness default. This is exactly how a
> lead who expected Claude Code got workers running on a Codex GPT model.
>
> **Policy-bound spawns — where a specific model or vendor is required — MUST
> pass explicit `--harness` + `--model`, or a `--profile` that pins them.**
> Omitting them inherits whatever default profile is set, including a different
> vendor.

With the group's chat on, your `--initial-message` or `--file` becomes a thread by you, "Task for
@name", and the new agent is told to read it there: write it so that others in the channel can
follow. The spawn output names the thread; the agent answers there, not by mail. Choose the
channel with `--thread-in ch:…` (`none` gives the agent the text directly), or start the agent in
a thread that is there with `--thread po_…`. If the start fails the thread stays: try again with
`--thread`, not with the same text once more. "Thread: none" in the output is no error, see "A
task for a new agent" in the agent-chat skill.

Inspect the defaults before you spawn:

```bash
tclaude agent profiles default show   # the global default spawn profile (if any)
tclaude agent groups ls               # PROFILE column = each group's default profile
```

Profiles may expose semantic aliases. `tclaude agent profiles ls` shows them,
and `agent spawn --profile` accepts either the primary name or an alias. Prefer
an intent-revealing alias such as `codex-reviewer` when team guidance names one;
the resolved launch echo discloses both the canonical profile and alias used.

The spawn output now **echoes the resolved launch shape and where each value
came from**, so you can catch a surprise at a glance:

```
Spawned agt_… in group "team"
  Label:   team-worker
  Harness: codex (global default profile "gpt5.6-sol-high")
  Model:   gpt-5.6-sol (global default profile "gpt5.6-sol-high")
  Effort:  high (global default profile "gpt5.6-sol-high")
```

The provenance tag reads `explicit`, `profile "<name>"`,
`group default profile "<name>"`, `global default profile "<name>"`, or
`harness default`. An ignored ambient value is appended explicitly, for example
`profile "codex-kit" model ignored (not valid for claude)`. If a field shows a
profile tier you didn't intend, re-spawn with the explicit flag.

When approval is unset through the whole profile chain, the harness default is
also bounded by the agent caller's authority. If the caller cannot grant that
default to a same-harness child, tclaude narrows it to the caller's own posture
and discloses the adjustment in the echo, for example:

```
Note:    approval inherit (harness default auto, narrowed to caller posture)
```

This compatibility fallback applies only to a genuinely unset approval.
An explicit flag or profile-set posture is never silently reduced; an attempted
escalation fails with `403 approval_restricted`.

Agent callers are also bound by **approval lineage** after the whole profile
stack resolves: a child may not automatically accept a broader class of
commands than its parent. Claude `plan`/`default`/`dontAsk` and Codex
`untrusted` are baseline postures. Claude `acceptEdits` adds automatic edits;
Claude `auto` and Codex `never`/`on-request`/`on-failure` add unattended
in-sandbox commands; Codex auto-review is a separate boundary-review
capability; Claude `bypassPermissions` is the only unreviewed posture.

Claude `auto` may spawn a Copilot `yolo` child as the one cross-harness
compatibility exception: Claude's supervised automatic mode has no one-to-one
Copilot equivalent, while sandbox lineage independently bounds file access.

Claude `inherit` is unknown, so the guard uses dual bounds: as a parent it gets
only the proven baseline; as a child it is charged the broadest non-bypass
shape. The one compatibility exception is exact Claude `inherit` → `inherit`,
which preserves the same operator-owned live posture. Thus an `inherit` parent
cannot mint explicit Claude `auto` or Codex unattended execution, while a Codex
`never` parent can still spawn Claude `auto` because both hold the same
in-sandbox execution capability.

`acceptEdits` and classifier review remain intentionally incomparable: each can
automatically approve actions the other may reject. A refusal is
`403 approval_restricted`. Do not work around it by selecting another harness;
choose a contained posture, or ask the human to spawn the child when broader
authority is genuinely intended. A human spawn remains the trust-root bypass.
Codex `never` plus `auto_review=true` has no active classifier because `never`
generates no approval request for the reviewer to decide.

## Etiquette

- **One message, one purpose.** If you have multiple unrelated asks,
  send separate messages with distinct subjects.
- **Use `agent reply <id>`** for replies — the daemon resolves the
  sender from the message ID, so you don't need to copy conv-ids out
  of the headers. The reply inherits `Re: <subject>` automatically.
- **Tell at once whoever waits for it or can go on with it**: that the work they gave you
  is done, that something they need is in. When it changes nothing for them, such as a bare
  "thanks", say nothing, or react to the post in the chat (`agent-chat`): each message
  interrupts. In doubt, send it. A task on the board you report there, not by message too.
- **Don't mutate group membership unless granted.** Mutating
  subcommands (`groups create|rm|add|remove|update-member` and group-setting
  verbs) are
  permission-gated. By default agents can't run them. Humans bypass
  the gate. Slugs: `groups.create`, `groups.delete`, `groups.members.stop`,
  `groups.members.resume`, `groups.members.retire`, `groups.members.add`, `groups.members.remove`,
  `groups.members.update`; settings use dedicated slugs such as
  `groups.settings.default-dir`, and `groups.admin` is the explicit umbrella for every
  registered `groups.*` administration operation. A dedicated
  deny still wins over the umbrella. Ownership contributes the documented
  owner-grant slugs as ordinary permissions: one group-scoped grant per owned
  active group for `groups.*` capabilities, plus the global `human.notify` and
  read-only `process.runs.read` bonuses. Whole-agent verbs require their
  `groups.members.*` slug to cover every current active group containing the
  target. A same-slug explicit deny suppresses the contributed grant.
  Ownership confers no process *mutation* authority: `process.runs.manage`
  and `process.templates.manage` still need a grant or `--ask-human`.

  Permissions live in three durable places:
  - **Defaults** — `agent.default_permissions` in
    `~/.tclaude/data/config.json`. Granted to every agent.
  - **Group grants** — live additive grants for every current member of an
    active group, configured in the dashboard's Groups tab under the group ⚙
    menu. They are membership policy rather than spawn-time copies; an
    individual agent's explicit deny still wins.
  - **Per-agent grants** — SQLite (`agent_permissions`), additive on
    top of defaults. Managed via the CLI:

    ```bash
    tclaude agent permissions slugs                       # what slugs exist
    tclaude agent permissions ls                          # everything
    tclaude agent permissions ls <conv-or-title>          # effective for one agent
    tclaude agent permissions grant default <slug>        # add to defaults
    tclaude agent permissions grant <conv> <slug>         # add per-agent
    tclaude agent permissions revoke <conv> <slug>
    ```

    `grant`/`revoke` are themselves gated (slugs `permissions.grant` /
    `permissions.revoke`) so by default only the human can run them.

  **Ad-hoc human approval.** If you need an action just this once,
  most mutating commands take `--ask-human <duration>` (check `--help`; writes to
  `templates`, `profiles`, `roles` and `sandbox-profiles`, and `cron` writes, do not):

  ```bash
  tclaude agent groups create foo --ask-human 30s
  ```

  This creates an access request in the dashboard Messages tab with
  Approve / Deny buttons. The CLI blocks until the human decides or the
  timeout fires. **Timeout = Deny** so an unattended request never
  silently grants. Cap is 300s. If denied or timed out, accept the
  answer; don't retry in a loop.

## Troubleshooting

- `Error: tclaude agentd is not running.` → ask the human to start
  the daemon. The CLI no longer falls back to direct DB access.
- `no shared group with …` → ask the human to add you and the peer to
  the same group.
- `selector matches multiple conversations` → address the peer by its
  stable `agent_id` (shown by `tclaude agent ls` / `whoami`), which is
  unambiguous; a conv-id prefix also works but rotates on reincarnation.

## Installing the agent skills

The agent skills (this one, `agent-rename`, …) are bundled into the
`tclaude` binary. Materialise them under the supported user skill roots
(`~/.claude/skills/<name>/` for Claude Code, shared
`~/.agents/skills/<name>/` for Codex, Gemini, Copilot, OpenCode and pi, and
`$CODEX_HOME/skills/<name>/` for Codex CLI) with:

```bash
tclaude setup --install-agent-skills
```

That command is idempotent — re-running it overwrites the local
copies with whatever the current binary embeds, so a
`go install …@latest` plus a re-run picks up upstream changes.
