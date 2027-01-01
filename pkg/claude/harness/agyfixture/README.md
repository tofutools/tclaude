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

## Loopback provider

`TestLocalProvider` always uses a separate temporary home, even when you
specify a signed-in lab home. It selects [Gemini API key mode](https://antigravity.google/docs/install/?tab=cli)
in the CLI settings and provides a dummy key and a loopback Gemini endpoint.
No Google account is required. Run the test binary in a network namespace
with only loopback available if you need to rule out other network traffic.

The test opens two sessions through ACP in the same folder, stops ACP,
and asks questions in separate print processes with explicit conversation
IDs. It checks which prompts the provider sees, cumulative token counts,
and refusal of an unknown ID. The mock also requests a shell command and
a file write. Both must be refused by the explicit deny rules and leave
no marker files. This checks those tools only, not OS isolation.

Run this before changing the pinned CLI. It does not exercise interactive
pane adoption, real Google credentials, or live provider billing.
