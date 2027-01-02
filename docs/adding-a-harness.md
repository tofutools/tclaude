# Adding a harness

Start by getting a new session into the spawn dialog. Then stop it and resume the same conversation. Compare your results with the [harness matrix](harnesses.md#capability-matrix).

## The shape of the seam

A descriptor in `pkg/claude/harness` tells callers how to run your CLI and which features to offer. Use the interface definitions in that package as your source of truth.

```bash
go doc ./pkg/claude/harness Harness
go doc ./pkg/claude/harness Spawner
go doc ./pkg/claude/harness ModelCatalog
```

## The minimum bar

Begin with `Spawn` and `Models`. Without both, `ResolveSpawnable` refuses the harness and the dashboard leaves it out. Then add one optional part at a time, and try what it makes possible.

![A harness needs Spawn and Models to start agents. Life, Convs, Hooks, Ask, Sandbox and Approval are optional, and each makes more of tclaude's features work](assets/harness-parts.svg)

<details markdown="1">
<summary>Check what depends on each optional field</summary>

| Nil field        | What stops working / degrades |
|------------------|-------------------------------|
| `Spawn`          | Not spawnable. `ResolveSpawnable` errors; the harness never appears in a spawn UI. |
| `Models`         | Not spawnable. No model/effort validation, so the resolver refuses it. |
| `Ask`            | `tclaude ask` refuses this harness with a clear message. |
| `Life`           | No in-pane control commands: rename falls back to `ConvStore.SetTitle`, soft exit becomes a hard tmux kill, compaction and remote control are unavailable. |
| `Convs`          | No conversation listing/resolve/title (the harness drops out of `conv ls`, search, the dashboard), and no out-of-band rename fallback — a harness with neither `Life.RenameCommand` nor `Convs` cannot be renamed at all. |
| `Hooks`          | `tclaude setup` installs no hooks for the harness, so there is no live status from hooks. (Claude Code's installer is attached in `session/hook_installer.go`, not in `claude.go`.) A harness with an extension API can use `StatusExtension` instead. |
| `Sandbox`        | No launch-time `--sandbox`; an explicit `--sandbox` is rejected (the harness is assumed to configure sandboxing out of band). |
| `Approval`       | No launch-time approval/permission flag; an explicit one is rejected. |
| `AskTimeout`     | No AskUserQuestion idle-timeout override; an explicit value is rejected and the dashboard hides the selector. |
| `ToolGovernance` | No uniform built-in-tool allow/ask/deny axis. |

</details>

### Sandbox-related descriptor fields

`Sandbox` and `BuiltinOSSandbox` answer different questions. A harness can
offer meaningful sandbox-mode choices without owning an OS boundary: OpenCode
uses its catalog for `access-control` / `tclaude-layer` / `off`, while its
`BuiltinOSSandbox` stays false because `access-control` is a command filter,
not confinement. Set `BuiltinOSSandbox: true` only when the harness itself
launches under a real OS-enforced sandbox covering its complete action
surface — its own file-editing tools included, not only the shell it spawns;
otherwise an explicit `sandbox_implementation=harness-builtin` is rejected.

### API-backed harnesses

Identify the process you must stop. OpenCode needs a supervised server plus an attached client. Copilot embeds its API in the terminal process. Test what happens when the terminal exits and when the daemon restarts.

## The contracts

### `Spawner` — launch and resume *(required to spawn)*

<details markdown="1">
<summary>Show the Go contract</summary>

```go
Binary() string                      // executable name, e.g. "codex" (used by the process-tree walk)
BuildCommand(spec SpawnSpec) string  // full shell command run inside the tmux pane
```

`SpawnSpec` carries everything needed to build the command: `EnvExports` (the
identity env prefix), `ResumeID` (empty = fresh; the resume form is
harness-specific — `claude --resume <id>` vs `codex resume <id>`), validated
`Model`/`Effort`, `ExtraArgs`, and the optional `HarnessBuiltinMode` /
`ApprovalPolicy` / `AutoReview` / `BypassHookTrust` knobs. Shell-quote
anything you interpolate. `HarnessBuiltinMode` is your harness's *own*
sandbox setting — never a claim that the process is confined, since a
`tclaude-layer` launch stands the inner sandbox down while tclaude's wall
enforces (see [Sandboxing](sandboxing.md)).

</details>

### `ModelCatalog` — model and effort *(required to spawn)*

<details markdown="1">
<summary>Show the Go contract</summary>

```go
ValidateModel(s string) (string, error)   // normalize or reject a model token
ValidateEffort(s string) (string, error)  // normalize or reject an effort token
Models() []string                         // valid model values (for the spawn dialog)
EffortLevels() []string                   // valid effort values
```

Reject another harness's slugs with a clear message (Codex rejects `claude-*`
model names) so a mistyped `--harness` surfaces immediately instead of
failing after the pane has launched.

</details>

### `Asker` — the `tclaude ask` surface *(optional)*

<details markdown="1">
<summary>Show the Go contract</summary>

```go
BuildAskArgv(spec AskSpec) []string   // argv (binary + args) to exec for one ask turn
PreMintsConvID() bool                 // can a FRESH ask pin its conv-id up front?
NoisyCaptureStderr() bool             // does print mode write a verbose transcript to stderr?
```

[`tclaude ask`](ask.md) puts a single foreground, terminal-attached question
to the harness against a per-`(terminal, cwd)` thread. Unlike
`Spawner.BuildCommand` (a shell-command string interpreted by bash in a tmux
pane), an ask is exec'd directly with no shell, so this returns an argv:
`argv[0]` is the binary and the question rides as one already-separated
element, never shell-quoted into a command line. `AskSpec` carries `ResumeID`
xor `SessionID` (continue vs. mint a fresh conv with a caller-chosen id),
validated `Model`/`Effort`, and the `Print`/`Stream` mode bits.

`PreMintsConvID` reports whether a fresh ask can pin its conv-id before the
turn runs (Claude Code's `--session-id`) so the `(terminal,cwd)→conv`
mapping is recorded up front; a harness that only exposes the id after the
first turn (Codex) returns false, and the ask flow discovers the id from
`ConvStore` afterwards. `NoisyCaptureStderr` reports whether print mode
writes a verbose human transcript to stderr, which `tclaude ask` hides
unless `--verbose` or the run fails. `opencode_asker.go` and
`codex_asker.go` are the plain buffered implementations to copy; `claude.go`
additionally implements the streaming refinements.

</details>

#### Optional streaming refinements

<details markdown="1">
<summary>Show the Go contract</summary>

A buffered `Asker` is enough. Three optional interfaces let a human watching
a TTY see the answer build up live (Claude Code and pi implement them):

- **`StreamAsker`** (`Asker` + `StreamFilter(w, smooth, status) io.Writer`) —
  for a harness whose print mode can emit a machine-readable event stream.
  Its two halves are deliberately coupled: `BuildAskArgv` (given
  `AskSpec.Stream`) emits the flags that turn the stream on, and
  `StreamFilter` reads exactly that wire format back, forwarding only the
  assistant's clean incremental visible text (no JSON, reasoning, or tool
  chatter) to `w`. `tclaude ask` gates on `SupportsAskStream` and falls back
  to the buffered path otherwise.
- **`StreamStatus`** (`BeforeOutput()`) — an optional sink for the transient
  "working…" spinner. The filter announces each visible write; the renderer
  decides from that timing when to show or hide itself. Must be safe for
  concurrent use. `nil` disables the indicator.
- **`AskStreamFlusher`** (`Flush() error`) — the optional flush half of the
  writer `StreamFilter` returns. `tclaude ask` type-asserts for it and calls
  `Flush` exactly once after the process exits, so the filter can surface a
  buffered final answer or error and end the line cleanly.

</details>

### `Lifecycle` — in-pane control commands *(optional)*

<details markdown="1">
<summary>Show the Go contract</summary>

```go
RenameCommand() string         // e.g. "/rename"; "" = no in-pane rename
CompactCommand() string        // e.g. "/compact"; "" = no in-pane compaction
SoftExitCommand() string       // e.g. "/exit" / "/quit"; "" = hard-kill the pane instead
RemoteControlCommand() string  // e.g. "/remote-control"; "" = no built-in remote access
FastModeCommand() string       // e.g. "/fast"; "" = no fast-mode toggle
SoftExitPrefixKeys() []string  // keystrokes to clear pending input before soft exit
SignalExitKeys() []string      // keystrokes for a signal-style exit (e.g. double Ctrl+C)
```

Return `""` for anything your harness lacks. These tokens must be
compile-time constants — they are typed into a tmux pane, which is a
keystroke-injection sink; never interpolate user input into them. tclaude
gates every slash injection on the matching `Supports*` flag, and where an
in-pane command is missing it degrades: a missing rename falls back to
`ConvStore.SetTitle`, a missing soft exit becomes a hard kill, and a missing
compaction or remote-control toggle simply has its affordance hidden (those
have no out-of-band fallback).

`RemoteControlCommand` names the harness's built-in remote-access toggle
(Claude Code's `/remote-control`; see [Remote](remote.md)). It is one command
that flips the feature either way — the harness exposes no readback, so
callers track the intended direction themselves. Codex and OpenCode return
`""`; OpenCode's `serve --hostname` / `opencode web` is a local HTTP surface,
not a hosted relay, and must not be conflated with this.

A server-authoritative harness (one whose conversation lives in a
daemon-owned side server, `ServerAuthoritative: true`) still names its
lifecycle tokens here, but tclaude does not send them as pane keystrokes.
OpenCode returns `/compact` and `/exit`; the daemon uses those as the
capability selector and dispatches the equivalent managed command
(`session.compact` / `app.exit`) through the authenticated server API instead
of `send-keys`. The token strings double as the switch key for that
translation, so they must stay constant and in sync with the dispatch
mapping.

The same holds per launch rather than per harness for Copilot's opt-in API
drive: an agent launched with `--copilot-api` has compaction dispatched as
`session.history.compact` keyed off the same `CompactCommand()` token, while
an agent on the default send-keys drive is typed the literal `/compact`. Two
properties follow, and both are load-bearing: the dispatch is a fixed switch
on compile-time tokens, never a command interpreter — an unmapped token fails
closed rather than reaching for keystrokes — and soft exit stays on
keystrokes for that harness even when the channel is up. A partial drive is a
legitimate outcome; do not assume every token your harness names must move at
once.

</details>

### `ConvStore` — conversation metadata *(optional)*

<details markdown="1">
<summary>Show the Go contract</summary>

```go
ListConvs(cwd string) ([]convops.SessionEntry, error)        // "" cwd = all dirs
Resolve(idPrefix, cwd string, global bool) (*ConvRef, error) // short-id → conv
Title(convID string) (string, error)                         // read the title
SetTitle(convID, title string) error                         // write the title (out-of-band rename)
Exists(convID, cwd string) (bool, error)                     // is the conv still present?
```

This is where the "one conversation file is the whole truth" assumption is
dropped. Claude Code assembles a `SessionEntry` from one `.jsonl`; Codex
assembles it from a date-indexed rollout file plus a SQLite state DB. Implement
`ListConvs`/`Resolve` against *your* harness's full storage model. `SetTitle` is
the out-of-band rename path: a harness that tclaude does not rename in the pane
(Codex, OpenCode) is renamed by writing its title store here.

`Exists` reports whether a conv-id is still present. `tclaude ask` uses it to
self-heal a stale `(terminal,cwd)→conv` mapping — a recorded thread whose
conversation has vanished starts fresh instead of resuming a ghost. Its three
outcomes mirror `Resolve`: `(true, nil)` present, `(false, nil)` confirmed
absent, `(false, err)` the store couldn't be read (the caller keeps the
thread rather than nuking it on a transient error). `cwd` locates a
cwd-scoped store (Claude Code's per-project `.jsonl`); a globally-indexed
store (Codex) ignores it.

</details>

### `HookInstaller` — status hooks *(optional)*

<details markdown="1">
<summary>Show the Go contract</summary>

```go
Install() error                                       // write the tclaude callback
Check() (installed bool, missing []string, needsRepair bool)
ConfigTarget() string                                 // path it writes (for messages)
TrustNote() string                                    // one-time trust instructions, or ""
```

Install surgically and idempotently — add only tclaude's callback and
preserve the user's existing hooks (byte-preserve unknown fields). `tclaude
setup --harness <name>` dispatches here when `SupportsHooks()` is true. The
hook callback payload is already harness-agnostic: tclaude's
`HookCallbackInput` parses Claude Code's and Codex's snake_case stdin
field-for-field, so if your harness's payload follows the same shape, live
status and notifications work with no extra code.

</details>

#### `TrustedHookInstaller` — auto-trust *(optional refinement)*

<details markdown="1">
<summary>Show the Go contract</summary>

```go
TrustedHookInstaller interface {
    HookInstaller
    AutoTrustSupported() (bool, string) // can this environment attempt authoritative trust discovery?
    InstallTrusted() error              // install, discover identity, then persist trust
    TrustInstalled() error              // trust the already-installed declarations
    Trusted() bool                      // do installed declarations match current trust?
}
```

Some harnesses gate command hooks behind a separate executable-trust store,
so installing the declaration is not enough — it must also be trusted before
it runs. Codex's `codex_hook_trust.go` is the worked example. Setup invokes
the trusted path for the selected harness and for every other harness found
on `PATH`, without a prompt — a harness does not work properly under tclaude
without its hooks. A harness prepared by `--all-harnesses` whose CLI is not
installed gets declarations only; re-running setup once it is installed
grants trust. When authoritative identity is available
only for installed declarations, `InstallTrusted` may install first, discover
identity, then persist trust — but it must roll the declaration back on any
discovery or trust failure so it cannot leave an invisible startup review
gate. Leave it unimplemented and hooks still install; they just won't carry
auto-trust.

</details>

#### `StatusExtension` — an extension as the hook bridge *(alternative to `Hooks`)*

<details markdown="1">
<summary>Show the Go contract</summary>

```go
StatusExtension func() (string, error) // materialize the bridge, return its path
```

A harness with no hook configuration but an extension or plugin API (pi is
the worked example: `pi_extension.go` and `piextension/tclaude-pi.ts`) can
get live status without touching the user's configuration:

- tclaude embeds the extension in its binary and writes it read-only under
  its own directory, re-checking the bytes before every launch, so nothing is
  installed into the harness's home and `tclaude setup` has nothing to do.
- The spawner loads it per launch from `SpawnSpec.StatusExtensionPath` and
  exports the absolute tclaude path it calls back
  (`SpawnSpec.TclaudeExecutable`). Under tclaude's sandbox the launch mounts
  the extension's directory read-only.
- The extension turns the harness's own events into the Claude Code-shaped
  payloads `tclaude session hook-callback` already parses (`SessionStart`,
  `UserPromptSubmit`, `PreToolUse`, `Stop`, `PreCompact`, `SessionEnd`, …),
  so the shared hook path needs no harness branch. Extra telemetry rides
  along in its own fields (pi's `tclaude_context` and `tclaude_usage`).
- It must never break the harness: catch everything, run the callback
  without a shell, bound payloads and timeouts, and deliver events in order.
  Only an event whose answer matters (PreCompact) waits for it.
- Once it exists, the same extension is the natural home for other per-launch
  behaviour the harness has no flag for: pi's `ask` posture gate, managed
  rules on the system prompt, and tclaude's footer segment.
- The harness needs no extension flag of its own. Mistral Vibe has none, but
  it loads the plugins under any directory added with `--add-dir`, so
  `vibe_status.go` materializes a plugin directory (`plugin.json` and a
  `hooks.toml` whose hooks run the callback) and its spawner adds it. Its
  native event names are translated where the payload is decoded
  (`session/vibe_hook_events.go`), as Gemini's are. Vibe runs every hook
  command through `sh -c`, so this one cannot meet the no-shell rule above.
  Its command is therefore a fixed string that only expands the quoted
  callback path from the environment, never payload data, and it always
  exits 0. A callback that overruns the 10-second hook timeout is killed
  and shows as a hook warning in the pane.

</details>

### The catalogs — launch-time safety *(optional)*

<details markdown="1">
<summary>Show the Go contract</summary>

`SandboxCatalog`, `ApprovalCatalog`, and `AskTimeoutCatalog` share four methods
(name a default, validate, list, describe), so the dashboard, CLI, and profile
editor drive their selectors off any of them uniformly:

```go
// SandboxCatalog — Codex's --sandbox; OpenCode's soft access-control modes.
DefaultMode() string                   // secure default for daemon-spawned agents
ValidateMode(mode string) (string, error)
Modes() []string                       // selectable modes, least→most permissive
ModeHelp(mode string) string           // one-line description per mode; "" if unknown
RunsTclaude(mode string) bool          // can an agent under it run tclaude agent …?

// ApprovalCatalog — Codex's --ask-for-approval; Claude Code's --permission-mode.
DefaultPolicy() string                 // non-escalating default for unattended panes
ValidatePolicy(policy string) (string, error)
Modes() []string                       // selectable policies (drives the spawn dialog)
ModeHelp(policy string) string         // one-line description per policy; "" if unknown
RunsTclaude(policy string) bool        // the same question for the policy

// AskTimeoutCatalog — Claude Code's askUserQuestionTimeout, via --settings.
DefaultMode() string                   // "inherit" (ValidateMode normalizes it to "")
ValidateMode(mode string) (string, error)
Modes() []string                       // selectable values (inherit first)
ModeHelp(mode string) string           // one-line description per value; "" if unknown
```

The sandbox, approval and tool-governance catalogs also say whether an agent
under a mode can run `tclaude agent …`. One that can't gets its briefing and mail
whole, instead of a pointer to its inbox.

`Modes` and `ModeHelp` matter because the same set must drive both validation
and every authoring UI, so the CLI, profiles, and dashboard can't drift; the
dashboard's catalog builder calls `Modes()` then `ModeHelp(m)` for each value.
Keep the help copy beside the values it describes.

Leave any of the three `nil` if your harness configures that axis out of band
(Codex has no AskUserQuestion
dialog, so it leaves `AskTimeout` nil); the spawn path then passes no flag
and rejects an explicit value. See the capability matrix on
[Harnesses](harnesses.md).

!!! warning "Adding a catalog is not self-contained"
    Approval postures are also compared across a spawn lineage (can this
    parent mint a child with *this* posture?), and that comparison lives in a
    name-keyed switch outside the seam: `classifyParentApprovalLineage` /
    `classifyChildApprovalLineage` in `approval_lineage.go` switch on the
    harness name and fall through to an **invalid** posture for an
    unclassified harness — so a new harness with an `Approval` catalog that
    isn't added there fails closed, and its agents can neither spawn children
    nor be spawned as one. `ApprovalLineageDenialHint` and
    `SpawnSandboxWarnings` (`sandbox.go`) are two more name-keyed switches
    you must extend so the harness gets correct denial hints and the right
    "your sandbox is weaker than it looks" warning. Grep for
    `normalizeLineageHarness` to find them all.

</details>

## Wiring it up

1. Add a `mynewharness.go` (and `mynewharness_*.go`) under
   `pkg/claude/harness` implementing the contracts you need.
2. Register the descriptor from an `init()`:

   ```go
   func init() {
       Register(&Harness{
           Name:        "mynewharness",
           DisplayName: "My New Harness",
           Spawn:       myNewSpawner{},
           Models:      myNewModels{},
           // ...the rest your harness provides; leave the others nil
       })
   }
   ```

   `Register` keys by `Name`; `Resolve`/`ResolveSpawnable` look it up, and
   `--harness mynewharness` then works everywhere. `SpawnBinaries()` picks up
   the new binary automatically, so the hook callback's process-tree walk
   recognises it without edits.

3. **Persist nothing new.** The `harness` column already defaults to
   `claude`; your harness's conversations record `Name` on spawn, and every
   later operation resolves through the descriptor.

4. **Add a simulator and flow tests.** tclaude's test harness pins multi-step
   coordination through the daemon. Codex's `CodexSim` is the model: a sim
   that owns the harness's real on-disk conversation format, with the daemon
   and all production read paths exercised unchanged. Every new capability
   gets a `pkg/claude/agentd/*_flow_test.go` scenario.

## What has no seam yet

Check each feature you plan to advertise against a real binary. Exercise launch, resume and stop through the daemon. Verify that unsupported actions disappear from the dashboard or return a clear error.

## A note on naming

The codebase predates the seam, so many internal identifiers still carry a
`Claude`/`claude`/`TCLAUDE_` prefix (`buildClaudeCmd`, `FindClaudePID`, the
`TCLAUDE_SESSION_ID` env var) even though the code behind them is
harness-agnostic. These names are historical, not Claude-Code-specific — they
operate on whatever harness a conversation records. A mass rename is high-churn and low-value; if you hit
a clean, contained rewrite point where renaming one falls out naturally, do
it there, and keep a broad rename in its own focused PR.

## Further reading

- **[Harnesses](harnesses.md)** — the user-facing overview and capability
  matrix.
- **[Architecture](architecture.md)** — where the seam sits in the system.
- `pkg/claude/harness/` — the contracts and the `claude` / `codex` /
  `opencode` / `copilot` / `gemini` / `pi` implementations.
- `pkg/claude/copilotapi/` — the JSON-RPC client for Copilot's embedded
  server, if you are adding a harness with a similar single-process API
  shape.
