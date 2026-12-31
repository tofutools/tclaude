# systemd

## Let tclaude write the unit

Run these as your [server account](index.md). This example fixes the dashboard
port for SSH and lets the CLI read the operator token.

```bash
tclaude service install -- --no-tray --dashboard-port 7878 --persist-operator-token
sudo loginctl enable-linger "$USER"
tclaude service status
```

Look for an enabled user unit and lingering. Lingering starts it at boot
and keeps it running after logout. If agentd is already running, the service
takes over at the next login or boot. To switch now, stop the foreground
daemon and run `systemctl --user start tclaude-agentd.service`.

Use plain `tclaude service install` to reuse the current daemon's flags.
**Config › Installation › Start automatically** does the same.
`tclaude service uninstall` removes a tclaude-managed unit.

### Launch profile

To keep a particular set of flags and variables across installs, start with
what's running. Review it before installing.

```bash
tclaude service launch use-running
tclaude service launch show
```

Edit the profile in **Start automatically** or with
`tclaude service launch set --help`. Use `--env KEY=VALUE` for ordinary
settings and `--inherit KEY` for secrets. Inheritance copies the running
daemon's value into the protected environment file at install time.

With a profile, run `tclaude service install` without extra flags. A hand-started
daemon shows `not_applied`. For units you manage yourself, tclaude compares
the daemon with the actual unit and leaves that unit to you.

## PATH and environment

If a harness works over SSH but disappears from `tclaude harness ls`, check
`~/.config/tclaude/agentd.env`. Installation saves your PATH and existing
service variables. Add any shell-only settings there, including shim directories
in PATH. Keep the file at mode 0600. Restart with `tclaude service restart`
and check again. Existing tmux panes may retain their old environment.

## Restarts, and whether the agents survive them

Check `tclaude service status` before restarting. **KillMode=process** keeps
tmux and its agents alive when systemd stops agentd. A “left-over process”
notice is expected.

