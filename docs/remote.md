# Operating remotely

- **Approve a request or check any agent** from your phone with the [dashboard](#remote-dashboard-access). For a walkthrough, start with [Answer from your phone](phone-guide.md).
- **Continue one Claude Code conversation** in the [Claude app](#opening-the-session-in-the-claude-app).
- **Let agents on different machines work together** with [Federation](federation.md).

## Remote dashboard access

For occasional laptop access, an [SSH tunnel](server/index.md#then-open-the-dashboard)
keeps the dashboard on localhost. For regular phone access, add a separate HTTPS
listener. You'll need both a device certificate and a passphrase.

### Setup

In the dashboard:

1. On the host, open **Config › Daemon & network › Remote access**.
2. Under **First-time setup**, add the hostname your phone will use to **Extra host names**.
3. Give the first device a name you will recognize if you need to revoke it.

![Prepare a phone connection before generating device credentials](assets/remote-setup.png)

<details markdown="1">
<summary>With commands</summary>

Run on the host. Replace the hostname with the one your phone will use.

```bash
tclaude remote-access setup --host server.example.net --client phone
tclaude service restart
tclaude remote-access status
```

</details>

1. Choose a dashboard passphrase and a separate password for the phone's
   `.p12` certificate bundle. The default listener uses all interfaces on
   port 8443. Use `--bind IP:8443` to limit it to your VPN address.
2. Transfer the bundle securely. Install it as a profile on iOS or a VPN &
   app user certificate on Android. Download the CA from **Add device** and
   trust it on the phone.
3. Open `https://server.example.net:8443`, select your certificate and enter
   the dashboard passphrase. **Stop if the browser warns about the certificate.**
   Check the hostname and CA before entering anything.

!!! warning "Trust only a host you control"
    The CA can sign certificates for any website your device visits. An
    unsandboxed agent can read its key at `~/.tclaude/data/remote-access/ca.key`.
    Remove the CA from your device when you retire or replace it.

[Add the dashboard to your home screen](dashboard.md#installing-it-as-an-app)
for [push notifications](notifications.md#push-to-your-phone-web-push) on iPhone.

<details markdown="1">
<summary>Add a laptop or recover from a lost phone</summary>

Run `tclaude remote-access add-client laptop` for a fresh bundle. After
installation you can delete the password-protected copy under
`~/.tclaude/data/remote-access/clients/` to end dashboard downloads.

**Lost device?** You must replace every certificate to block one device.
Run setup again with `--regenerate-certs` and your original `--bind`
and `--host` values. Omitting `--bind` resets the listener to all interfaces.
Restart agentd to invalidate old certificates and logins. Remove the old CA,
install the new one and issue fresh bundles for all remaining devices.
Remove push delivery separately with `tclaude notifications push rm <device>`.

</details>

### Where to run it

On a LAN or mesh VPN, connect directly to the HTTPS listener.
For an existing trusted VPN or authenticated reverse proxy, you can instead
set `agent.dashboard_bind` to a private interface. This exposes the regular
dashboard with cookie and operator-token authentication alone. Keep it
off the public internet.

Use HTTPS (for example via `tailscale serve`) or localhost for notifications,
[dictation](companion.md#voice-and-dictation) and full clipboard access.

### Live pages from another machine

[Live pages](live-page.md#viewing-pages-from-another-machine) use the same
port. Keep their URLs private. On the regular listener anyone who can reach
the link can view the page until it closes. Remote access also requires a
client certificate. For a dev server use the base path printed by
`tclaude agent show`.

### What is and isn't exposed

You get the full browser dashboard, including **Messages › Access requests**
and remote administration. The [TUI](dashboard.md#the-tui-dashboard) needs
the regular listener because it can't present a client certificate.

## Claude Code Remote Control

Sign in to Claude Code on the host with your Claude account (OAuth).
An API key alone won't pair a session.

### Opening the session in the Claude app

Open the agent's **⋯** menu on your phone or **⚙** on desktop.
Choose **Open in Claude app ↗** or **Turn on Remote Access & open**.
If tclaude needs a fresh link, wait up to 30 seconds and tap the link
in the notification. It opens in the app or at claude.ai/code in your browser.

Treat the link like terminal access. A [linked peer](federation.md) needs
`sessions.attach` or unrestricted trust to see it and the same Claude account
to use it. On a peer, enable Remote Access separately with the agent's toggle
(`groups.members.remote-control`).

### Tracking

The **📱** badge opens tclaude's web terminal. It shows the last known
state, which resume, reincarnate and clone reuse.

### Toggling it

From the agent's shell, check the live pane before toggling. If the pane
is unreadable, status falls back to the last known state.

```bash
tclaude agent remote-control status
tclaude agent remote-control on
tclaude agent remote-control off
```

An agent needs `self.remote-control` or can ask with `--ask-human <timeout>`.
Managers can use `--target <selector>` with group ownership or
`agent.remote-control`.

### At spawn

Check **Start with remote control** in the spawn dialog or use one of these commands.

```bash
tclaude session new --remote-control
tclaude agent spawn mygroup --remote-control
```

An explicit choice overrides the group's **📱 remote policy**, then the
spawn profile, then the default (off). You can still toggle it later.
