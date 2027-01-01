# Sandboxing

If an agent can't commit, [check the repository](#which-repository-a-start-opens).
If it can't start, [look up the error](#symptom-cause). For a first change, follow
[the sandbox guide](sandbox-guide.md).

## Start here

Compare what you asked for with what the last launch could enforce. In **Groups**,
hover over the sandbox badge and check any warnings. A restart can change the result.

> **You, to the Steward:**
> **“Which folders can ben write to? Show me any rules that failed to take effect.”**

<details markdown="1">
<summary>Check ben's sandbox from the terminal</summary>

```bash
tclaude agent sandbox show ben
tclaude agent sandbox-profiles plan --agent ben
```

</details>

In the dashboard:

1. In **Groups**, open the agent’s **⚙** menu.
2. Check the active sandbox and where its profile came from.

![Inspect the active sandbox](assets/sandbox-see.png)

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude agent sandbox show ben
```

</details>

> **You, to the Steward:**
> **“Which sandbox is ben running under and where did he get it?”**

In the dashboard:

1. Open the profile and inspect the rule for Documents.
2. Add read access to the prices folder and review the exception.

![Allow reads from one folder](assets/sandbox-open.png)

## Who enforces: `--sandbox-impl`

Choose in the spawn dialog or with `--sandbox-impl`. Resume uses the recorded choice.
**Check for ⚠ before enabling auto-approval.** A resource limit alone leaves files
and network open. For a tool inside the sandbox, inspect its [native mode](#the-harnesss-own-mode-sandbox)
alongside the outer layer.

| Choice | What protects the machine |
|---|---|
| `tclaude-layer` | tclaude wraps the executor with bubblewrap on Linux or Seatbelt on macOS. Linux needs a trusted `bwrap` and working user namespaces. If setup fails, launch stops. |
| `harness-builtin` | Claude Code, Codex or (on macOS) Gemini CLI can supply their own OS sandbox. OpenCode, Copilot, pi, Vibe and shell lack native OS confinement. |
| `resource-only` | Linux cgroups track usage and can cap it. Single-file rules and remapped paths prevent launch. **No file or network restrictions.** |
| `off` | **No confinement.** The choice persists across relaunches. Resource limits are refused. |

Inside tclaude's sandbox the harness can report full access. Check the outer layer
before changing modes. For OpenCode, the server runs inside and the attach pane outside.

A flag or dialog choice wins over a spawn profile. Next come the group and global
spawn defaults, then the install default, then the harness. A missing delegated cgroup
can leave a Linux launch without accounting. Check the notice on resume. A configured
ceiling normally blocks launch if the host cannot enforce it.

### The install default

The install default is what an agent spawn gets when nothing above chooses an
implementation. It has three states:

- **`tclaude-layer`** — new agents use tclaude's own sandbox. `tclaude setup`
  records this on a **new install** (a database this tclaude version created).
- **`harness`** — each harness's own sandbox stays in charge, exactly the
  behavior before the install default existed.
- **undecided** — behaves like `harness`. An install that already had history
  when it upgraded stays here, so an upgrade never changes how the next agent
  is confined; the dashboard's **Diagnostics › Doctor** view asks the operator to choose.

```bash
tclaude agent sandbox default show
tclaude agent sandbox default set tclaude-layer   # or: harness
tclaude agent sandbox default clear              # back to undecided
```

`set` and `clear` need `sandbox-profiles.manage`. The install default applies to
new agent spawns only: existing agents relaunch, reincarnate and clone under the
implementation recorded when they were spawned, and a human's own
`tclaude`/`tclaude session new` terminal launch keeps the harness's posture.

### Reassigning an existing agent

```bash
tclaude agent sandbox set <agent> tclaude-layer --restart
```

Check `tclaude agent sandbox show <agent>` first. Wait until the agent is idle.
`--restart` stops it and resumes the same conversation. Omit the flag for a stopped agent.
You need `agent.sandbox-impl` to reassign the implementation or profile.

**Save OpenCode todos before switching.** Moving a conversation deletes its todo list.
Switching to tclaude’s sandbox moves only the current conversation into private storage. Switching away moves **all private
conversations** to shared storage, where agents outside that sandbox can read them.

Read the exposure warning before confirming with `--yes`. If the shared store has a
conflicting ID, export and import under the desired settings. A one-off restart
without the sandbox cannot move private state.

### Changing an existing agent's sandbox profile

```bash
tclaude agent sandbox set <agent> --sandbox-profile strict --restart
tclaude agent sandbox set <agent> --no-sandbox-profile
tclaude agent sandbox set <agent> tclaude-layer --sandbox-profile strict
```

**Default** (`--no-sandbox-profile`) removes the explicit profile and applies global
and group assignments. **None** (`--omit-sandbox-profiles`) removes all three tiers.
An agent carrying a [deny overlay](#denying-a-child-more-sandbox-deny) cannot use None.

Check the plan after restarting. If the assigned profile disappears, tclaude can
fall back to the stored policy with a warning and leave the new assignment pending.

### Imported agents

Imports take the receiver's posture, resolved the way a spawn resolves it, and
an unmeetable one is refused rather than downgraded. See
[Landing posture](paf.md#landing-posture).

## The harness's own mode: `--sandbox`

Check the native setting if a [narrow exception](#strictness-is-a-shape-not-a-mode)
doesn't work. Claude Code needs `on` to enforce one under its own sandbox.

<details markdown="1">
<summary>Native modes for each harness</summary>

`--sandbox` on `tclaude session new` sets the harness-native sandbox mode. It
is per harness, persisted per conversation, and orthogonal to who enforces:

- **Claude Code**: `inherit` (default — the `settings.json` posture is left
  untouched, which is what the unsandboxed-autonomy warning is about) | `on`
  (force the OS sandbox via a settings overlay; outranked only by managed
  policy) | `off`.
- **Codex**: `tclaude-agent` (the setup-managed profile — workspace-write plus
  the agentd socket plus denies on tclaude's private state; the daemon spawn
  default) | `workspace-write` | `read-only` | `danger-full-access`.
- **Copilot**: `inherit` | `off` only — deliberately no `on`, because tclaude
  has no lever to enable Copilot's sandbox.
- **OpenCode**: `access-control` (default, a command filter and not
  confinement) | `tclaude-layer` | `off`. It has no built-in OS sandbox;
  tclaude's sandbox is its real confinement.
- **Gemini CLI**: `inherit` (default) | `off` | `seatbelt` (macOS only).
- **pi**, **Vibe** and **shell**: `off` only; they have no sandbox of their own.

Under tclaude’s sandbox the mode is derived (forced off/danger inside the wall),
not an operator escape hatch.

</details>

## The profile model

Start with [one folder](sandbox-guide.md). To hide Documents, add this rule
to the profile. A missing deny path stops a new launch. A missing read or write
path produces a warning and tclaude skips that grant.

```json
{"filesystem": [{"path": "~/Documents", "access": "deny"}]}
```

For hosts and ports, see [network filtering](network-filtering.md).

<details markdown="1">
<summary>Profile fields and platform limits</summary>

- **`filesystem`** — rows of `{path, access, mount_path?}` with `access` one of
  `read` | `write` | `deny`. A row names a **directory or a single regular
  file**; anything else (a socket, device node, or FIFO) is rejected. `~`
  expands to the daemon's home; paths are symlink-resolved and
  case/NFC-canonicalized, and duplicate spellings of one physical directory fold
  into a single row with deny > write > read. A missing `read` or `write`
  path is retained with a warning and skipped at launch — tclaude never creates
  operator-authored host paths. A missing `deny` path can't be enforced, so a
  launch under it is refused. A relaunch then falls back to the policy stored at
  the agent's last launch, with a warning, and is refused if that can't be used
  either.
- **File rows** — `{"path": "~/.gitconfig", "access": "read"}` reopens exactly
  that one dotfile beneath a denied Home, without handing over the rest of the
  directory it lives in. A saved file row records `"kind": "file"`, and a launch
  refuses if that pathname now holds a **directory**: the path would re-resolve
  cleanly and bind the whole replacement tree, which is wider authority than was
  authored. The record travels with the rule rather than being re-derived, so it
  survives the path going missing and coming back. (The reverse — a directory row
  whose path became a file — is a narrowing and is allowed. Directory rows stay
  unstamped, so existing profiles are unchanged.) Two further limits, both
  refusals rather than silent degradations:
    - **`deny` may not name a file.** Hiding a directory is a mount of an empty
      tmpfs over it, and no primitive makes a single *file* absent — every
      candidate substitutes content instead of removing the name. Deny the
      containing directory and reopen the entries that must stay reachable.
    - **Enforcement needs tclaude’s sandbox on Linux.** Binding one file requires a
      mount namespace whose whole boundary tclaude owns. Seatbelt,
      `harness-builtin`, and `resource-only`/`off` all refuse with
      `unsupported_sandbox_profile_file_grant`.
- **Carve-outs work in both directions.** A narrower row shadows a broader one:
  a narrow `write` reopens beneath a `deny`, and a narrow `deny` hides beneath
  an allow. This most-specific-wins shape is the whole strictness mechanism —
  see below.
- **`mount_path`** — a `read`/`write` row may project its host path at a
  different sandbox path (`{"path": "/srv/corpus-v3", "access": "read",
  "mount_path": "/data"}`), whether that host path is a directory or a file.
  `deny` rows may not carry one (a deny hides a path, it never projects). Two
  host paths cannot claim one guest path; one host path at several guest paths
  is fine; a host path whose most specific rule is a deny may not be remapped.
  Ordering and most-specific-wins evaluate in guest-path space. Under an
  *inherited* filesystem root the mount point must already exist on the host and
  be the same kind as the source — there the sandbox root *is* the host root, so
  bubblewrap has nowhere to create one; a constructed root creates it.
  Enforcement needs a real mount namespace, so it works only under
  tclaude’s sandbox on Linux.
  Seatbelt (a path filter, not a mount namespace) and `harness-builtin` refuse the launch with
  `unsupported_sandbox_profile_mount_path` rather than falling back to the
  host path.
- **`tmpfs`** — rows of `{path, size?}` mounting a temporary filesystem *inside*
  the sandbox: `{"path": "/scratch", "size": "512MiB"}`. This is the one thing a
  `filesystem` row cannot express — writable space backed by no host directory
  at all, which vanishes when the launch ends. The dashboard editor has a
  **Temporary filesystems** section for it, beside Filesystem. `path` is a
  **sandbox** path, so it is validated syntactically like `mount_path` and never
  resolved against the host; `size` takes the same k8s-like quantities as a memory limit and, when
  omitted, gets the kernel's tmpfs default of **half of RAM** — worth setting,
  because an agent that fills an uncapped tmpfs is consuming host memory.
  A tmpfs takes part in ordinary most-specific-wins ordering: it shadows what
  was at its path, and a narrower `read`/`write` row still lands on top of it.
  What it may *not* do is claim a path a `filesystem` row already claims (that
  is a conflict of intent, not a shadow), intersect a protected root, shadow the
  agentd socket, or cover a launch-required directory such as the workspace or
  the harness state root — each is a refusal naming the row. Under an
  *inherited* filesystem root the mount point must already exist on the host,
  for the same reason `mount_path` needs one; `filesystem_root: separate` is
  usually the answer for a path like `/scratch`. Enforcement needs a mount
  namespace whose whole boundary tclaude owns, so it works only with
  tclaude’s sandbox on Linux — Seatbelt, `harness-builtin`, and `resource-only`/`off`
  all refuse with `unsupported_sandbox_profile_tmpfs`.
- **`harness_config`** — `read` | `write`, omitted meaning the default
  read-only floor over the harness's own config surface. See
  [The harness-config floor](#the-harness-config-floor) below. Composes
  strictest-wins: an explicit `read` anywhere in the chain cannot be widened
  back to `write` by a later scope or include.
- **`environment`** — `{name, value}` pairs, non-secret. Reserved names are
  refused: `HOME`, `PATH`, `SHELL`, `TMPDIR`, `TMP`, `TEMP`, `BASH_ENV`, `ENV`,
  `CLAUDE_CONFIG_DIR`, `XDG_CONFIG_HOME`, `TMUX`, `TMUX_PANE`, plus the
  `TCLAUDE_`, `CLAUDE_CODE_`, `CODEX_`, `LD_`, and `DYLD_` prefixes — with the
  single exception `TCLAUDE_OFFLINE_MODEL`.
- **`agent_directories`** — environment-variable names bound to
  tclaude-materialized private per-agent directories.
- **`filesystem_root`** — `inherit` prefers the read-only host root, `separate`
  requests the minimal constructed root even with open network, omitted means
  automatic derivation. Composes monotonically: `separate` anywhere in the
  chain wins, and `inherit` cannot weaken a rule whose enforcement itself
  requires a constructed root.
- **`network`** — an authored `baseline` of `inherit` | `allow` | `deny`,
  allow/deny rows, packs, and a `namespace` selector (the legacy
  `network_access: internet|none` spelling is still accepted). The composed
  result resolves to an open, closed, or list-filtered launch. Covered on the
  [network-filtering](network-filtering.md) page. Linux packet-filtered launches
  present the harness as the invoking numeric UID/GID.
- **`unix_sockets`** — `mode: open|closed|list` plus `path`/`path_glob` entries
  (`**` is refused). The agentd socket is a non-removable floor. Authoring this
  axis on an otherwise host-open profile switches the launch to a constructed
  root; see [Network filtering](network-filtering.md#namespace-and-the-unix-socket-axis).
- **`resource_limits`** — `memory` → cgroup `memory.max`, `cpu` (cores ≥ 0.01) →
  `cpu.max` at a 100 ms period, and `pids` (a whole count ≥ 1) → `pids.max`;
  Linux cgroup v2, whole workload tree, orthogonal to confinement, works with
  any non-`off` implementation. The PID ceiling bounds an exhaustion the other
  two do not — a fork bomb, an unbounded `make -j`, a tool loop leaking
  processes — and needs the delegated `pids` controller, as in the documented
  `Delegate=cpu memory pids`; a unit with only `Delegate=cpu memory` is refused,
  and the refusal names the line it needs. All three blank means no cgroup
  probing at all, except under `resource-only` (which always creates its cgroup)
  and when launching with tclaude’s sandbox on Linux (which tries, and degrades
  to a notice if the host cannot). macOS, `off`, and hosts without delegated
  controllers refuse by default every cgroup a launch cannot proceed without —
  an authored ceiling under any implementation, and `resource-only` even with no
  ceiling; the dashboard's "Allow launch with unenforced rules" checkbox is the
  one operator escape hatch and records a visible degradation notice. Only the
  opportunistic layer boundary degrades instead.
- **`darwin_allow_mach_register`** — a Seatbelt `(allow mach-register)` opt-in
  for browser/XPC workloads on macOS.
- **`pre_launch`** — named, ordered operator-authored shell fragments that run
  *inside* the sandbox, after profile environment export and before the harness
  starts (≤ 32 blocks, ≤ 64 KiB of script). They hold no extra authority and
  take no part in lineage containment.
- **`includes`** — compose other profiles by name (≤ 32 references, include
  depth ≤ 16, acyclic). Included profiles apply first in listed order, then the
  including profile's own rows; for the same exact path or environment name the
  later layer wins, so a local grant *can* override an included deny. That is
  authoring convenience inside one registry — cross-scope composition below is
  deliberately not last-wins.

</details>

### Protected roots

With access enforcement on, every grant leaves `~/.tclaude/data` and
`~/.claude/sessions` hidden. A read or write at or below either root fails.
A broad write on `~` can still expose new folders under Home.
**Both `off` and `resource-only` leave these paths unprotected.**

tclaude's sandbox pins the directories above the protected roots. A native harness
refuses an ancestor write with `unsupported_sandbox_profile_protected_ancestor_write`.
An ancestor with a `mount_path` fails everywhere. Under a home deny, check
[which settings stay writable](#the-harness-config-floor) before reopening `~/.codex`.

### macOS Keychain access

On macOS, tclaude’s sandbox automatically grants read/write access to
`~/Library/Keychains` for every harness, alongside the harness state directory.
This supports credential persistence through macOS Keychain APIs without a
per-profile filesystem grant. In the profile editor’s macOS compatibility
section, uncheck **Allow macOS Keychain writes** to opt out
(`darwin_disable_keychain_write: true`). An opt-out in any included or applied
profile wins. This removes the automatic grant; explicit filesystem grants
still apply. Disabling it may prevent harnesses from saving or refreshing
vendor/provider login credentials. The grant covers the shared user Keychain
directory, not just the selected harness’s credential item; macOS Keychain
access controls still apply. Harness-native sandbox policies are unchanged.

### The harness-config floor

When a settings change fails, reopen just the file or directory you need.
tclaude keeps existing policy files read-only by default and lets harnesses
write their session history. **Missing files can still be created.** Review
[what stays writable](#honestly-residual-holes) before sharing state with
a trusted session.

<details markdown="1">
<summary>Reopen a single path or change the settings policy</summary>

1. An explicit profile write row **at exactly one floored path** drops that
   single entry — `{"path": "~/.claude/plugins", "access": "write"}` reopens
   plugin installs and nothing else. A broader `~` or `~/.claude` write does
   not count: the operator has to name the surface. A row *beneath* a floored
   directory (`~/.claude/hooks/mine`) reopens only that path and leaves the
   floor over the rest of the directory intact. A floored *file* is reopened the
   same way — `{"path": "~/.claude/settings.json", "access": "write"}` — since a
   row may name a single file, though that row needs tclaude’s sandbox on Linux
   and is refused under `harness-builtin` like any other file row.
2. `"harness_config": "write"` turns the whole floor off, restoring the
   pre-floor posture — but only when nothing else in the chain pins it.
   Composition is strictest-wins, so an explicit `"read"` in any included,
   global, group, or explicit profile outranks a `"write"` anywhere else. That
   asymmetry is deliberate: it lets an operator pin the floor globally and know
   a per-spawn profile cannot quietly undo it.
3. `--harness-config read|write` at spawn time, for granting one agent the
   posture without authoring a profile for it:

   ```bash
   tclaude agent spawn <group> --harness-config write
   ```

</details>

### Reference: scoping `playwright-cli` to one agent

<details markdown="1">
<summary>Give Playwright its own settings and session</summary>

The worked example, and the reason `pre_launch` exists. It gives Playwright
private XDG directories, a per-agent session, and a fixed browser, without any
of that leaking into the agent's other tools. Pair it with
`"agent_directories": ["TCLAUDE_PW_HOME"]` so the directory is per-agent and
writable.

```bash
pw="$TCLAUDE_PW_HOME"
# Resolve the real binary with our own wrapper directory removed from PATH.
# Blocks re-run on every launch including resume, so by the second launch the
# wrapper may already be first on PATH; a plain lookup would find the wrapper
# and wrap it in itself, an exec loop that hangs with no output. Excluding the
# directory makes a re-run idempotent instead of fatal.
pw_search=""
IFS=: read -ra pw_parts <<< "$PATH"
for pw_entry in "${pw_parts[@]}"; do
  [ "$pw_entry" = "$pw/bin" ] && continue
  pw_search="${pw_search:+$pw_search:}$pw_entry"
