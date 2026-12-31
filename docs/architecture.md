# Architecture

Close a terminal and a teammate can keep working. Stop its session and you can still find the conversation. These commands show three views of the same work.

```bash
tclaude session ls
tclaude conv ls -g
tclaude agent ls
```

## What tclaude is

When you start an agent, the CLI sends a request to the daemon. The daemon checks access, starts a program in tmux and links its conversation to a group. You can follow the same worker from the dashboard or a terminal.

## Harnesses

The [harness](harnesses.md) runs the model and owns the transcript. Each adapter tells tclaude how to launch, resume and control that program. A shell worker can join a group and receive mail. Open its inbox explicitly because the daemon never types mail into a shell.

## Sessions, conversations, agents

Three nouns cover most of tclaude:

- A **session** is a live harness instance in an isolated tmux server. It can
  be attached, detached, watched, and stopped. See [Sessions](sessions.md).
- A **conversation** is the persisted thread: transcript, title, working
  directory, and — importantly — the harness that owns it. Resuming a
  conversation relaunches it through the recorded harness with its recorded
  launch posture. See [Conversations](conversations.md).
- An **agent** is a conversation registered with the daemon. It has a stable
  identity (`agt_…`), group memberships, a mailbox, permissions, and a
  lifecycle. A session becomes an agent by being spawned into a group or
  promoted later. See [Agents and groups](agents-and-groups.md).

State lives in SQLite under `~/.tclaude/data/db.sqlite`. The sibling
`~/.tclaude/api/` tree carries only the daemon's agent-reachable socket;
private daemon state stays under `~/.tclaude/data/`.

## The daemon: `agentd`

Run `tclaude agentd serve` to host the [dashboard](dashboard.md) and handle agent requests. The daemon keeps private state under `~/.tclaude/data/`. Agents reach it through a socket under `~/.tclaude/api/`.

### Identity without tokens

The daemon resolves every socket request's caller from kernel peer
credentials: it takes the connecting process, walks the process tree, and
looks for a known harness *binary* (the executable path, not the process
name). The verdict is agent, human, or refused — there is no fail-open path,
and the human's credentials are ignored for anything with a harness ancestor.
The daemon checks the caller for each request.

Agent identity is deliberately more durable than any single conversation: it
survives `/clear`, context compaction, and
[reincarnation](spawning-and-lifecycle.md), so grants, group memberships, and
queued mail follow the agent rather than the transcript.

## Teams: groups, mail, guardrails

A [group](agents-and-groups.md) brings workers together around a project. Their mailboxes survive stopped sessions. A role can supply a brief and a starting set of grants. A manager needs access across [every group of the target](spawning-and-lifecycle.md#the-manager-pattern).

## Permissions and audit

Permissioned operations are gated on **slugs** (`self.rename`,
`groups.members.stop`, `human.notify`, …), optionally narrowed by scopes.
Grants can be scoped; denies never are. Time-bounded `sudo` elevations and
`--ask-human` escalations bring the human into the loop, with timeout meaning
deny. Every daemon-proxied operation lands in the audit trail — including
denials, so the record answers "who *tried* to do what", not only what
happened. See [Permissions and audit](permissions-and-audit.md).

## Confinement

Two checks matter when a worker runs a tool. The harness decides when to ask for approval. The [sandbox](sandboxing.md) limits what the process can reach. Check the launch report for enforcement. Some experimental harnesses, including [Vibe](harnesses.md#mistral-vibe), can run without confinement.

[Network rules](network-filtering.md) restrict destinations. [Credential proxies](proxies.md) let a worker perform approved requests while the daemon holds the credentials.

## Design principles

Follow a failed action from the [audit log](permissions-and-audit.md) to the caller’s permissions. For a tool that starts but cannot reach a file, inspect the [sandbox](sandbox-guide.md).
