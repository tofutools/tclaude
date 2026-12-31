# Legacy features

Use these pages if you already run standalone sessions from a shell or have
scripts built around the original task runner.

| Existing workflow | Working with agents in the dashboard |
|---|---|
| [Start or attach to a standalone tmux session](sessions.md) | [Open an agent’s terminal in Collab](dashboard-terminals.md#opening-a-terminal) |
| [List or resume conversations from the shell](conversations.md) | [Search for earlier work and reopen an agent](learn/find-work.md) |
| [Run a TODO.md list with Claude Code](tasks.md) | [Assign tasks to people and agents](taskboard-guide.md) or [run a repeatable process](automations.md#processes) |

## Using the current CLI

You can also manage your dashboard agents from a shell. Run `tclaude agent ls`
to find them or `tclaude agent --help` to see the available commands. For a
walkthrough, open [Start an agent](learn/start.md#1-your-first-agent) and
choose **Type it**. For a one-off question in a script, use
[`tclaude ask`](ask.md).