done
real="$(PATH="$pw_search" command -v playwright-cli || true)"
if [ -z "$real" ]; then
  echo "playwright-cli is not installed on this host" >&2
  false  # abort the launch; tclaude names this block in the failure
fi
export TCLAUDE_PW_REAL="$real"
mkdir -p "$pw"/{config,cache,data,bin}
# A QUOTED heredoc: nothing is interpolated at write time, so a directory
# containing $, backtick, backslash or quote cannot corrupt the wrapper. The
# wrapper reads both values from its environment at run time instead.
cat > "$pw/bin/playwright-cli" <<'WRAPPER'
#!/bin/bash
XDG_CONFIG_HOME="$TCLAUDE_PW_HOME/config" \
XDG_CACHE_HOME="$TCLAUDE_PW_HOME/cache" \
XDG_DATA_HOME="$TCLAUDE_PW_HOME/data" \
exec "$TCLAUDE_PW_REAL" "$@"
WRAPPER
chmod +x "$pw/bin/playwright-cli"
export PATH="$pw/bin:$PATH"
export PLAYWRIGHT_CLI_WRAPPER_DIR="$pw/bin"
# Playwright's downloaded browser bundles live under $XDG_CACHE_HOME, which we
# just made per-agent — so without this every agent would see an empty browser
# registry and re-download hundreds of MB. Keep the registry shared.
export PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-$HOME/.cache/ms-playwright}"
export PLAYWRIGHT_CLI_SESSION="$(basename "$pw")"
export PLAYWRIGHT_MCP_BROWSER=chrome
export PLAYWRIGHT_MCP_SANDBOX=false
```

Declare `"exports": ["PLAYWRIGHT_CLI_WRAPPER_DIR", "PLAYWRIGHT_CLI_SESSION",
"PLAYWRIGHT_MCP_BROWSER", "PLAYWRIGHT_MCP_SANDBOX"]`. Note what is *not*
there: `PATH` is always set, so declaring it would prove nothing — the check
is set-ness. The wrapper-directory sentinel is set alongside it and is
genuinely absent if the block did not get that far.

One limitation worth knowing: `playwright-cli` refuses the `file:` protocol
unless `allowUnrestrictedFileAccess` is set, and every way of setting it
grants the browser unrestricted filesystem reads (the global config also
lives in the agent's real `$HOME`, which this wrapper deliberately does not
redirect). Serve local pages over loopback instead.

</details>

## Strictness is a shape, not a mode

There is no "strict mode" switch. Strictness is composed from ordinary rows:

```json
[
  { "path": "~",               "access": "deny"  },
  { "path": "~/git/myproject", "access": "write" },
  { "path": "~/go",            "access": "read"  }
]
```

A `read`/`write` grant strictly beneath a `deny` — a **reopen-under-deny** — is
detected as a shape, and that shape is capability-gated at launch: a backend
that does not honor most-specific-wins would run this strict-looking profile
with a broad baseline, so tclaude refuses the launch
(`unsupported_sandbox_profile_reopen_under_deny`) instead. The combinations
that can faithfully enforce it:

| Backend | Reopen-under-deny |
|---------|-------------------|
| Claude Code, sandbox `on` | supported |
| Claude Code, sandbox `inherit` / `off` | refused — the deny and the reopen may both be dropped |
| Codex, managed `tclaude-agent` profile on Linux, split-policy probe verified | supported |
| Codex on macOS | refused — the deny mask dominates narrower reopens ([openai/codex#21081](https://github.com/openai/codex/issues/21081)) |
| Codex legacy Landlock, or a raw `--sandbox` mode | refused |
| Any other harness under `harness-builtin` | refused |

tclaude’s own sandbox supports these exceptions on both platforms. Even a bare
`deny ~` needs exceptions for the files tclaude opens at launch.

### What tclaude reopens for you

Under a broad deny, tclaude pairs read reopens automatically for a short,
closed list: the workspace and daemon-verified git admin paths, the profile's
own `write` grants, declared `agent_directories`, the agentd socket, and — on
Codex only, when a probe proves it needed — the Codex executable. Everything
else is yours to enumerate. In particular, tclaude's own binary is *not*
implicitly reopened: under `deny ~` an agent can reach the agentd socket and
still get `tclaude: command not found` until you reopen the directory holding
the binary (commonly `~/go/bin` or a version-manager install root).

Gotchas worth knowing before you debug: on Linux, `ls ~` shows only reopened paths,
and tclaude’s sandbox refuses a write under a deny (`Read-only file system`), while
under a harness's own sandbox it can fail *silently* (exit 0, file gone by the next
command — the write landed in a throwaway mount layer); on macOS,
Seatbelt returns ordinary permission errors and denied names stay enumerable.
`command not found` for a tool plainly on `$PATH` usually means its install
root is denied — and reopening toolchain *caches* is not enough to build if the
compiler binary itself sits under the deny. Claude Code's built-in denies mask
some paths with `/dev/null` device nodes on Linux, which makes `git add -A`
fail ("can only add regular files"); stage specific paths instead.

### Which repository a start opens

An agent has to write its repository's Git directory to commit, and that often
lies outside its start folder. So each sandboxed start also opens the repository
that the folder belongs to: a repository that says so itself, not just one that
the folder's `.git` points to.

| The start folder is | What is opened for writing beside it |
|---------------------|--------------------------------------|
| in a repository's main folder | that main folder |
| a worktree that the repository lists (`git worktree list`) | the repository's main folder with its Git directory |
| a submodule | its Git directory in the outer repository |
| a folder whose Git directory is elsewhere and names it in `core.worktree` | that Git directory |

Otherwise the agent starts without the repository, and a warning says which one
it is and what to do. It comes with the answer to the start and stays with the
agent's sandbox notices. The two usual cases, each settled once by a command
outside the sandbox:

- **`git init --separate-git-dir`** and `git clone --separate-git-dir` don't write
  down which folder belongs to the Git directory. Say it with
  `git -C <folder> config core.worktree <folder>`.
- **A worktree that was moved by hand** is still listed at its old place. Use
  `git --git-dir=<repository>/.git worktree repair <folder>`.

Or allow writing the Git directory in the agent's sandbox profile.

The profile's `deny` rules come first. A `deny` on the repository, or on a folder
around it, keeps it closed. A `read` doesn't: the start still opens the repository
for writing. Only when the same `deny` covers the start folder too, as
`deny ~` does, may the start still open the repository's Git directories, but not
its main folder. And if the profile itself opens the inside of a Git directory, the start
doesn't add the main folder to that.

## Attachment: global, group, explicit

Profiles attach at three tiers: a **global default**, a **group assignment**,
and an **explicit per-spawn profile** (`--sandbox-profile` on
`tclaude session new` — human-only — plus spawn profiles, the dashboard, and
`tclaude agent spawn`). `--omit-sandbox-profiles` (human-only) omits all three
tiers, and the omission is recorded in the launch snapshot so a resume or
reincarnation cannot resurrect the ambient tiers.

Apply included rules in order, then the including profile’s rows. A local rule
can override an included deny for the same path. Across global, group and explicit
profiles, compare the final settings below.

| Setting | Result across scopes |
|---|---|
| Same filesystem path | Deny wins, then write, then read. A more specific path can reopen a subtree. |
| Environment or network engine | Explicit wins over group, then global. |
| Network and sockets | Every allow list must match. Any deny blocks access. |
| Private namespace or separate root | Any tier can require isolation. |

## The `sandbox-profiles` CLI

Use `plan --agent` for the **last launch**. To preview changes before restarting,
run `plan --group dev --sandbox-profile strict`. Check for `missing-would-skip`
if a new rule has no effect. Reading a saved profile or writing a change requires
`sandbox-profiles.manage`.

```bash
tclaude agent sandbox-profiles ls
tclaude agent sandbox-profiles show <name>
tclaude agent sandbox-profiles create --file profile.json
tclaude agent sandbox-profiles edit <name> --file profile.json
tclaude agent sandbox-profiles rm <name>
tclaude agent sandbox-profiles default show|set|clear
tclaude agent sandbox-profiles group show|set|clear <group>
tclaude agent sandbox-profiles export [name…]
tclaude agent sandbox-profiles import --file bundle.json
tclaude agent sandbox-profiles plan --group <g> --sandbox-profile <name>
tclaude agent sandbox-profiles plan --agent <selector>
```

## Exporting an agent's debug configuration

If a command works in your shell but fails for the agent, export the recorded launch.

```bash
tclaude agent debug-export <agent> --file agent-debug.json
```

An agent can omit `<agent>` to export its own configuration. Exporting another
agent requires `agent.debug-export`, the group-scoped
`groups.members.debug-export`, or ownership covering the target's active
groups. The Groups dashboard exposes the same download as **export debug info**
in the agent menu, even for offline agents.

**Keep this file private.** It contains environment values and local paths.
Compare `requested`, `resolved` and `running`. Redact secrets before sharing excerpts.

## Lineage and spawn write-proofs

Confinement is heritable, in one direction only. Resume, reincarnation, and
agent-initiated child spawns can never weaken a deny or introduce a reopen the
parent lacks; both count as widening and are refused. The check is
specificity-aware — a broad parent read above a deny does not "cover" a child's
reopen beneath it. A resume or reincarnation re-reads the agent's sandbox
profiles and revalidates the result. If the re-read profiles cannot be
applied (an explicit profile was deleted, the agent's groups now assign
different profiles, or the rules no longer validate or cannot be enforced for
this launch), it relaunches under the policy stored at the agent's last launch
and returns a warning saying why. It refuses only when the stored policy
cannot be launched either (on resume, as `sandbox_profile_changed`). Humans are the trust
root and bypass lineage.

A peer, federation request or external Steward uses the target group’s assignment.

An agent spawning into its own group without a profile passes on its selected
profiles. A different group supplies its own assignment. In either case, check for
extra write access or missing denies if you see `sandbox_profile_restricted`.

### Denying a child more: `--sandbox-deny`

A spawner can deny its child paths on top of whatever profiles the child
resolves:

```bash
tclaude agent spawn crew --name worker --sandbox-deny ~/secrets --sandbox-deny /srv/keys
```

Select **Deny paths** for a local spawn. External stewards cannot set this overlay.
Each deny removes narrower grants, mounts
and sockets that would expose the subtree. A launch fails if it cannot enforce the
deny or if it hides a required directory. Check the named path in the refusal.

Denies stay on resume and reincarnation. Descendants inherit them even across groups.
**Group exports omit these extra denies.** Review paths after importing on another node.
The overlay covers filesystem paths only. A child carrying it cannot launch with
`off`, `resource-only`, `--omit-sandbox-profiles` or a temporary sandbox-off restart.

For `write_proof_required`, follow the one-time challenge from inside the parent
sandbox. Create the named proof file in each target directory and retry. If the
parent cannot write there, choose a working directory it can use.

## Hardening tclaude's own state

`tclaude setup --install-sandbox-hardening` protects the daemon's trust anchors
— `~/.tclaude/data` (database, config, operator token, remote-access CA keys)
and `~/.claude/sessions` (identity forgery) — from the agents it coordinates.
agentd's identity and permission layer is a coordination guardrail, not a
security boundary; the OS sandbox is what makes it hold.

Claude Code gates built-in tools with permission rules. Its OS sandbox covers shell
commands and subprocesses. Keep both layers enabled so the same command cannot get
through by switching tools.

Re-run setup after upgrades. Check any conflicts it reports in `~/.claude/settings.json`.
Older installs may lack `failIfUnavailable`. On shared machines use managed settings
with `forbidUnsandboxedCommands: true`. Linux also denies the exact tmux socket
path at launch. macOS native mode lacks that deny. Mode `off` skips the overlay.

<details markdown="1">
<summary>Inspect the settings installed by setup</summary>

```json
{
  "sandbox": {
    "enabled": true,
    "failIfUnavailable": true,
    "allowUnsandboxedCommands": false,
    "network": {
      "allowUnixSockets":    ["~/.tclaude/api/agentd-socket/agentd.sock", "~/.tclaude/api/agentd.sock", "~/.tclaude-agentd.sock", "~/.tclaude/agentd.sock"],
      "allowAllUnixSockets": true,
      "allowedDomains":      ["github.com", "api.github.com"]
    },
    "filesystem": {
      "denyWrite": ["~/.tclaude/data", "~/.claude/sessions"],
      "denyRead":  ["~/.tclaude/data", "~/.claude/sessions"],
      "allowRead": ["~/.tclaude/api/agentd-socket", "~/.tclaude/api/agentd.sock", "~/.tclaude-agentd.sock", "~/.tclaude/agentd.sock"]
    }
  },
  "permissions": {
    "deny": [
      "Edit(~/.tclaude/data/**)",
      "Read(~/.tclaude/data/**)",
      "Edit(~/.claude/sessions/**)",
      "Read(~/.claude/sessions/**)"
    ]
  }
}
```

</details>

### Honestly residual holes

The OS account is the trust boundary. Treat untrusted sessions as capable of
influencing other sessions that share the same writable account state.

A change in a harness directory can affect your next session outside the sandbox.
Review changes to `~/.claude/settings.json` and `~/.codex/tclaude-agent.config.toml`,
including new hooks and skills.

- Gemini can load a newly created `~/.gemini/.env` or trust record. Review any
  missing policy files you want to create in advance. Even an empty `.env` can
  hide your normal environment settings.
- Vibe's settings in `~/.vibe` are read-only in tclaude's sandbox, as are its
  plugins, tools and skills. A file that isn't there yet, such as
  `~/.vibe/hooks.toml`, can still be created and then runs in your next Vibe.
- Claude's writable `~/.claude/.claude.json` can register MCP servers for the next launch.
- Review project changes under `.codex/`, especially rules and config.

- **MCP bypasses both layers entirely.** MCP servers run in the harness host
  process over their own transport, outside the Bash sandbox and the permission
  rules. An agent that cannot see `~/.config/gh` may still file a GitHub issue
  through an MCP server. Control MCP where MCP servers are configured, not in
  the profile.
- **Linux Unix-socket widening.** Claude Code's Linux seccomp filter cannot see
  socket paths, so the only knob is `allowAllUnixSockets: true` — a deliberate
  widening the installer accepts to keep the agentd socket reachable (the
  path-list form works on macOS only).
- **Reopen-under-deny is layer-1-only.** Leaf denies are mirrored to layer 2,
  but a deny *with a reopen beneath it* cannot be expressed as Claude Code
  permission rules (deny rules carry no exceptions), so under a `deny ~`
  profile the built-in `Read` tool can still read denied paths unless you add
  user-scope leaf rules yourself. tclaude logs a warning naming each deny it
  could not mirror.
- The GitHub domain allowlist is itself an exfiltration path; full sandbox
  escape is out of scope (the trust boundary is the Unix UID); and the sandbox
  badge is a launch-time verdict — resume re-resolves it.

The dashboard badges the posture per agent: `🔒` sandbox on,
`⚠` off, unknown or not fully enforced, nothing for plain inherit. An unsandboxed-autonomy warning
fires wherever auto-approval pairs with an unprovable sandbox. The
[credential proxies](proxies.md) are what make denying `~/.ssh` and
`~/.config/gh` survivable for agents that still need to push branches.

## Deep dives

For a failed launch, check [the error table](#symptom-cause) before relaxing rules.
If you choose **Allow launch with unenforced rules**, a fresh launch can have open
network access or lose resource ceilings. The dashboard records the override.
Review launch notices before handing the agent work. Network overrides apply to one fresh launch.

The override can also allow pi `auto` or [Vibe `auto-approve`](harnesses.md#mistral-vibe) to run shell commands without prompting outside the sandbox. Switching to either policy on resume or morph triggers a new confinement check.

### Namespaces every Linux posture takes

Linux isolates IPC. Shared-memory tools that talk to the host can fail.
Cgroup namespace isolation is best effort. Check PID isolation separately.

**A host-open launch can expose local services and a read-only host filesystem.**
On Linux, set `filesystem_root: separate` to keep host IP networking but limit visible
files. This works under tclaude's sandbox for Claude Code, Codex, OpenCode, Copilot,
Gemini CLI, Vibe and shell. Other targets refuse it.

If a tool disappears, grant read access to its installation folder. A read-only
mount can still expose a socket that accepts commands. Review [Unix socket rules](network-filtering.md#namespace-and-the-unix-socket-axis).

### Isolated-with-agentd network posture

With `network_access: none`, the agent can still talk to agentd. It loses Internet
access and host loopback, including host model servers and IDE bridges. Check
[closed network requirements](network-filtering.md#the-three-postures) before
starting a model that needs a login.

| What changes | Linux | macOS |
|---|---|---|
| A local server inside the sandbox | Private loopback works | Loopback is blocked |
| Process visibility | Private PID namespace | Host PIDs remain visible |
| Files | Constructed root | Hidden paths remain enumerable |

### Ubuntu blocks `bwrap`

**Symptom.** `bubblewrap` is installed, and still no agent starts with tclaude's
sandbox: `cannot create the bubblewrap … namespaces`. Doctor says **AppArmor keeps
bubblewrap from creating a sandbox**.

**Cause.** Since 23.10, Ubuntu lets a program create a user namespace only if an
AppArmor profile allows it. Ubuntu 26.04 brings that profile for `bwrap`; 24.04 has
it in a package, but doesn't switch it on.

**Fix.** Doctor (**Diagnostics › Doctor** in the dashboard) shows the command to copy.
On Ubuntu 24.04 it's this one, which switches on Ubuntu's own profile for `bwrap`:

```bash
sh -c 'cd "$(mktemp -d)" && apt-get download apparmor-profiles && dpkg-deb -x apparmor-profiles_*.deb . && sudo install -m 644 usr/share/apparmor/extra-profiles/bwrap-userns-restrict /etc/apparmor.d/ && sudo apparmor_parser -r /etc/apparmor.d/bwrap-userns-restrict'
```

It works at once, and stays after a restart. It gives the right to
`/usr/bin/bwrap` alone, and what runs in the sandbox gets no extra rights. The command takes one file
out of the package `apparmor-profiles`. Don't install the whole package for this: it
also confines PHP, Samba, dnsmasq and others. To undo it:

```bash
sudo apparmor_parser -R /etc/apparmor.d/bwrap-userns-restrict && sudo rm /etc/apparmor.d/bwrap-userns-restrict
```

You may also read the advice to set `kernel.apparmor_restrict_unprivileged_userns=0`. That
also works, but takes the protection away for **every** program on the machine.

### An untrusted `bwrap`

**Symptom.** Every launch with tclaude’s sandbox refuses with `tclaude’s sandbox could not
resolve a trusted bubblewrap (bwrap)`, naming a path component and one of
*group/world writable*, *not a regular executable*, or *is not a directory*.
`bwrap` itself runs fine from a shell.

**Cause.** tclaude resolves `bwrap` from `PATH`, follows it to its real path,
and walks that path and every parent directory up to `/`. A launch is only as
trustworthy as the binary that builds its sandbox, so a `bwrap` anyone can
replace is refused rather than exec'd. The same walk applies to the
filtered-network helpers (`pasta`, `nft`, `nsenter`) — see
[network filtering](network-filtering.md).

The walk requires that no component is group- or world-writable, that the
target is a regular file with an execute bit, and that every parent is a
directory. **Ownership is not checked**, so a `bwrap` you built and installed
under your own prefix is fine; a world-writable directory anywhere above it is
not.

**Fix.** Tighten the offending component (`chmod go-w`), or install `bwrap`
somewhere that already satisfies the walk. The refusal names the exact
component, so there is no guessing.

**Not the cause.** This is unrelated to unprivileged user namespaces: the walk
runs before the capability probe, so a trust refusal means the probe never
ran. A namespace failure reads *cannot create the bubblewrap … namespace*
instead.

### Where the sandbox capability probe runs

A successful shell test can miss restrictions inherited by the tmux server.
Check the server's AppArmor or SELinux policy if the pane dies on launch.
Look for a probe warning in the logs. If the server probe fails, tclaude checks
from the preparing process, which may have different rights. The pane still
refuses to run if the host blocks bubblewrap.

## Symptom → cause

| Symptom | Likely cause |
|---------|--------------|
| Files written, exit 0, gone next command | Silent write under a deny in the harness's own sandbox on Linux; tclaude’s refuses it |
| `command not found` for a tool on `$PATH` | Install root under a deny and not reopened |
| Builds fail despite readable caches | Toolchain binary root denied, not just the cache |
| `tclaude: command not found`, socket fine | tclaude's binary dir not reopened — it is never implicit |
| Git can't commit: "Read-only file system" or "Permission denied" in the Git directory | The repository doesn't know the start folder, or a deny covers it; the agent's sandbox notices say which — see [which repository a start opens](#which-repository-a-start-opens) |
| Git loses identity / credential helper | `~/.gitconfig` not reopened — add a file row for it (needs tclaude’s sandbox on Linux) |
| `unsupported_sandbox_profile_file_grant` | A row names a file on an implementation that cannot bind one — use tclaude’s sandbox on Linux |
| `…was a regular file when this rule was authored and is now a directory` | The pathname a file row named was replaced by a directory; re-author the row if that is intended |
| `git add -A`: "can only add regular files" | Claude Code masks a denied path with a `/dev/null` device node — stage specific paths |
| Launch refused, `…reopen_under_deny` | Claude Code not sandbox `on`, or Codex not Linux managed-profile with a verified probe |
| `cannot create the bubblewrap … namespaces` | On Ubuntu, AppArmor — see [Ubuntu blocks `bwrap`](#ubuntu-blocks-bwrap) |
| `could not resolve a trusted bubblewrap (bwrap)` | A group/world-writable component above `bwrap` — see [an untrusted `bwrap`](#an-untrusted-bwrap) |
| Pane dies instantly, `refused: the host denied this process permission to execute bubblewrap` | The tmux server's confinement forbids the exec — see [where the probe runs](#where-the-sandbox-capability-probe-runs) |
| Profile looks strict, nothing is denied | Claude Code sandbox `inherit`/`off` — the deny rows are emitted but the sandbox never engages |
| Agent read a denied path with the `Read` tool | Expected under `deny ~` — that shape reaches layer 1 only |
| Agent reached something the profile denied | Check MCP, which bypasses the sandbox |
| Claude Code loses the model hours into a filtered session | A Claude subscription login refreshes its token at `platform.claude.com`; include `net-anthropic` (see [Network filtering](network-filtering.md#the-model-transport-gate)). The rotated token is written back to `~/.claude/.credentials.json` from inside tclaude’s sandbox |
| `/config`, `/permissions`, or `/model` write fails in the pane | The harness-config floor — reopen the one path, or set `harness_config: "write"` |

## See also

- [Network filtering](network-filtering.md) — the two egress engines, packs,
  and the unix-socket axis.
- [Credential proxies](proxies.md) — git, GitHub, GitLab, Linear and more
  without secrets in the sandbox.
- [Spawning and lifecycle](spawning-and-lifecycle.md) — the full spawn
  guardrail list.
- [Processes › Run scope](processes.md#run-scope) — program steps of an
  agent- or group-scoped process run execute inside the same layer, under
  the agent's or group's profiles, and fail closed when it is unavailable.
- [Permissions and audit](permissions-and-audit.md) — the slug model behind
  `sandbox-profiles.manage` and `agent.sandbox-impl`.
- Claude Code sandboxing: <https://code.claude.com/docs/en/sandboxing>
