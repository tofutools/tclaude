# tclaude

## From one agent to an organization, and back again

tclaude lets one developer, or a few, run whole teams of coding agents, and get
done what used to take an organization.

You don't draw the org chart up front. Begin with one agent and one task, and
let the rest follow the work: add a team, split it, move an agent to where it's
needed, clone one that knows the subject, set up a task force for a week, and
retire what you no longer need. Across all your projects, up and down.

![The dashboard with the chat open: you ask in the team's channel why search is slow, and an agent answers in the thread with numbers](assets/dashboard-chat.png)

Work at the level that suits you right now:

- **Lead the organization:** say what you want, decide, and let the teams do it.
- **Work with one agent:** open its terminal and type, as in any coding CLI.
- **Anywhere in between:** follow a team's channel, or step into one thread.

One project may need you to read every change, another only a decision now and
then. Change level whenever you like: your tools and your teams stay as they are.

**Say what you want, or do it by hand.** Drag agents and teams around yourself, or
describe the organization you need: "one more developer on the shop, one who only
reviews, and a small team for the release". Your agents set it up, as far as you allow
them to. [An example, from one agent to several teams and back](changing-organization.md).

**You don't have to learn it all first.** tclaude can do a lot, and it brings its own
guide: [the Steward](learn/start.md#2-meet-your-guide), an agent that knows tclaude and sees your setup. Ask it
"what can I do here?", "what needs me?" or "set up a team for this repo". It
explains, points at the button, or does it for you once you approve.

Other tools are a place to code in; tclaude is a place to run teams.

## Where to begin

1. [Install tclaude and open the dashboard](install.md).
2. **[Start: one agent, then a team](learn/start.md):** your first agent, your guide, and a small
   team that you follow in the chat.
3. **[Your organization changes](changing-organization.md):** grow, split, move, clone, shrink, and
   bring back, with one example all the way.
4. **[Working with your agents](working-with-agents.md):** a day with a team: what needs you, what you
   say, and what goes on without you.
5. **[How much they may do](how-much-they-may-do.md):** what your agents may do, touch and spend.

![The dashboard with several groups of agents, on different coding CLIs](assets/dashboard-groups.png)

## How it works

tclaude runs on your own machine. It starts coding CLIs ("harnesses") in tmux: Claude Code, OpenAI
Codex CLI, OpenCode, GitHub Copilot CLI, and, in **beta**, Google Gemini CLI, pi and Mistral Vibe.
A team can mix them. They can't all do the same, and tclaude says so instead of pretending: see
[Harnesses](harnesses.md).

A daemon, `agentd`, knows each agent, decides what it may do, and carries the messages.
[Architecture](architecture.md) tells how the parts fit together.

You don't need a team to use it. In a terminal, bare `tclaude` starts your coding CLI in a
[session](sessions.md) that goes on when you close the window, and `tclaude ask` answers a
[quick question](ask.md):

```bash
git diff | tclaude ask "what correctness risks do you see?"
```

## Look something up

| Goal | Start here |
|---|---|
| Answer an agent or give it work | [Work with agents](work-with-agents.md) |
| Stop and wake a team | [Group power controls](learn/stop-and-wake.md) |
| Find earlier work in the dashboard | [Search and resume](learn/find-work.md) |
| Schedule work or respond to events | [Automations](automations.md) |
| Move a team or restore a backup (beta) | [Moving and backup](learn/move-team.md) |
| Understand the moving parts | [Architecture](architecture.md) |
| Pick and configure a harness | [Harnesses](harnesses.md) |
| Keep coding sessions alive and move between them | [Sessions](sessions.md) |
| Find or resume past work from any harness | [Conversations](conversations.md) |
| Ask a quick, resumable question from the shell | [Ask](ask.md) |
| Work on branches in parallel | [Worktrees](worktrees.md) |
| Get alerted when an agent needs you | [Notifications](notifications.md) |
| Form agent teams that talk to each other | [Groups](groups-guide.md) |
| Keep a short list of what each group does next | [Task boards](taskboard-guide.md) |
| Talk with your agents in channels and threads | [Chat](chat.md) |
| Give yourself and your agents a picture and a status | [Pictures and status](about.md) |
| Spawn agents and manage their lifecycle | [Spawning and lifecycle](spawning-and-lifecycle.md) |
| Control what agents may do, and see what they did | [Permissions and audit](permissions-and-audit.md) |
| Deploy whole rosters from templates, on a schedule | [Teams at scale](teams-at-scale.md) |
| Watch the whole fleet from a browser | [Dashboard](dashboard.md) |
| Answer from your phone | [Phone](phone-guide.md) |
| Operate away from the host machine | [Remote](remote.md) |
| Link your instance with colleagues' or your other machines | [Federation](federation.md) |
| Export, snapshot, share or archive an agent's state | [Portable Agent Format](paf.md) |
| Confine what agents can touch | [Sandbox](sandbox-guide.md) ([reference](sandboxing.md)) and [network filtering](network-filtering.md) |
| Give tokenless agents git, GitHub, GitLab, Linear, AWB or HTTP API access | [Proxies](proxies.md) |
| Run enforced multi-step workflows | [Processes](processes.md) |
| Share a workflow as a file | [Portable Workflow Format](pwf.md) |
| Back up agents and groups | [Backup (beta)](backup.md) |
| See what your agents use and cost | [Cost and usage](usage-guide.md) |
| Status bars, usage reports, DB inspection | [Utilities](utilities.md) |

`tclaude <command> --help` lists every flag.

## Installation

Installing has its own page: [Install](install.md), with
[all the options](install.md#all-the-options).
