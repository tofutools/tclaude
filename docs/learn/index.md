# Learn tclaude

Short tutorials, almost all of them in the dashboard. Begin with the first; the others you can
take when you need them. Or ask [the Steward](start.md#2-meet-your-guide), which knows all of this.

| Page | You will |
|---|---|
| [Install](../install.md) | Install tclaude, start its daemon, and open the dashboard |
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