With `control-group` or `mixed`, a direct systemd restart can kill tmux
inside the unit. In that case `tclaude service restart` restarts in place,
keeping the old flags and environment. If tmux dies, [resume the agents](index.md#what-has-to-keep-running).

## Journal hygiene

Check startup with `journalctl --user -u tclaude-agentd` and ongoing activity
in **Diagnostics › Logs**. Keep `--print-human-token=always` out of units.
It sends the operator token to the journal.

## A user unit with lingering

<details markdown="1">
<summary>Write a unit by hand for a custom installation</summary>

Create the environment file first. If it already exists, edit its PATH in place.

```bash
mkdir -p ~/.config/tclaude ~/.config/systemd/user
(umask 077; set -C; printf 'PATH=%s\n' "$PATH" > ~/.config/tclaude/agentd.env)
```

`~/.config/systemd/user/tclaude-agentd.service`:

```ini
[Unit]
Description=tclaude agentd

[Service]
Type=simple
EnvironmentFile=%h/.config/tclaude/agentd.env
ExecStart=%h/.local/bin/tclaude agentd serve --no-tray --dashboard-port 7878 --persist-operator-token
# Stop only agentd, not the tmux server it started (see below).
KillMode=process
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
```

Point `ExecStart` at wherever `tclaude` is installed (`command -v tclaude`).
`tclaude-agentd serve` works the same if you installed the standalone daemon,
as long as `tclaude` is on the unit's `PATH` too.

```bash
sudo loginctl enable-linger "$USER"
systemctl --user daemon-reload
systemctl --user enable --now tclaude-agentd.service
systemctl --user status tclaude-agentd.service
```

</details>

## Hardening options to avoid

- **PrivateTmp** can hide the tmux socket from your shell. For private tmp,
  share an absolute `TMUX_TMPDIR` across shell, daemon and tmux.
- **ProtectHome** can block repositories, credentials and tclaude data.
- **ProtectControlGroups** can prevent agents from joining their cgroups.

## Cgroup delegation (resource limits)

For [sandbox limits](../sandboxing.md), resource-only mode or per-agent
accounting, tclaude needs a writable cgroup v2 subtree. Missing delegation
blocks launches with explicit limits or resource-only mode.

<details markdown="1">
<summary>Check controllers and choose a unit layout</summary>

First check that your user manager has the controllers to hand down:

```bash
cat /sys/fs/cgroup/user.slice/user-$(id -u).slice/user@$(id -u).service/cgroup.controllers
```

If `cpu` or `memory` (or `pids`, if you set PID limits) is missing, add a
drop-in with `sudo systemctl edit user@.service`:

```ini
[Service]
Delegate=cpu memory pids
```

Then log out and back in, or reboot. tclaude supports two layouts.

### Delegating to the agentd unit

Add this to the `[Service]` section of `tclaude-agentd.service`:

```ini
Delegate=cpu memory pids
DelegateSubgroup=tclaude-supervisor
OOMPolicy=continue
```

On systemd 254+, DelegateSubgroup keeps the parent free of processes so
tclaude can create sibling cgroups. OOMPolicy keeps one agent hitting its
memory limit from stopping the unit. Keep `KillMode=process` for restarts.

### Keeping agents alive across agentd restarts

The cleaner layout gives the tmux server its own long-lived, delegated unit,
and points `agentd` at that unit's cgroup. `agentd` can then be restarted or
upgraded freely, and the agent panes and their cgroups are never in its
cgroup.

`~/.config/systemd/user/tclaude-tmux.service`:

```ini
[Unit]
Description=tclaude tmux server

[Service]
Type=forking
EnvironmentFile=%h/.config/tclaude/agentd.env
ExecStart=/usr/bin/tmux -L tclaude start-server \; set-option -g exit-empty off
ExecStop=/usr/bin/tmux -L tclaude kill-server
Delegate=cpu memory pids
DelegateSubgroup=server
OOMPolicy=continue
Restart=on-failure

[Install]
WantedBy=default.target
```

The panes inherit this unit's environment, so it gets the same
`EnvironmentFile`. `exit-empty off` keeps the server up with no agents on
it. Stopping this unit stops every agent.

Find the unit's cgroup path:

```bash
systemctl --user show -p ControlGroup --value tclaude-tmux.service
# e.g. /user.slice/user-1000.slice/user@1000.service/app.slice/tclaude-tmux.service
```

Then give `agentd` that path under `/sys/fs/cgroup`, and order it after the
tmux unit. In `tclaude-agentd.service`, drop `KillMode=process`, add the
`[Unit]` lines, and replace the `ExecStart=` line (a `Type=simple` unit allows
only one):

```ini
[Unit]
Requires=tclaude-tmux.service
After=tclaude-tmux.service

[Service]
ExecStart=%h/.local/bin/tclaude agentd serve --no-tray --dashboard-port 7878 --persist-operator-token \
  --resource-delegation-dir /sys/fs/cgroup/user.slice/user-1000.slice/user@1000.service/app.slice/tclaude-tmux.service
```

If startup fails, check that the tmux unit is running inside the specified
directory and that it provides cpu and memory. With external delegation,
agentd relies on that unit to start tmux.

</details>

## A system unit under a dedicated user

Install units under `/etc/systemd/system/` with `WantedBy=multi-user.target`.
Add `User=tclaude` and `Group=tclaude` under each `[Service]` and replace
`%h` with that account's home. System units can skip lingering and the user
manager drop-in. A separate tmux unit uses
`/sys/fs/cgroup/system.slice/tclaude-tmux.service`.

Give the account write access to repositories and run harness logins and
CLI commands as that user.

## Then open the dashboard

[Forward port 7878 over SSH](index.md#then-open-the-dashboard). For a dedicated
account, print the link with `sudo -iu tclaude tclaude agent dashboard --print`.
