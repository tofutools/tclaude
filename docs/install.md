# Install

Install tclaude on the machine where your agents will run. You’ll know it’s
ready when the dashboard opens and **Diagnostics › Doctor** shows no
blocking issues.

Already installed? [Open the dashboard](#4-open-the-dashboard) or
[start your first agent](learn/start.md#1-your-first-agent).
For other ways to install, see [All the options](#all-the-options).

**You need** Linux or macOS (WSL counts as Linux), and at least one coding CLI, installed and
logged in: Claude Code, Codex CLI, OpenCode, Copilot CLI, or, in beta, Gemini CLI, pi and Mistral
Vibe.

## 1. Install tclaude

Choose one installation method.

**Homebrew** installs tmux for you.

```bash
brew install tofutools/tap/tclaude
```

**Go 1.27 or later**. Install tmux separately before running setup.

```bash
go install github.com/tofutools/tclaude@latest
```

## 2. Run setup

```bash
tclaude setup --install-agent-skills --install-default-agent-permissions
```

This lets tclaude see what each agent is doing, and lets agents write to each other. It asks a
few questions, and the defaults are fine to begin with. One of them reaches beyond tclaude: how
long Claude Code waits when an agent asks you something. With the default, 5 minutes, **every**
Claude Code session of yours goes on without your answer after that. Say no to keep it waiting.

## 3. Start the daemon

In a terminal of its own:

```bash
tclaude agentd serve --persist-operator-token
```

Leave it running. It's what everything in the dashboard goes through. The flag keeps the token
that tells your commands from an agent's, so you don't have to copy it.

## 4. Open the dashboard

```bash
tclaude agent dashboard
```

It opens in your browser, already signed in. Run the command again when you need a new link.

## 5. Look at Doctor

A number on **Diagnostics** means that tclaude has a question or found a problem.
Open **Diagnostics**, then **Doctor**. Red issues stop agents from starting.
Follow the suggested fix, then select **Re-check**.

![Open Diagnostics, choose Doctor and find Re-check](assets/install-doctor.png)

**On Linux**, run `tclaude setup --check` to check for `bwrap` and, for Claude Code’s own
sandbox, `socat`. New installations use tclaude’s built-in sandbox by default.
See [Optional Linux sandbox setup](#optional-linux-sandbox-setup).

When you're happy with tclaude, let it start by itself: **Config › Installation › Start on
login…**

**Next:** [Start: one agent, then a team](learn/start.md).

<a id="linux-prerequisites"></a>

## Optional Linux sandbox setup

On a new installation, tclaude starts agents in a sandbox by default.
The built-in sandbox uses the operating system to enforce a profile’s rules.
For example, you can let an agent edit its project while keeping your Documents
folder private. [Check which rules apply to an agent](sandbox-guide.md#what-may-this-agent-reach).

For the built-in sandbox on Linux, you need `bubblewrap` (`bwrap`) and working user namespaces.
On Ubuntu 26.04, install it with:

```bash
sudo apt install bubblewrap
```

For Claude Code’s own sandbox, also install `socat` (`sudo apt install socat`).

**Using [packet filtering](network-filtering.md#the-packet-engine)?** Add
`pasta` (from `passt`), `nft` (from `nftables`) and `nsenter` (from `util-linux`):

```bash
sudo apt install passt nftables util-linux
```

If you use packet filtering, open **Groups** after the agent starts. Select the
agent’s lock or warning icon to read the launch warnings. On a phone, choose
**Sandbox details** from the agent’s menu.
A missing helper or an older `pasta` can leave the agent with unrestricted network access.

**On Ubuntu 24.04**, Doctor may flag `bubblewrap` even after installation because Ubuntu blocks it.
Doctor shows the command that solves it, and
[Ubuntu blocks `bwrap`](sandboxing.md#ubuntu-blocks-bwrap) explains it.

If you skip the built-in sandbox, [choose a different implementation](sandboxing.md#who-enforces-sandbox-impl)
when you start the agent. Choosing `off` removes confinement and persists across relaunches.

## All the options

### Platforms

| Platform | Support |
|---|---|
| Linux | Supported |
| macOS | Supported |
| WSL | Supported as Linux, with some window-focus limitations |
| Native Windows | Not supported |

### Ways to install

Choose one method in [step 1](#1-install-tclaude). To skip compilation, download
the CLI archive for Linux amd64/arm64 or macOS arm64 from
[Releases](https://github.com/tofutools/tclaude/releases), extract it and place
`tclaude` on your `PATH`. Install tmux separately.

The CLI includes the daemon. If you also need a standalone `tclaude-agentd`,
download its matching archive or run `go install github.com/tofutools/tclaude/cmd/tclaude-agentd@latest`.
Keep both binaries on your `PATH`.

### What setup does

Setup checks tmux, installs hooks for supported [coding CLIs](harnesses.md)
and offers desktop notifications. New installations default to sandboxing agents.
The flags in [step 2](#2-run-setup) add coordination skills and default agent permissions.

<details markdown="1">
<summary>Check or repair an integration</summary>

Run `tclaude setup --check` to see what's missing. To repair Codex hooks,
run `tclaude setup --harness codex`. See `tclaude setup --help` for optional
skills and sandbox settings.

</details>

### Run the daemon

Everything beyond solo sessions goes through the daemon, `agentd`. Start it
in a terminal outside any sandbox. Choose how to start it.

- **In a terminal.** `tclaude agentd serve` runs in the foreground and stops
  when you close the terminal or log out. Good for trying tclaude out.
- **Start on login.** **Config › Installation › Start automatically** in the
  dashboard has **Start on login…**, or run `tclaude service install` while
  agentd is running. It writes a systemd user unit (Linux) or a LaunchAgent
  (macOS) that runs agentd with the flags it runs with now, and takes effect
  at your next login. Agents keep running when the unit restarts agentd. On
  Linux, agentd also stops at logout unless lingering is on, which needs
  root; `tclaude service install` prints the `sudo loginctl enable-linger`
  command to run.
  See [systemd](server/systemd.md#let-tclaude-write-the-unit) and
  [launchd](server/launchd.md).

- **App menu.** Run `tclaude service launcher install` with a persisted token.
  The [launcher](dashboard-config.md#app-launcher) starts the daemon if needed and opens the dashboard.

- **A service on a server.** For a headless machine, see
  [Running tclaude on a server](server/index.md).

For bookmarks and SSH tunnels, set a fixed **Dashboard port** in
**Config › Daemon & network**. Keep the dashboard on loopback unless you
[set up remote access](remote.md). Under a service manager, avoid
`--print-human-token=always` because it puts the token in service logs.

### The operator token

Treat this token like a password. It gives you operator access to the dashboard
and commands that manage permissions, services and updates.

**Dashboard link expired?** Run `tclaude agent dashboard` again in your own terminal.
Use `--print` to get a one-time link for another browser.

**Command refused?** Check which token your shell uses. An old
`TCLAUDE_HUMAN_TOKEN` overrides the saved token. If you followed step 3,
run `unset TCLAUDE_HUMAN_TOKEN` and retry.

<details markdown="1">
<summary>Find or replace a token</summary>

- **From the startup banner.** In a terminal, `tclaude agentd serve` prints
  `export TCLAUDE_HUMAN_TOKEN="tclo_…"`. Run that line in the shell you work
  in. The CLI uses `TCLAUDE_HUMAN_TOKEN` before anything else.
- **From the file.** With `--persist-operator-token`, the token is in
  `~/.tclaude/data/operator_token` (mode 0600). The CLI reads it there when
  `TCLAUDE_HUMAN_TOKEN` is not set, so you need not export anything.
  `cat ~/.tclaude/data/operator_token` prints it for a browser sign-in.
- **From the keychain.** With `--persist-operator-token-keychain`, it is
  stored under service `tclaude`, account `operator_token`. Export it
  yourself:

    ```bash
    # macOS: the entry holds "go-keyring-base64:" plus the token in base64
    export TCLAUDE_HUMAN_TOKEN="$(security find-generic-password -s tclaude -a operator_token -w \
      | sed 's/^go-keyring-base64://' | base64 -D)"
    # Linux (Secret Service)
    export TCLAUDE_HUMAN_TOKEN="$(secret-tool lookup service tclaude username operator_token)"
    ```

    If the keychain cannot be reached, agentd logs an error and uses a fresh
    token for that run.

**Rotating it.** Without persistence, restarting agentd mints a new token.
With the file, delete `~/.tclaude/data/operator_token` and restart agentd;
with the keychain, delete the `tclaude` / `operator_token` entry and restart.
Then export the new token wherever you exported the old one.

</details>

### Keep tclaude updated

For Homebrew, run `brew upgrade tofutools/tap/tclaude`. For other package managers,
use their upgrade command.

For Go and release builds, open **Config › Installation › Updates**. Choose
a method, click **Test method**, then **Update now**. Automatic updates are
opt-in. Choose **Wait while agents are working** to defer a scheduled restart.

<details markdown="1">
<summary>With commands</summary>

```bash
tclaude update config show
tclaude update --dry-run
tclaude update --apply
```

Use `tclaude update --rollback` to restore the previous binaries.

</details>

[How tclaude updates itself](federation-admin.md#how-tclaude-updates-itself)
covers detection, every method, the schedule and rollback.
