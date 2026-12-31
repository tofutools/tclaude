# macOS launchd

Keep a Mac mini running your agents after you disconnect from SSH.
Install the service as the Mac user who will stay logged in to the desktop.

```bash
tclaude service install -- --no-tray --dashboard-port 7878 --persist-operator-token
tclaude service status
```

The LaunchAgent starts at your next GUI login. Drop `--no-tray` for a menu
bar icon. Use plain `tclaude service install` to keep current flags or apply
a [launch profile](systemd.md#launch-profile). Remove the managed job with
`tclaude service uninstall`.

## Caveats

- **Missing harness or offline agents?** Run `tclaude harness ls`. The managed
  job asks your login shell for its environment at startup. If that takes over
  30 seconds it falls back to the plist. Check `~/.tclaude/data/output.log`
  and time the shell with `time $SHELL -l -i -c true`. After fixing your
  profile, run `tclaude service restart`.
- **Sign-in failed?** Log in to the harness as the service user and unlock
  their login keychain. Keep the generated plist at mode 0600 because it may
  include inherited secrets. Avoid `--print-human-token=always`, which logs
  the operator token.
- **Spawn refused with resource limits?** Choose a [sandbox profile](../sandboxing.md)
  without Linux cgroup limits.

<details markdown="1">
<summary>Write and load your own LaunchAgent</summary>

Use absolute paths for the binary, home directory and harnesses. Custom
labels skip tclaude's managed login-shell import. Keep AbandonProcessGroup
so tmux survives daemon exits. Stop any existing daemon before loading.

`~/Library/LaunchAgents/com.example.tclaude-agentd.plist`:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.example.tclaude-agentd</string>

  <key>ProgramArguments</key>
  <array>
    <string>/opt/homebrew/bin/tclaude</string>
    <string>agentd</string>
    <string>serve</string>
    <string>--no-tray</string>
    <string>--dashboard-port</string>
    <string>7878</string>
    <string>--persist-operator-token</string>
  </array>

  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key>
    <string>/Users/you/.local/bin:/Users/you/.local/share/mise/shims:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
  </dict>

  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <!-- Leave the tmux server (and every agent) running when agentd exits. -->
  <key>AbandonProcessGroup</key>
  <true/>

  <key>StandardOutPath</key>
  <string>/Users/you/Library/Logs/tclaude-agentd.log</string>
  <key>StandardErrorPath</key>
  <string>/Users/you/Library/Logs/tclaude-agentd.log</string>
</dict>
</plist>
```

Load it, check it, and restart it after edits:

```bash
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.example.tclaude-agentd.plist
launchctl print gui/$(id -u)/com.example.tclaude-agentd
launchctl kickstart -k gui/$(id -u)/com.example.tclaude-agentd
```

To remove it, run `launchctl bootout gui/$(id -u)/com.example.tclaude-agentd`.

</details>

## Then open the dashboard

At the Mac, `tclaude agent dashboard` opens it. To open it from Spotlight or
Launchpad, `tclaude service launcher install` adds `~/Applications/tclaude.app`;
see [App launcher](../dashboard-config.md#app-launcher). From elsewhere, use an SSH
tunnel to the fixed port, a private network, or `tclaude remote-access`. See
[Reaching the dashboard](index.md#what-a-headless-box-changes) and
[Dashboard](../dashboard.md).
