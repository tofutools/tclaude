# Antigravity session identity probe

Use [Google’s agy CLI](https://antigravity.google/docs/getting-started/?tab=cli)
version 1.6.7. Run from the repository root on Linux.

```bash
TCLAUDE_TEST_AGY="$(command -v agy)" go test -count=1 -v ./pkg/claude/harness/agyfixture
```

By default the executable runs with a temporary home and no inherited credentials.
The check expects a failed JSON print with zero turns, an empty conversation ID,
and two ACP authentication refusals. The fake transport exercises the success
path with replies arriving in reverse order. A notification, repeated reply, or
shared ID must never bind a second caller to the first conversation.

On a dedicated machine, set `TCLAUDE_TEST_AGY_LAB_HOME` to an absolute path
to a disposable signed-in home to test creation. This mode skips print, starts
two ACP sessions in one temporary directory and requires distinct IDs. It
leaves those sessions in the lab account. It sends no ACP model prompts.

## Evidence and remaining checks

Two interactive `agy --no-server` panes in the same folder both stopped at
the login chooser. Signed-out ACP advertised session loading, and each
`session/new` returned error -32000. The signed-out probe passed on Linux.
Before registering the harness, demonstrate that each returned ID opens its
own conversation via `agy --conversation <id>` after restart. Check that the
two transcripts stay separate. Never use `--continue` or the newest file
in a directory to guess which session belongs to a caller.
