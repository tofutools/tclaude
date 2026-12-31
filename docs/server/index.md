# Running tclaude on a server

Start a task on a home server, close your laptop, then check the agent's
terminal from another machine. All you need on the laptop is SSH and a browser.

## What a headless box changes

[Install tclaude](../install.md), tmux and your harness on the server.
SSH in as the account that will run tclaude and sign in to the harness.
For example, `codex login --device-auth` gives you a code to use in a browser
on another machine. A [linked machine](../federation-setup.md) can also send
credentials with `tclaude harness credentials push`.

Start the daemon in that shell for a first try. Keep the shell open.

```bash
tclaude agentd serve --no-tray --dashboard-port 7878 --persist-operator-token
```

The CLI reads the operator token from `~/.tclaude/data/operator_token`
(mode 0600). Keep it private. Avoid `--print-human-token=always` in a service
because it writes the token to logs.

## Then open the dashboard

From a second terminal **on your laptop**, forward the dashboard port.

```bash
ssh -L 7878:127.0.0.1:7878 you@server
```

Inside that SSH session, check that the daemon sees your harness and get a sign-in link.

```bash
tclaude harness ls
tclaude agent dashboard --print
```

Open the printed link in your laptop browser within a minute. Run the last
command again for a fresh link. Keep the tunnel open while you use the
[dashboard](../dashboard.md). For phone access, see [Operating remotely](../remote.md).

## What has to keep running

Before you disconnect, put `agentd` under a supervisor so the dashboard and
scheduler stay up. Stop the foreground daemon before starting its replacement.
Keep port 7878 in the service to reuse the tunnel.

- [Linux with systemd](systemd.md) can start at boot, even before you log in.
- [macOS with launchd](launchd.md) starts at GUI login.
- [Ansible](ansible.md) installs a user service across Linux hosts.

Agents run in a separate tmux server. Restarting just `agentd` lets it pick
up existing panes. If tmux dies or the machine reboots, resume offline agents
from the dashboard or run `tclaude agent resume <agent>`.

> **Ask the Steward**
>
> Which harnesses can this server see? Will my agents survive a service restart?
