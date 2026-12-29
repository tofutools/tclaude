# tclaude

[![CI Status](https://github.com/tofutools/tclaude/actions/workflows/ci.yml/badge.svg)](https://github.com/tofutools/tclaude/actions/workflows/ci.yml)
[![Docs](https://img.shields.io/badge/docs-tofutools.github.io%2Ftclaude-blue)](https://tofutools.github.io/tclaude/)

## From one agent to an organization, and back again

tclaude lets one developer, or a few, run whole teams of coding agents, and get
done what used to take an organization.

You don't draw the org chart up front. Begin with one agent and one task, and
let the rest follow the work: add a team, split it, move an agent to where it's
needed, clone one that knows the subject, set up a task force for a week, and
retire what you no longer need. Across all your projects, up and down.

Work at the level that suits you right now:

- **Lead the organization:** say what you want, decide, and let the teams do it.
- **Work with one agent:** open its terminal and type, as in any coding CLI.
- **Anywhere in between:** follow a team's channel, or step into one thread.

One project may need you to read every change, another only a decision now and
then. Change level whenever you like: your tools and your teams stay as they are.

**Say what you want, or do it by hand.** Drag agents and teams around yourself, or
describe the organization you need: "one more developer on the shop, one who only
reviews, and a small team for the release". Your agents set it up, as far as you allow
them to. [An example, from one agent to several teams and back](https://tofutools.github.io/tclaude/changing-organization/).

**You don't have to learn it all first.** tclaude can do a lot, and it brings its own
guide: [the Steward](https://tofutools.github.io/tclaude/learn/steward/), an agent that knows tclaude and sees your setup. Ask it
"what can I do here?", "what needs me?" or "set up a team for this repo". It
explains, points at the button, or does it for you once you approve.

Other tools are a place to code in; tclaude is a place to run teams.

![The chat: you ask in the team's channel why search is slow, and an agent answers in the thread with numbers](docs/assets/chat-channel.png)

## What you get

- **[Chat](https://tofutools.github.io/tclaude/chat/)**: each team has a
  channel. Ask in it, and an agent answers in the thread, with numbers, pictures
  or a pull request. Agents ask you there too, and you pick an answer, also from
  your phone. (Off by default: switch it on under **Config › Chat**.)
- **Teams**: groups with subgroups, each with its own members, roles and
  context. Agents message each other, and may start others where you allow it.
  Deploy a whole team or a temporary task force from a template.
- **One place to see and steer it all**: a dashboard in the browser and on the
  phone shows who is working and who waits for you, with cost, branch, PR and
  CI, down to each live terminal.
- **[Task boards](https://tofutools.github.io/tclaude/taskboard/)**: what each
  team is doing now and next.
- **Rights and limits**: each agent has an identity and only the permissions you
  give it, with a log of what was allowed and denied. Budgets can stop an agent
  that spends too much.
- **Sandboxing and network filtering**: one profile, enforced through
  bubblewrap, Seatbelt or the harness's own sandbox.
- **Lasting sessions and history**: agents keep running when you look away. Resume a
  session, and search the conversations of nearly every harness in one place.
- **Automation**: schedules, triggers on PRs and CI, multi-step workflows,
  credential proxies, and shell-native `tclaude ask`.
- **Across machines**: link them through a self-hosted
  [hub](https://tofutools.github.io/tclaude/federation/); move or snapshot
  agents, and resume them on another harness or model with the
  [Portable Agent Format](https://tofutools.github.io/tclaude/paf/).

![The tclaude operations dashboard watching a mixed-harness fleet](docs/assets/dashboard-groups.png)

## How it works

`tclaude` is a self-hosted Go CLI plus daemon that runs vendor coding CLIs
("harnesses") in tmux, on your own machine. It wraps seven of them:
[Claude Code](https://claude.ai/code),
[OpenAI Codex CLI](https://developers.openai.com/codex/cli),
[OpenCode](https://opencode.ai),
[GitHub Copilot CLI](https://github.com/features/copilot/cli),
[Google Gemini CLI](https://github.com/google-gemini/gemini-cli) (beta),
[pi](https://github.com/earendil-works/pi) (beta), and
[Mistral Vibe](https://github.com/mistralai/mistral-vibe) (beta). A team can mix
vendors and switch as models improve. tclaude is MIT-licensed; the models are the only
external part.

Harnesses don't all expose the same primitives; tclaude says so instead of
pretending. See the
[capability matrix](https://tofutools.github.io/tclaude/harnesses/).

## Install

Linux and macOS (WSL counts as Linux). You also need tmux and at least one
harness CLI. On Linux, Claude Code's sandbox also needs `bubblewrap` and
`socat` (tclaude's own sandbox needs `bubblewrap`); `tclaude setup` checks for
them.

| Install | How | Updates |
|---|---|---|
| From source | `go install github.com/tofutools/tclaude@latest` (Go 1.27+), or `go install . ./cmd/...` in a checkout | tclaude's own updater, once you opt in (`go_install` or `source_checkout`) |
| Release binary | an archive from the [Releases page](https://github.com/tofutools/tclaude/releases) | tclaude's own updater, once you opt in (`release`, checksum-verified) |
| Homebrew | `brew install tofutools/tap/tclaude` | `brew upgrade`, run by you; tclaude can tell you when a release is out |

Other package managers (Nix, mise, apt, dnf) work like Homebrew: the package
manager updates tclaude.

Then run setup once, which installs the hooks tclaude needs:

```bash
tclaude setup --install-agent-skills --install-default-agent-permissions
```

[Installation](https://tofutools.github.io/tclaude/#installation) covers
every option, the operator token, and keeping tclaude updated.

## Quick start

```bash
tclaude agentd serve --persist-operator-token   # start the daemon; keep it running
tclaude agent dashboard                          # open the dashboard in your browser
```

`--persist-operator-token` keeps the operator token, which proves a command
comes from you rather than an agent, in a private file the CLI reads itself.
Without it, copy the `export TCLAUDE_HUMAN_TOKEN=…` line the daemon prints
into the shell you work in.

To make it permanent, open **Config › Installation** in the dashboard. It
starts agentd when you log in and sets up updates. The CLI equivalents:

```bash
tclaude service install                  # start agentd at login
tclaude service launcher install         # add tclaude to your app menu
tclaude update config show               # how this install updates; opt in with `set`
```

In the dashboard, **+ new group** sets a working directory, and the group's
spawn button starts an agent with a first task. Watch its status, open its
terminal with **focus**, and read the team's mail under **Messages**.

Prefer the shell? Bare `tclaude` starts your harness in a tmux session, and
`tclaude ask "…"` answers a quick question.

**New here? Follow the [Learn path](https://tofutools.github.io/tclaude/learn/):**
short hands-on tutorials from installing to running your first agent team.

## Documentation

- [Learn](https://tofutools.github.io/tclaude/learn/): tutorials for new users.
- [Architecture](https://tofutools.github.io/tclaude/architecture/): how
  sessions, conversations, agents and the daemon fit together.
- [Harnesses](https://tofutools.github.io/tclaude/harnesses/): the seven
  harnesses and what each supports.
- [Full documentation](https://tofutools.github.io/tclaude/): everything else,
  from fleet operations to sandboxing and federation.

[License](LICENSE) (MIT)
