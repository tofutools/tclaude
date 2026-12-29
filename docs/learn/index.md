# Learn tclaude

tclaude runs coding agents for you and gives you one place to watch and steer
them all: the **dashboard**, a browser view of every agent you run. From it
you start agents, see at a glance which are working, idle or waiting for you,
open their live terminals, read the mail they send each other and you, and
organize them into teams.

This section is a short path of hands-on tutorials. It takes you from a fresh
install to running a team of agents, one step at a time, almost all of it in
the dashboard. Each page builds on the one before it and ends by pointing to
the reference pages for that step.

## Before you start

You need:

- Linux or macOS (WSL counts as Linux);
- [tclaude installed](../index.md#installation);
- tmux (Homebrew installs it for you);
- on Linux, `bubblewrap`, which agents' default sandbox uses;
- at least one harness CLI, installed and logged in. The tutorials use
  [Claude Code](https://claude.ai/code), the default. Codex CLI, OpenCode,
  Copilot CLI, Gemini CLI, pi and Mistral Vibe work too: pick one under **Harness** when you
  start an agent.

You do not need to read anything else first. Each tutorial explains the terms
it uses. [Architecture](../architecture.md) has the full mental model when you
want it.

## The path

| Page | You will |
|---|---|
| [Get started](get-started.md) | Install tclaude, start its daemon, and open the dashboard |
| [Start: one agent, then a team](start.md) | Start an agent, meet the Steward, your guide, and follow a small team in the chat |
| [Set up your team](team-setup.md) | Tell each new agent in a group what it should know, and save how your agents start |
| [Keep agents going](keep-agents-going.md) | Watch an agent's context, schedule check-ins, stop and wake it, clone, reincarnate or morph it, and bring back earlier work |
| [Work in parallel with worktrees](parallel-worktrees.md) | Start agents on their own branches and checkouts, and clean up after merging |
| [Link two machines](../federation-setup.md) | Connect two tclaude instances, so that agents on each can write to each other. It needs a second machine, and uses [permissions](../permissions-and-audit.md) that the others don't cover |

How teams change over time, with one example all the way, is in
[Your organization changes](../changing-organization.md).

## The command line

Nearly everything the dashboard does has a CLI equivalent: `tclaude` alone starts
your harness in a tmux session from the shell, and `tclaude agent …` drives
agents. It suits scripting and terminal-only machines. The tutorials show it
in short **From the terminal** notes; [Sessions](../sessions.md),
[Conversations](../conversations.md) and
[Spawning and lifecycle](../spawning-and-lifecycle.md) are the reference.
