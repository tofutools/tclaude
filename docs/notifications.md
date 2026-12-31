# Notifications

Want to know when an agent needs permission? Open **🔔 › All notifications** and
turn on notifications. Untick **Goes idle / finishes** to skip routine updates.
[Phone push](#push-to-your-phone-web-push) has its own choices for each alert type.

In the dashboard:

1. Open the **🔔** and check **All notifications**.
2. Clear **Goes idle / finishes** and select **Presents a pull request**.
3. Check **Deliver via** to see where the next review alert will appear.

![Choose which events deserve a banner](assets/focus-alerts.png)

> **You, to the Steward:**
> **“Tell me which alerts are enabled for pull requests and idle agents.”**

## What setup configures

Desktop alerts start off. `tclaude setup` asks once and remembers your choice.
It installs status hooks and, on WSL, registers the handler for clicks.
Change your choices later in **Config › Notifications**.

## Configuration

Choose where banners appear under **Deliver via**.

| Choose | Where you’ll see it |
|---|---|
| Desktop (default) | On the computer running the daemon |
| Browser | In your open dashboard, useful for [remote work](remote.md). Allow notifications in a secure browser tab. |
| Both | In both places |

<details markdown="1">
<summary>Desktop rules in ~/.tclaude/data/config.json</summary>

```json
{
  "notifications": {
    "enabled": true,
    "transitions": [
      {"from": "*", "to": "idle"},
      {"from": "*", "to": "awaiting_permission"},
      {"from": "*", "to": "awaiting_input"},
      {"from": "*", "to": "error"},
      {"from": "*", "to": "exited"}
    ],
    "cooldown_seconds": 5
  }
}
```

- `transitions` — `{from, to}` rules with `*` wildcards; the defaults above
  apply when the list is omitted.

- `cooldown_seconds` — per-session rate limit (default 5) so a flapping
  state does not spam you.
- `human_messages` — also notify when an agent sends `tclaude agent
  notify-human` (default true when enabled; these banners are exempt from
  the cooldown). See [Agents and groups](agents-and-groups.md).
- `notification_command` — an argv array that replaces the platform
  mechanism entirely; tclaude writes `{"title", "body", "sessionID"}` as
  JSON to its stdin and gives it 5 seconds.

</details>

## Presented PRs

Under the bell, tick **Presents a pull request** to hear when an agent
submits a PR for review. Turn on notifications too. Muted agents still
show the PR in **Groups**.

## Push to your phone (Web Push)

Open the dashboard over HTTPS. On iPhone, add it to the Home Screen and
open it there. Follow [phone setup](phone-guide.md#let-it-tell-you) to
subscribe and send a test.

In the dashboard:

1. Open **More › Phone push** and enable **This device**.
2. Allow notifications, tap **Send test** and check the lock screen.

![Subscribe this phone and test delivery](assets/phone-push.png)

Push shares the master switch and agent and group mutes with desktop alerts.
Subscribe separately on each machine whose alerts you want.

| Default | Alerts |
|---|---|
| On | Access requests, questions, chat directed to you, tool permissions and input prompts |
| Off | Other agent messages, PRs, idle, errors and exits |

**Lock screen privacy.** Names, subjects and requested permissions can appear.
Turn on **Content-free** to show only “tclaude needs you”.

<details markdown="1">
<summary>Manage devices and categories from a terminal</summary>

```bash
tclaude notifications push status          # categories, content-free, devices
tclaude notifications push devices
tclaude notifications push set idle on     # any category, or content-free
tclaude notifications push test [<device>]
tclaude notifications push rm <device>
tclaude notifications push reset-keys --yes   # new key; every device re-subscribes
```

</details>

## Click-to-focus per platform

| Platform | What you need to open the terminal from a banner |
|---|---|
| Linux | `xdotool` or `kdotool` on KDE Plasma Wayland |
| macOS | `brew install terminal-notifier` |
| WSL | Windows Terminal and the `tclaude://` handler. Run `tclaude setup --force` to register it again. |

## Troubleshooting

1. `tclaude setup --check` — hooks and protocol handler in place?
2. `~/.tclaude/data/config.json` has `"enabled": true`?
3. Does the transition match your rules? The defaults do not fire on
   `*→working`, and rapid changes within `cooldown_seconds` are dropped.
