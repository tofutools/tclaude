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

## Conversation list and server lifecycle

The provider test compares `agy conversations list --limit 0` with ACP
`session/list` in a fresh home. The native list contains three UUIDs.
ACP returns two until the empty session gets a turn, then all three.
The test repeats with the exact project folder and an unrelated folder.
It checks that `agy server status` reports the shared server inactive
after ACP and embedded print processes exit. This does not test pagination,
arbitrary child processes or reconnecting to a pre-existing server.

## Linux boundary probe

Use an unprivileged user on a disposable Linux host with bubblewrap,
user namespaces, a merged `/usr` and a network namespace containing
only loopback. Build before entering the network namespace. Place the
fixture home outside `/tmp` so mounting a private `/tmp` cannot hide it.

```bash
go test -c -o ./agy-probe ./pkg/claude/harness/agyfixture
# In the isolated namespace with loopback up
TMPDIR=/var/tmp TCLAUDE_TEST_AGY="$(command -v agy)" TCLAUDE_AGY_BOUNDARY=1 ./agy-probe -test.v
```

The proxy handles requests for a synthetic HTTP origin locally. It never
forwards them. The mock asks for a command that the print policy denies.
A project hook and a project MCP process each read a sentinel, fail to
write to its read-only folder and write a marker in the workspace.
The test supplies its own bubblewrap command. It does not certify
Antigravity’s native terminal restrictions, HTTPS, tclaude’s filtered
proxy or the interactive launch path.
