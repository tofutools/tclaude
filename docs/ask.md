# Ask

!!! tip "New to tclaude?"
    Start with the [Learn path](learn/index.md).

Pipe a diff into `tclaude ask` and follow up in the same terminal and directory. You get the answer on stdout and the harness’s exit status. Check [capture safety](#capture-safety) before scripting a run.

![Piped input and a follow-up on the same per-terminal thread](assets/term-ask.png)

*Piped input and a follow-up on the same per-terminal thread*

```bash
# Ask about the current project
tclaude ask "where is authentication enforced?"

# Fold piped input into the question
git diff | tclaude ask "is this safe to merge?"

# Capture a clean answer in a script
summary=$(tclaude ask "summarize this package in one sentence")

# Open the full harness TUI for a back-and-forth
tclaude ask -i "help me refactor this package"
```

Print mode (`-p`, the default) streams or prints the answer and returns to
the shell; it is safe for pipes and command substitution. Interactive mode
(`-i`) attaches the harness's normal TUI to the current terminal — it needs
a real tty. Neither creates a tclaude session; use
[Sessions](sessions.md) when you want detach/reattach.

## Thread continuity

The thread key is the current **terminal plus working directory**, stored in
tclaude's SQLite database. Repeated questions from the same terminal in the
same directory resume one conversation; changing either starts or resumes a
different bucket.

```bash
tclaude ask -w                     # show this bucket: terminal key, cwd,
                                   # current conversation id
tclaude ask -n "new topic: review the db package"  # fresh thread
tclaude ask -n                     # reset the bucket without asking
```

A fresh thread records which harness answered it, and an existing thread
**always keeps its recorded harness**, even if you change the default later
— use `-n` to pick up a new default. For harnesses with a conversation store, if the thread's conversation was
deleted in the harness, the next ask detects the stale mapping and starts
fresh. `-w/--where` on a fresh bucket reports the key without resolving a
harness.

## Harness, model, and effort

Use `--harness` to choose a harness for a fresh question. Changing harnesses
in an existing thread requires `--new`. Otherwise a fresh ask uses the configured ask profile, then ask-specific settings, then
the global default spawn profile. With none set, it defaults to Claude Code
with `sonnet` / `medium`. Per-call flags override model and effort:

```bash
tclaude ask -m haiku -e low "give me the short version"
```

To change the default harness for fresh asks, select a saved spawn profile
in the dashboard (**Config › Ask & scribe**) or set `ask.profile`
in `~/.tclaude/data/config.json`. The profile supplies harness, model, and effort defaults. When an ask sandbox
policy is active, compatible ask/global spawn profiles also supply its sandbox
implementation, native mode, and approval policy. Identity fields require a
tracked worker. A deleted profile falls through to ask-specific settings and the
global default instead of failing. `ask.model` and `ask.effort` override the
corresponding global values. The global profile can select any supported
harness; unset non-Claude model/effort fields use that harness's defaults.

Resolution order per field: per-call flags → selected ask profile →
`ask.model` / `ask.effort` → global default spawn profile → harness built-ins.
The harness comes from the ask profile, then the global profile, then Claude
Code. Group defaults never participate. Incompatible ambient global
model/effort values are skipped, including when resuming a thread recorded
under another harness; explicit ask values are still validated.

### Antigravity CLI

With `agy` 1.6.7 on your path, ask about text you supply. For example, run
these from the same directory and terminal.

```bash
git diff | tclaude ask --new --harness agy "What changed?"
tclaude ask "Which change deserves a test?"
```

Sign in with Antigravity or use its [Gemini API key mode](https://antigravity.google/docs/install/?tab=cli).
The CLI uses its own model default on each turn. To override it for one
question, pass `--model` with an ID from `agy models`. The answer prints
when the turn finishes. The five-minute timeout, interruption or an invalid
response leaves the failed turn out of tclaude's thread mapping. If you
delete the conversation in Antigravity, use `--new --harness agy` to start again.

Only print mode is available. The session denies file reads and writes,
commands, MCP and URL tools through Antigravity's permission rules. These
rules do not isolate the process. **Use trusted projects only.** Antigravity
loads project context and can run commands from [hooks](https://antigravity.google/docs/hooks/?tab=cli)
in `.agents/hooks.json` and `~/.gemini/config/hooks.json` even when it denies
the requested tool. Print mode can also start project MCP servers configured
in `.agents/mcp_config.json`. Effort overrides, interactive mode and
applied sandbox profiles are unsupported.

## Sandbox policy

Check **Config → Ask & scribe → Ask — sandbox** before sending a prompt. The selected harness must support the requested controls. If launch fails, use the [matrix](harnesses.md#capability-matrix) to choose a supported harness or start a tracked worker. Switching the sandbox off runs the question without the profile’s restrictions.

<details markdown="1">
<summary>Policy settings and per-harness limits</summary>

`ask.sandbox` controls sandbox-profile resolution for both captured asks and
`-i` foreground TUIs. Configure it beside **Ask — profile** in the
dashboard's **Config › Ask & scribe**, or in the config file:

```json
{"ask": {"sandbox": "global"}}
```

- `global` (the default): use the dashboard global sandbox profile. With no
  global profile configured, ask retains its ordinary harness behavior.
- `auto`: combine global and group sandbox profiles. Match the ask's canonical
  working directory exactly against active groups' default directories, as
  session auto-join does. Zero matches uses global only. Among multiple matches,
  one group marked as the default spawn group wins; otherwise ask refuses and
  suggests `global` or a named policy. Matching never creates or joins a group.
- A profile name: use exactly that library profile and its includes, without
  global or group policy. `profile:<name>` also works, including for a library
  profile named `auto`, `global`, or `off`.
- `off`: skip sandbox profiles and preserve ordinary ask behavior.

Existing threads resolve the **current configured policy each turn**. Their
conversation IDs and harnesses remain intact; changing policy does not create
or migrate a thread. Successful confined launches disclose the resolved policy
on stderr. Missing policies, unavailable host tooling, and unsupported policy
shapes fail before the harness starts.

An active policy uses the compatible ask/global spawn profile's implementation,
otherwise `tclaude-layer`. `off` and `resource-only` implementations cannot
satisfy a requested ask policy. Native implementations must establish actual
confinement and represent the authored rules. Claude, Codex, and Gemini support
foreground policy replay; Copilot and OpenCode lack that replay contract, and
Pi's isolated state currently requires tracked-session lifetime. These asks
refuse an active policy with guidance to use a supported harness or tracked
worker.

| Harness | Ask sandbox support |
| --- | --- |
| Claude Code | Outer wall or a verified confined native sandbox capable of the authored rules |
| Codex | Outer wall or a confined native sandbox capable of the authored rules |
| Gemini CLI | Outer wall; its native sandbox cannot represent the requested profile |
| Copilot CLI | Refused: foreground policy replay is not supported |
| OpenCode | Refused: foreground policy replay is not supported |
| pi | Refused: isolated state needs tracked-session lifetime |
| Vibe | Refused: foreground policy replay is not supported |

With a global policy configured, the default `global` setting therefore changes
Copilot, OpenCode, and pi asks from direct execution to an actionable refusal.
Set **Ask — sandbox → Off** (`ask.sandbox=off`) to retain direct asks, select an
ask profile for Claude, Codex, or Gemini, or use a tracked worker. Foreground
replay for Copilot/OpenCode and pi isolated-state lifetime are known follow-ups.

Directory provisioning, pre-launch scripts, native profiles, the outer wall,
and resource limits share the one-shot worker launch preparation.
Foreground stdio and terminal process-group behavior are preserved. Cleanup
reaps a delegated cgroup when available. Without proof that all descendants
have stopped, per-run directories are retained until a boot change; the stderr
notice gives the path for manual removal after descendants stop. A live
foreground owner is protected from background sweeps.

Model-gateway caller identity is not available to untracked asks: a configured
gateway with an active policy is refused. Named-proxy access is disclosed as
unavailable when a confined ask would otherwise inherit it. Use a tracked
interactive worker when either is needed.

</details>

## Piped input

Piped stdin is appended to the typed question as context. Question and
payload travel as a single process argument behind the harness's
end-of-options guard (or as the prompt-flag value for Copilot), so diff
lines starting with `-` cannot be parsed as CLI flags.

```bash
rg -n "TODO|FIXME" . | tclaude ask "which of these should be fixed first?"
git show HEAD | tclaude ask "write a concise review"
```

## Capture safety

With an `opencode2` ask profile, use print mode in a trusted project. Each
question runs the **Plan** agent against the [OpenCode 2 store](harnesses.md#opencode-2).
tclaude limits Plan to read, glob and grep for this process. This relies on
the CLI honoring the tool policy. It provides no OS isolation. An active
sandbox policy blocks the launch. For interactive work use
`tclaude session new --harness opencode2`.

Print mode is designed so a captured answer cannot quietly modify your
workspace:

- **Codex** print runs `codex exec` in a read-only sandbox, with no
  git-repo requirement. It can inspect the directory but not change it.
- **Claude Code** print uses the non-interactive `claude -p` path.
- **Copilot** print runs headless `copilot -p`, buffered — the answer
  arrives whole rather than streaming. tclaude passes no permission flags:
  headless, a tool call that would need approval is simply denied and the
  turn finishes without it. tclaude also unsets `COPILOT_ALLOW_ALL` for
  every ask so that variable cannot promote the turn from your environment.
  This is Copilot's own headless fallback, not an OS sandbox.
- **Gemini** print streams the answer on a terminal. Pipes and redirections
  keep the plain output of `gemini --prompt`. Like Copilot,
  headless Gemini denies any tool call that would need approval. Gemini
  refuses to run headless in a directory it does not trust.
- **pi** print runs `pi --print`, or streams through `pi --mode json` on a
  terminal. pi itself never asks before a tool call, so tclaude limits a
  capture to pi's read-only tools (`read`, `grep`, `find`, `ls`): no shell
  and no file writes. An interactive pi ask instead loads tclaude's
  permission extension, so you approve each tool call that is not read-only
  in the pane.

- **Vibe** print runs headless `vibe --prompt`, buffered, under Vibe's `ask`
  policy: it can read files and run read-only shell commands, while writes,
  edits and other commands are denied. A tool that you allow permanently in
  Vibe's own `config.toml` stays allowed. A thread keeps its model and effort;
  use `--new` to change them.

Codex, Copilot, Gemini, pi, and Vibe write verbose output to stderr; tclaude hides them by
default and keeps only the answer on stdout. `-v/--verbose` shows the
transcript, and a failure always reveals it so auth or model errors are not
swallowed.

Codex mints its conversation id on the first turn, so tclaude discovers a
fresh Codex thread's id after the run completes.

The Claude, Gemini and pi terminal streams use a paced typewriter renderer; disable that
presentation layer with `--no-smoothing` or `TCLAUDE_ASK_SMOOTH=0` (piped
output is never smoothed).

## Flags

<details markdown="1">
<summary>Look up a flag and its default</summary>

| Flag | Purpose |
|---|---|
| `--harness` | Choose a harness for a fresh thread. |
| `-p`, `--print` | Print the answer and exit (default) |
| `-i`, `--interactive` | Open the full harness TUI; needs a real terminal |
| `-n`, `--new` | Forget the current terminal/directory thread first |
| `-m`, `--model` | Override the model for this turn |
| `-e`, `--effort` | Override reasoning effort for this turn |
| `-w`, `--where` | Print the current ask bucket and exit |
| `-v`, `--verbose` | Keep the harness's capture transcript on stderr |
| `--no-smoothing` | Disable paced terminal output |

</details>
