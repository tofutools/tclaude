# Harnesses

The harness is the program that runs in an agent’s terminal. Pick one your team already uses. For example, give a teammate OpenCode and use Codex for your own session.

```bash
tclaude agent spawn crew --name worker --harness opencode
tclaude session new --harness codex
```

For a script that needs a single answer, check [ask support](ask.md). For a command that needs no model, use [a shell](sessions.md#shell-sessions).

| `--harness` | Harness | Binary in the pane |
| --- | --- | --- |
| `claude` (default) | Claude Code | `claude` |
| `codex` | OpenAI Codex CLI | `codex` |
| `opencode` | OpenCode | managed `opencode serve` + an `attach` client |
| `opencode2` | OpenCode 2 | private server per pane with `--standalone` |
| `copilot` | GitHub Copilot CLI | `copilot` |
| `gemini` | Google Gemini CLI (beta) | `gemini` |
| `pi` | pi (beta) | `pi` |
| `vibe` | Mistral Vibe (beta) | `vibe` |
| `agy` | [Antigravity CLI](#antigravity-cli) (experimental) | `agy --no-server` |
| `shell` | ordinary shell (no model) | `$SHELL` or `/bin/sh` |

## How capabilities work

Each harness tells tclaude which actions it can perform. Check the [matrix](#capability-matrix) before you rely on a feature such as remote control or history transfer. Check [sandbox support](sandboxing.md) separately. A command filter alone leaves file tools outside its control.

## Choosing a harness

Start with the one you already have an account for. Agents on different harnesses can share a group and write to each other, so a second harness can check the work of the first.

| If you | Choose | Know before you start |
| --- | --- | --- |
| Want the most of tclaude's features | Claude Code or Codex CLI | Both have a sandbox of their own, and tclaude's works too. |
| Have a GitHub Copilot plan | Copilot CLI | Its own sandbox doesn't cover the file tools. Use tclaude's. Cost is an estimate. |
| Use many model providers | OpenCode, OpenCode 2 or pi | None has a sandbox of its own. Use tclaude's. |
| Use Google's models | Gemini CLI (beta) | Its own sandbox works only on macOS, and only with an API key or Vertex AI. Use tclaude's. |
| Use Mistral's models | Vibe (beta) | It has no sandbox of its own. Use tclaude's. |
| Want to try Antigravity | Antigravity CLI (experimental) | Use tclaude’s sandbox. Complete setup in a trusted folder first. |
| Need a command, not a model | Shell | Messages wait in the inbox. Nothing types them into a shell. |

The [matrix](#capability-matrix) below compares every feature.

1. In the group, click the button with a person and a plus.
2. Name the agent `reviewer`.
3. Choose **Codex CLI** under **Harness**. The choices for model, sandbox and approvals change with it.
4. Write its first task and click **Spawn**.

![The spawn dialog with Codex CLI chosen as the harness](assets/harness-choose.png)

On the command line, set `--harness` for one launch. To use the same choice again, save it in a [spawn profile](spawning-and-lifecycle.md#spawn-profiles-and-roles). See [default resolution](spawning-and-lifecycle.md#default-resolution) if a worker starts with an unexpected harness.

!!! note "Shell has two launch forms"
    `session new --shell` (and the equivalent direct `--harness shell` form)
    starts the lightweight standalone shell session described under
    [Sessions](sessions.md#shell-sessions). `agent spawn --harness shell`
    instead uses the managed agent pipeline: group enrollment, worktrees,
    spawn profiles, and tclaude's OS sandbox are available, but model,
    reasoning, hooks, and harness-native sandbox options are not.

### Persistence and resume posture

The harness is **persisted per conversation**. `conv resume`, rename, stop,
compact, reincarnate, and clone all look up the recorded harness
automatically; you never re-specify it. (The lower-level
`session new --resume` is the exception: it searches one harness's store, so
pass `--harness` there or use `conv resume`.)

## Capability matrix

<details markdown="1">
<summary>Compare features across all harnesses</summary>

✅ yes · ⚠️ partial / with caveats · ❌ no

| Capability | Claude Code | Codex CLI | OpenCode | OpenCode 2 | Copilot CLI | Gemini CLI | pi | Vibe | Shell | Antigravity CLI |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Federated model gateway (`--model-proxy`) | Yes, ordinary workers | Yes, TUI and app-server | No: provider isolation | ❌ | Yes, HTTP Responses BYOK | No: native Gemini dialect | Yes, explicit Responses model | Yes, explicit Responses model | No | ❌ |
| Sessions: spawn / resume | ✅ | ✅ | ✅ managed server + attach | ⚠️ standalone, exact ID | ✅ | ✅ | ✅ | ✅ | ✅ spawn only | ⚠️ opt-in, exact UUID |
| One-shot [`ask`](ask.md) | ✅ live-streamed | ✅ buffered | ✅ buffered | ⚠️ buffered Plan only | ✅ buffered | ✅ live-streamed | ✅ live-streamed | ✅ buffered | ❌ | ⚠️ print only |
| Portable agent-bundle history | ✅ JSONL | ✅ rollout JSONL | ✅ native export/import | ⚠️ completed text turns | ✅ native event log | ✅ native chat JSONL | ✅ native session JSONL | ✅ conversation only | ❌ | ❌ |
| Clone with conversation copy | ✅ native copy | ✅ rollout JSONL; app-server forks the thread | ✅ native export/import | ⚠️ completed text turns | ✅ native event log | ✅ native chat JSONL | ✅ native session JSONL | ✅ conversation only | ❌ | ❌ |
| [Cross-harness history translation](#cross-harness-history-translation) | ✅ | ✅ | ✅ | ❌ | ✅ images by path | ✅ | ✅ | ✅ | ❌ | ❌ |
| [Conversation](conversations.md) list & search | ✅ | ✅ | ✅ | ⚠️ V2 titles and first prompts | ✅ | ✅ | ✅ | ✅ titles and first prompts | ❌ | ❌ |
| Agent groups & messaging | ✅ | ✅ | ✅ | ⚠️ [standalone pane](#opencode-2) | ⚠️ one launch topology only | ✅ [tmux delivery](#gemini-cli) with simulated replies | ⚠️ send-keys; experimental `--pi-drive` | ⚠️ send-keys only | ⚠️ durable inbox only; never injected into the shell | ⚠️ [guarded terminal delivery](#antigravity-cli) |
| Automatic prompt-based name refinement | ✅ contained one-shot | ✅ read-only one-shot | ❌ generated name retained; no tested unattended sandbox posture | ❌ | ❌ generated name retained; no tested unattended sandbox posture | ❌ generated name retained; no tested unattended sandbox posture | ✅ read-only-tools ephemeral one-shot | ✅ one-shot without tools | ❌ no model | ❌ |
| Standing-order native hook selectors | ✅ inline or next-turn | ✅ inline or next-turn | ✅ observed events, next-turn | ❌ | ⚠️ installed baseline only, next-turn | ⚠️ installed baseline only, next-turn | ⚠️ next-turn | ✅ inline or next-turn; before a tool next-turn only | ❌ no hook source | ❌ |
| Account quota spawn gate | ✅ cached quota windows | ✅ cached quota windows | ❌ no single account quota | — multiple providers | ✅ cached quota windows | ❌ account quota is not captured in session logs | ❌ no single account quota | ❌ Vibe shows a plan budget only to a signed-in account; tclaude doesn’t read it | ❌ no model | ❌ |
| [Pictures pasted into the dashboard's terminal](dashboard-terminals.md#sending-things-to-an-agent) | ✅ | ✅ | ✅ | ❌ not tested | ✅ | ⚠️ 0.62.0; 0.74.1 skips them | ✅ | ✅ | — | ⚠️ unverified |
| Rename | ✅ in-pane `/rename` | ✅ title store | ✅ server API | ❌ | ✅ in-pane `/rename` | ✅ tclaude title overlay | ✅ in-pane `/name` | ✅ in-pane `/rename` | ❌ | ❌ |
| Compact / reincarnate | ✅ | ✅ | ✅ (server API, no keystrokes) | ❌ | ✅ | ✅ in-pane `/compress` | ✅ in-pane `/compact`; pinned auto-compact window | ✅ in-pane `/compact` | ❌ | ❌ |
| [Startup-context re-injection](agents-and-groups.md) after compaction | ✅ hooks | ✅ hooks | ✅ server events | ❌ | ✅ session event log | ❌ no post-compaction event | ✅ extension events | ✅ with the next prompt, from Vibe's own count | ❌ | ❌ |
| Séance (ask posture) replay | ✅ | ✅ | ❌ | ❌ | ❌ | ✅ fork of a copy | ✅ continues a copy | ✅ continues a copy, always under `ask` | ❌ | ❌ |
| [Remote control](remote.md) | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ Vibe’s own `teleport` isn’t available in 3.2.9 | ❌ | ❌ |
| [Status line](utilities.md#status-line) | ✅ command-backed | ⚠️ curated built-in items | ⚠️ OpenCode's own TUI status | ⚠️ own TUI | ❌ | ❌ | ⚠️ extension footer segment: tclaude's pinned-window context meter | ❌ Vibe has no command for one | ❌ | ❌ |
| [Task runner](tasks.md) | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ |
| Native sandbox-profile path rules / reopen beneath deny | ✅ sandbox on; caveats | ✅ managed Linux profile + probe | ⚠️ soft tool permissions only | ❌ | ❌ native command sandbox does not cover file tools; use tclaude-layer | ❌ fixed native sandbox profile; use tclaude-layer | ❌ no native sandbox | ❌ no native sandbox | ❌ use tclaude-layer | ❌ |
| Global OS filesystem rules in profile editor | ✅ settings + managed baseline | ✅ managed baseline | ❌ native config is soft tool control | ❌ | ❌ native policy only confines commands | ❌ tools.sandbox selects posture, not path rules | ❌ no native policy | ❌ no native policy | ❌ no native policy | ❌ |
| Activated proxy destination filtering | ✅ Linux/macOS | ✅ Linux/macOS | ✅ Linux/macOS | ⚠️ macOS only | ⚠️ macOS only | ⚠️ Linux and macOS (tclaude Seatbelt partial) | ⚠️ Linux and macOS (Seatbelt partial) | ⚠️ Linux and macOS (Seatbelt partial) | ⚠️ macOS only | ❌ needs a random listener port |
| Built-in OS sandbox | ✅ | ✅ | ❌ command filter only | ❌ | ❌ asserted off | ⚠️ macOS only (`seatbelt`) | ❌ | ❌ | ❌ | ❌ |
| [tclaude’s built-in sandbox](sandboxing.md) | ✅ | ✅ | ✅ (wraps the server) | ✅ [standalone](#opencode-2) | ✅ | ✅ | ✅ the only boundary | ✅ the only boundary | ✅ | ✅ [interactive](#antigravity-cli) |
| Usage / cost reporting | ✅ real + what-if cost | ✅ what-if cost | ✅ native pricing what-if | ❌ | ⚠️ Copilot AIU units, derived virtual USD | ✅ what-if cost; real spend on API-key or Vertex | ✅ pi's catalog price; what-if under a subscription login | ⚠️ what-if cost, without subagents; see [Mistral Vibe](#mistral-vibe) | ❌ | ❌ |
| Bundled skills via `setup --install-agent-skills` | ✅ `~/.claude/skills` | ✅ shared `~/.agents/skills` + `$CODEX_HOME/skills` | ✅ shared roots; external skills must be enabled | ✅ shared root | ✅ shared `~/.agents/skills` | ✅ shared `~/.agents/skills` | ✅ shared `~/.agents/skills` | ✅ shared `~/.agents/skills` | ❌ | ✅ shared skills |
| Hooks via `tclaude setup` | ✅ | ✅ | ❌ (server liveness instead) | ❌ | ✅ | ✅ settings.json hooks | — per-launch extension, no setup | — per-launch plugin, no setup | ❌ | ❌ |
| Directory pre-trust (`--trust-dir`) | ✅ | ✅ | — no trust dialog | ❌ | ✅ | ✅ | ✅ | ✅ | — | ❌ |
| Tool governance (`--tools`) | ❌ | ❌ | ✅ | ❌ | ❌ | ❌ | ✅ allow, ask, deny | ✅ allow, deny | ❌ | ❌ |
| Fast mode | ❌ | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ Vibe has none | ❌ | ❌ |
| API/RPC drive | — n/a | ⚠️ experimental `--codex-app-server` | ✅ inherent | ❌ | ⚠️ experimental `--copilot-api` | ❌ ACP reload failed on 0.62.0 | ⚠️ experimental `--pi-drive` | ❌ Vibe has an app server and ACP; tclaude uses the terminal | — n/a | ❌ ACP for identity only |

</details>

### Cross-harness history translation

Preview a [morph](spawning-and-lifecycle.md#morph) with `--dry-run` to see what the destination can read. The new conversation starts from the active branch after the last compaction, including its summary. The original transcript stays intact.

Reasoning stays with the original provider. Tool calls become history, and long results may shrink to excerpts. Save important evidence in a file the successor can open. If native import fails, the default morph points the successor at saved history files.

## Claude Code

Run `tclaude setup` to install status hooks. Choose Claude Code for [remote control](remote.md) or the [task runner](tasks.md).

### Relocated config, and what that means for `claude mcp`

Missing an MCP server in a managed pane? Claude reads `~/.claude/.claude.json` there. The first launch copies `~/.claude.json` once. Later registrations go to whichever configuration you selected.

Restart or resume the pane after editing its registrations. Check the managed list with `CLAUDE_CONFIG_DIR=~/.claude claude mcp list`.

<details markdown="1">
<summary>Add, check and remove a local test server</summary>

```bash
CLAUDE_CONFIG_DIR=~/.claude claude mcp add --transport http my-server http://localhost:4001/mcp/http
CLAUDE_CONFIG_DIR=~/.claude claude mcp list
CLAUDE_CONFIG_DIR=~/.claude claude mcp remove my-server
```

</details>

## Codex CLI

Run `tclaude setup --harness codex` to install status hooks. For native permission problems, follow the [registry verification and repair steps](codex-native-permission-registry.md#verification).

## Antigravity CLI

[Print questions](ask.md#antigravity-cli) work without enabling interactive sessions.
For a pane, install `agy` 1.6.7 and run it once in the project. Complete
setup and decide whether to trust the directory yourself. Use only a trusted
workspace. A fresh setup or a new folder can leave a detached pane waiting
for your decision. Launch with tclaude’s sandbox.

```bash
TCLAUDE_EXPERIMENTAL_HARNESSES=agy tclaude session new --harness agy --sandbox-impl tclaude-layer
```

For the dashboard, add `"agy"` to the `experimental_harnesses` list in
tclaude's config and restart the daemon. In Groups, choose **Spawn agent**
and select **Antigravity CLI**. The account comes from the launching
environment. The daemon needs its own access to the chosen account.
To select a model, use a model ID from `agy models`.

For resume, supply `--resume` with the full conversation UUID from the
same account, in the same project. tclaude uses the Agent Client Protocol
to create or check the exact conversation before opening the pane.
It never resumes by recency. If you change conversations inside a running
pane, tclaude still tracks and resumes the original ID. Open a separate
session for a different conversation. A launch failure after allocation can leave
an empty Antigravity conversation. With Antigravity 1.6.7, incoming messages
wait for the empty terminal prompt and its `? for shortcuts` hint. After
you answer or cancel a question, tclaude checks the prompt again. Notices
over 150 bytes or containing line breaks or tabs use an inbox command
so a collapsed paste cannot hide the text being submitted. If
you see an unfinished paste, clear the draft to let delivery retry.
Other automated keystrokes stay off. If the prompt looks different or
a startup briefing is too long for the launch prompt, read it
with `tclaude agent inbox ls` and `tclaude agent inbox read <id>`.

### Finding an Antigravity conversation

Run `agy conversations list --limit 0` under the account that created the
conversation. Copy the full UUID for resume. The native list includes empty
conversations. In 1.6.7, ACP listed a conversation only after its first turn.
It supported filtering by the exact project directory. A missing entry in
that listing alone does not mean the conversation was deleted.

The 1.6.7 CLI offers no conversation export or full-text search command.
tclaude leaves Antigravity out of its history search and conversation
transfers. Fleet backups omit Antigravity’s conversation store.

### Isolation limits

On Linux and macOS, tclaude applies the same sandbox profile to
conversation setup and the running terminal, including on resume.
CPU and memory limits apply to the terminal only.
The [smoke test](https://github.com/tofutools/tclaude/tree/main/scripts/agy-smoke)
uses a mock provider and checks a model command, a project hook and an MCP
server. Tool approval alone leaves hooks and MCP servers free to run.

Antigravity keeps its state in `~/.gemini/antigravity-cli`. On Linux with
`filesystem_root: separate`, grant read access to `~/.gemini/config` if
you need the shared configuration. For destination rules on Linux, use the packet
engine and allow the provider address and port yourself. The model name
doesn't tell tclaude where to connect. On macOS, Antigravity 1.6.7 requires a random local
port for its language server. Seatbelt can't reserve just that port ahead of
time, so tclaude refuses a launch that requires the Mac proxy. Profiles
with only file rules work as usual.
Filtered proxy routing is unavailable on both platforms. Use `--sandbox-impl off` only if you intend
to run without confinement. This support covers interactive sessions.
[Print questions](ask.md#antigravity-cli) have separate restrictions.

## OpenCode 2

Keep V1 on your PATH as `opencode`. Install the V2 executable under the name
`opencode2` or make a symlink with that name. Choose **OpenCode 2** in Spawn
or run `tclaude session new --harness opencode2`. Select the model in the TUI.

Each pane starts a private server. V2 uses separate directories under
`~/.config/tclaude-opencode2`, `~/.local/share/tclaude-opencode2` and
`~/.local/state/tclaude-opencode2`. Tools started by V2 inherit these data and
state roots. They keep their usual configuration directory. Inside tclaude’s
sandbox the cache lives under V2 state. Outside it the usual cache applies.
Configure your provider in the V2 UI or in
`~/.config/tclaude-opencode2/opencode/opencode.json`. Project files still apply.

With OpenCode 2.7.0, incoming messages wait for the conversation to finish
its turn and for an empty prompt. A pending permission, menu or draft holds
delivery. After you answer or cancel, tclaude checks again before pasting
and submits once. For notices longer than 150 bytes or containing line
breaks or tabs, it sends a short inbox command and leaves the original
unread. If a redraw interrupts delivery and leaves a draft,
clear it to let queued mail through. Keep the original conversation open. If the prompt layout
is unrecognized or the local session record is unavailable, check
`tclaude agent inbox ls` manually.

Use `tclaude conv list -g` to find standalone sessions created by tclaude.
The list reads V2 titles and first prompts. Renames stay in tclaude.
Subagents and archived V2 sessions are excluded.

Clones and agent bundles can copy finished V2 text conversations, including
recorded tool results, errors and edit patches. Reasoning text stays, but
provider-specific signatures and replay handles are omitted. Each copy gets a new
session and new message IDs. The source stays in place. Wait for the agent
to finish before copying. For attachments, interrupted turns, unsupported
records or exports above 16 MiB, clone with `--no-copy-conv` instead.
Tool inputs and outputs travel with the transcript, so check for sensitive
text before sharing it.

Send a first message before closing the pane. Resume with
`tclaude session new --harness opencode2 --resume <full-session-id>` in the
original directory. Send your next message in the pane. Version 2.7.0 can
leave a resume prompt unsent, so automatic first prompts are limited to fresh
sessions. A missing session fails the export check. The CLI alone
would silently create an empty one.

Use `tclaude session new --harness opencode2 --sandbox-impl tclaude-layer`
to run the terminal and its standalone server inside the same sandbox.
OpenCode 2 has no native OS sandbox. Its own mode stays `off` inside
tclaude’s sandbox. A host-inherited root can still read V1 settings
and logins. On Linux, use a profile with `filesystem_root: separate` to keep
those files out of view, and avoid granting access back to their directories.
On macOS, add `deny` rules for them in the profile.
The V2 configuration directory is read-only
by default. Set up providers before launching. Use ordinary directories
for V2 data, settings and state. A symlink in those paths stops launch.

Choose a trusted project. Project settings still apply. If you use Linux
packet filtering, allow the provider host and port in your profile.
Selecting a model in the terminal adds no destinations. The filtered
proxy engine stays unavailable for V2 on Linux. On macOS a list of hosts
applies through the proxy. The client and its private server use a single
assigned local port and a fresh password for each launch. Both run inside the
sandbox. With only file rules, V2 uses its usual standalone mode.

Tested with 2.7.0 and a local mock provider on Linux and macOS. To switch back,
use `--harness opencode` with V1 installed. Each version keeps its own
conversations. Fleet backups cover the global AGENTS.md only. Keep a
separate backup of your V2 conversations.

## OpenCode

Start agentd before launching OpenCode. It manages the server for each session. The terminal attaches to that server. If a detached agent seems stuck, open its terminal and look for a question. OpenCode’s own permission filters leave file tools outside OS confinement. Use `tclaude-layer` when you need that boundary.

On Linux, the first private OpenCode launch creates missing `opencode` directories under the XDG data, cache and state locations. The sandbox mounts empty directories over them. The agent writes to its own private storage.

### OpenCode under a filtered network

If launch succeeds but the first prompt hangs, check the launch notes. tclaude can check an explicit OpenAI-compatible provider with a fixed base URL in `OPENCODE_CONFIG_CONTENT`. Other configurations can start without an endpoint check. They receive no automatic network exception.

Run `tclaude agent sandbox-profiles plan -g <group> -f tclaude-layer/opencode`. Check the provider’s API host on port 443 against **every** allow list and deny rule. See [network filtering](network-filtering.md).

## Copilot CLI

If a detached Copilot pane never reaches the first turn, check its directory trust dialog. Only use `--trust-dir` for a checkout you trust. **Copilot’s `yolo` mode leaves files unrestricted unless you use `--sandbox-impl tclaude-layer`.**

Copilot supports interactive sessions, search, hooks and [one-off questions](ask.md). Check the matrix before relying on messaging or approvals. For a federated model, select a specific model instead of `auto`.

## Gemini CLI

If a pane stops at folder trust, review the directory in the terminal. In an untrusted folder Gemini disables hooks and refuses headless questions. Use `--trust-dir` only after reviewing the project.

We tested Gemini CLI 0.62.0 and 0.74.1 in real Linux tmux panes with synthetic replies and network access blocked. A multiline message and a message starting with `--` each arrived once, in order. Resuming the same session kept both turns. Gemini emitted an `AfterAgent` hook after each reply. This checks terminal delivery. Model behavior and provider authentication remain untested.

Paste a picture into the terminal and Gemini 0.62.0 sends it to the model. Gemini asks first, unless folder trust is off or you trust the folder where tclaude keeps pasted files: add `"/home/you/.tclaude/api/spawn-attachments": "TRUST_FOLDER"` with your own home directory to `~/.gemini/trustedFolders.json`. Version 0.74.1 has a fault of its own: it skips every picture named by its full path. There, ask Gemini to read the file.

Gemini supports search, resume and one-shot questions in beta. Save important instructions before compaction. Gemini CLI 0.62.0 and 0.74.1 can report `PreCompress` several times during a short turn even when the conversation stays intact. Neither version signals completion, so tclaude skips automatic replay of the startup brief.

## pi

The default delivery path types into the pane. With experimental `--pi-drive`,
the extension takes messages directly. A follow-up waits for the busy turn to
finish. If the connection drops, tclaude holds deliveries until it reconnects.
It never retries a drive message as keystrokes.

For standing orders, use **Session boundary** and **Next turn**. The order
arrives as a queued message. pi cannot insert it into a running turn.

Use pi 1.1.0 or newer. Choose `--ask-for-approval ask` to confirm edits and shell commands in the pane. Choose `read-only` for inspection. **The default `auto` runs tools unattended.** Use `--sandbox-impl tclaude-layer` to confine it. Without that boundary a new auto launch requires explicit human acceptance of unenforced rules.

Use `--tools ask` to confirm **every** model tool call, including reads and extension tools. A call without a human to confirm it is blocked. Use `--tools deny` for conversation only. The agent then cannot run `tclaude agent` commands. Omitting `--tools` or choosing `allow` keeps your approval settings, including `read-only`. These controls govern model calls. Extensions still run code in the Pi process.

Review changes to `.pi/extensions` carefully. pi loads project extensions at startup, before tool approvals. Its extension supplies live status. Resume by conversation ID to skip the fork picker. Use `tclaude conv ls` to find previous conversations.

## Mistral Vibe

For a [standing order](automations.md#standing-orders), choose **Session boundary**
and **Next turn**. A delivery record confirms that the reminder reached the agent's
inbox. Check the agent's reply to see whether it acted on the reminder.
Standing orders reach Vibe in the same turn: with a prompt, after a tool, and with the first prompt of a session. Vibe shows a line in the pane when that happens.

Agents can start a Vibe worker only inside tclaude’s sandbox, and only a Vibe inside it can start others. Keep the shared app server off in organization settings so the daemon can identify the caller.

If a detached pane stalls on first launch, open its terminal and review Vibe’s folder trust prompt. Vibe asks in every folder with an `AGENTS.md` or a `.vibe` directory. Use `--trust-dir` to answer it beforehand, only for a checkout you trust. Vibe remembers it in `~/.vibe/trusted_folders.toml`. tclaude never overrides a “Don’t trust” there.

Vibe keeps its original model and effort on resume. Start a fresh agent to change either setting. Use `tclaude conv ls` to find previous conversations. A name you give while no pane runs stays in tclaude; Vibe's own list doesn't show it.

The Costs tab shows Vibe’s tokens after each turn, with an estimated cost. The price is the one in Vibe’s own settings (`input_price` and `output_price` in `config.toml`) or that of its built-in model. Without a price only the tokens are counted. Vibe keeps its subagents’ tokens apart, so they are missing here. tclaude can’t see how much of a Mistral plan is left.

A clone or a bundle takes a Vibe conversation along up to its last finished turn, with its pictures. Folders, approvals, MCP servers, hooks and plugins stay behind. Vibe works those out from the receiver’s settings, and the tokens start at zero. If the receiver’s settings don’t name the model, Vibe uses its default one. Vibe keeps very long tool output in a file of the original session. The copy still points to that file, so it’s missing on another machine or once the original is deleted.

**Run it in tclaude’s sandbox.** Vibe has none of its own, and its approval policies don’t confine what a tool does. Choose `--sandbox-impl tclaude-layer`, or make it [the default](sandboxing.md#the-install-default). Inside, Vibe keeps its conversations but can’t change its settings, hooks, plugins, tools or skills, so sign in and install plugins outside first. Settings files you don’t have yet are created empty to keep them out of its reach. On Linux you can [list the destinations](network-filtering.md#mistral-vibe) it may reach. A sandbox with its own file system needs a Vibe installed with uv, pipx or Homebrew. This is tested on Linux; on a Mac the same rules apply but haven’t been tried.

Daemon spawns default to `smart-approve`. Use `--ask-for-approval` to choose a policy on launch or resume.

| Policy | What happens |
| --- | --- |
| `smart-approve` | A model classifies calls. Safe calls run automatically. Risky calls can be denied or sent to you for review. |
| `ask` | Vibe asks before actions beyond read-only tools. |
| `accept-edits` | File edits run automatically. Shell commands still need approval. |
| `auto-approve` | All tools can run without prompting. An unconfined launch requires the operator’s explicit override. |
| `inherit` | Vibe uses its configuration or saved session policy. That can allow automatic execution without the explicit `auto-approve` check. |

Use `--tools deny` for conversation only, under any policy. Vibe then refuses files, shell, web and plugin tools, also for subagents, and the agent can’t run `tclaude agent` commands.

Check the policy in the pane. Organization settings can override your choice. Changing the policy in the pane lasts until the next launch with an explicit policy.

## Related pages

- [Sessions](sessions.md) — launching, attaching, and the shell hack.
- [Sandboxing](sandboxing.md) — the two sandbox axes and profile model.
- [Network filtering](network-filtering.md) — filtered launches per harness.
- [Spawning and lifecycle](spawning-and-lifecycle.md) — spawn profiles,
  lifecycle verbs, séance.
- [Utilities](utilities.md) — status line, context trimming, usage tooling.
- [Adding a harness](adding-a-harness.md) — the contributor recipe.

### Federated model gateway

Claude Code, Codex, Copilot, pi and Vibe workers support `--model-proxy <name>@<peer>`
through a session-bound loopback gateway. Claude Code uses Anthropic Messages;
Codex uses OpenAI Responses through a launch-only custom provider, covering its
TUI and app-server drive. Copilot CLI 1.0.91 or newer uses HTTP Responses BYOK
with `COPILOT_OFFLINE=true`, covering its TUI and embedded API drive. Copilot
requires an explicit model (`auto` is refused); offline mode disables GitHub
login, telemetry, GitHub MCP and web tools. Provider headers, key commands,
registry inputs and ambient authentication cannot replace the launch bearer.

For pi, use a plain model ID such as `--model gpt-5.4` with an OpenAI Responses
gateway. The launch uses a temporary pi configuration and keeps the normal
session directory and project trust decisions. Personal provider settings,
saved logins, global pi instructions, personal skills and auto-loaded extensions
stay out of this launch. Use a text model and omit `--effort` or set it to
`off`. The catalog assumes a 64,000-token context. The gateway sets the output
limit and records billing.
Provider prefixes, thinking suffixes and pass-through flags are refused.

Vibe works the same way: a plain model ID such as `--model gpt-5.4`, no `--effort`,
a 64,000-token context, text only. The launch gets a temporary Vibe home, so your
settings, sign-in, hooks, plugins and skills stay out. Conversations remain in
your usual list. A project or administrator config that changes the models or
providers blocks the launch. To continue such a conversation later, keep the
gateway: without it Vibe switches to your own default model and says so.

### Startup-context re-injection

After a reported compaction, tclaude repeats the startup brief. Copilot can take about half a minute. For Gemini, include the essentials in a follow-up yourself.

### tclaude-managed instructions

Group/user managed rules and skills are scoped to each managed agent launch,
never installed into the user's harness HOME. Rules use the startup briefing and
are re-injected after compaction/clear from the frozen launch snapshot.

| Harness | Managed skill loading |
| --- | --- |
| Claude Code | Per-launch `--plugin-dir` when the installed CLI advertises it; briefing paths otherwise |
| Codex | Agent-private SKILL.md paths in the briefing |
| OpenCode | Agent-private SKILL.md paths in the briefing |
| Copilot | Agent-private SKILL.md paths in the briefing |
| Gemini | Agent-private SKILL.md paths in the briefing |
| pi | Native per launch: the launch directory as a command-line package (`--extension`), so a managed skill shadows a same-named ambient one; rules appended to the system prompt by tclaude's pi extension every turn, so they survive compaction and pi still loads the operator's `APPEND_SYSTEM.md` |

The fallback lists instructions to read on demand; it does not claim native
slash-command registration. See [Managed skills and rules](agents-and-groups.md#managed-skills-and-rules).
