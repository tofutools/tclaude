# Legacy features

Choose the command that matches what you remember. A session ID takes you to a pane. A conversation ID reopens a thread after the process has exited. An agent name follows the same teammate across sessions.

| Existing workflow | Working with agents in the dashboard |
|---|---|
| [Start or attach to a standalone tmux session](sessions.md) | [Open an agent’s terminal in Collab](dashboard-terminals.md#opening-a-terminal) |
| [List or resume conversations from the shell](conversations.md) | [Search for earlier work and reopen an agent](learn/find-work.md) |
| [Run a TODO.md list with Claude Code](tasks.md) | [Assign tasks to people and agents](taskboard-guide.md) or [run a repeatable process](automations.md#processes) |

## Using the current CLI

Find a running agent, a live terminal or a saved conversation from the same shell.

```bash
tclaude agent ls
tclaude session ls
tclaude conv ls -g
```

To [start an agent](learn/start.md#1-your-first-agent), choose **Type it**. For one question in a script, use [ask](ask.md).
