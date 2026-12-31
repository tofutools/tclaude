# Agents and groups

Give everyone the same project instructions once, then send each agent its own job.
Start with [Manage groups](groups-guide.md) to create the team.

## Groups

### Group startup context

Put standing decisions in the group brief. For example, tell every reviewer which
branch to compare against and where to leave findings. Put the PR number in the individual task.

```bash
tclaude agent groups show myteam
tclaude agent groups set-context myteam --file new.md --if-match <hash>
```

Use the hash from **show**. If someone edited the brief meanwhile, read it again
and merge their changes before retrying.

### Re-injection after compaction and /clear

After compaction, check the inbox for your identity, startup context and a
pointer to the original brief. Open that message to recover the full task.
After `/clear`, the reminder contains only your identity.

These reminders depend on the harness reporting the event. In group settings,
**Re-inject after compact** can reduce reminders to identity alone or turn them
off. Keep handoff decisions in [task activity](taskboard.md).

### Moving an agent between groups

Drag the agent onto the destination group. Check the three switches before confirming.
By default the agent switches to the new group's permissions, sandbox and environment.
Its own overrides, role and description follow it.

<details markdown="1">
<summary>Choose which settings to keep from the old group</summary>

```bash
tclaude agent groups move docs cleo reviews --keep-sandbox
```

Permissions change immediately. Only the operator can use `--keep-permissions`.
This retains access tied to the old group, including later changes. Remove it with
`tclaude agent groups drop-kept-permissions docs cleo`.

The sandbox and environment switch on resume or restart. Use `--keep-environment`
to keep the old group's environment.

</details>

### Max members

If a spawn fails with `group_full`, free a place or change the cap with
`tclaude agent groups set-max-members reviews 4`. The cap applies to the operator too.
Zero removes it.

### Inter-group links

To let reviewers send findings to builders, run
`tclaude agent groups link add reviews builders --one-way`.
Omit `--one-way` to let builders initiate conversations too. Check the reverse
link checkbox in the dashboard, where both directions start selected.

Agents need `groups.link.add` on the sending group, even as owners. Owners can
request approval with `--ask-human`. If you see `reverse_error`, the forward link
worked. Check the same grant on the destination before retrying the reverse link.

In the dashboard:

1. Open the group settings and find its startup context.
2. Save the common instructions and give each agent its own task separately.

![Set the instructions new members receive](assets/team-brief.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent groups show hello
```

</details>

> **You, to the Steward:**
> **“Read the startup instructions for hello and flag any stale setup steps.”**

## Messaging

```bash
tclaude agent message cleo "Please check guest checkout on mobile."
tclaude agent inbox status
tclaude agent inbox read 123
```

Use the ID from **status**, which leaves messages unread. Send to `group:reviews`
to reach everyone or use [chat](chat-reference.md) for a shared discussion.

### One notice at a time

If a busy agent seems to have missed a message, check `tclaude agent inbox sent`
before sending it again. The daemon saves messages first and spaces out notices
by at least three seconds. A busy agent may get one notice for several messages.

### Taking a message back

While the message is still unread, use `tclaude agent inbox take-back 123`.
Add `--replace "Use layout B."` to send a correction in its place.
After someone reads it, send a follow-up.

### Linking files on disk

An agent with `human.notify` can send a path to the operator's **Messages** tab.
For one-time approval, add `--ask-human 2m`. Leave the file in place until the operator downloads it.

```bash
tclaude agent notify-human "The recording is done: /home/me/out/demo.mp4"
```

### Attachment storage limits

For a snapshot, use `notify-human --attach mock.png "Proposed layout"`.
By default the daemon stores up to 512 MiB or 1,000 files per agent and 2 GiB
or 10,000 files in total. Check `tclaude agentd serve --help` for overrides.

## Becoming an agent

[Spawn a new agent](spawning-and-lifecycle.md) for a fresh task or run
`tclaude agent promote <selector>` to bring an existing conversation into the team.

## What a spawned agent receives

The welcome identifies the agent and group. The role and spawn profile can supply
instructions before the shared group context. The individual brief comes last,
with a reply destination that defaults to the agent that started the job.
Use `--no-group-context` to skip the shared brief for one spawn.

## Managed skills and rules

Keep a release procedure with the team and personal conventions in your own library.

```bash
tclaude skills import release --group builders --path ./release-skill
tclaude rules add conventions --user --path ./rules.md
tclaude skills ls --group builders
```

## The agentd daemon

If every agent command fails to connect, check that the daemon is running.
Start it from an unsandboxed terminal with `tclaude agentd serve`.
It needs access to tmux and the database.

## Identity: who is calling

Run `tclaude agent whoami --full` inside the affected session. The daemon uses
the calling process and its ancestors to identify the agent. Check its groups
and permissions before retrying a refused action.

<details markdown="1">
<summary>Exit codes for scripts</summary>

| Code | Meaning |
|------|---------|
| 0 | Success. |
| 1 | Not found: no agent, group, message or other target matched. |
| 2 | Ambiguous: a selector matched more than one target. |
| 3 | Invalid argument. |
| 4 | I/O failure: the daemon is unreachable, or it failed for another reason. |
| 5 | Refused: an identity failure, a permission denial, or any other HTTP 403 from the daemon whose code does not map to 1–3 above. |

</details>
