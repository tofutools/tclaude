# tclaude agent instructions

`AGENTS.md` is a symlink to this file. Every agent reads it at its start, so keep
it short: what holds for most work here. Details belong in `CONTRIBUTING.md` and
`docs/`, history in git.

## What tclaude is

A Go CLI and daemon that run coding agents in tmux, with sessions, conversation
search, usage, worktrees, and agents that work together.

It works with several harnesses (`claude|codex|opencode|copilot|gemini|pi|vibe`,
plus `shell`), through `pkg/claude/harness`. Many names still say `Claude` or
`TCLAUDE_` where any harness is meant. Don't mass-rename them.

## Build and test

```bash
go build ./...
scripts/test.sh ./pkg/claude/conv/...            # focused tests
golangci-lint run ./... ./pkg/testdata/*/
go install . ./cmd/...                           # all three binaries
```

Build, and run the tests that your change touches; PR CI runs all that it can
reach, on Linux only: for changes that matter on macOS (Seatbelt, sandbox,
darwin files) add the trailer `CI-macOS: true` to the head commit, in the same
last paragraph as the other trailers.

Linux and macOS are supported, WSL counts as Linux. Native Windows isn't; the
`_windows.go` files are left over.

## Where to look

- `main.go` (CLI) and `cmd/tclaude-agentd/main.go` (daemon); what both need at
  their start is in `pkg/claude/cli`. Commands are wired in `pkg/claude/claude.go`.
- `CONTRIBUTING.md`: tests, CI, the dashboard's frontend, code layout.
- `docs/`: one page per area, e.g. `harnesses.md`, `adding-a-harness.md`,
  `agents-and-groups.md`, `spawning-and-lifecycle.md`, `dashboard.md`,
  `federation.md`.

## Rules for the code

- Commands use Cobra through Boa (`boa.CmdT[...]`) with
  `common.DefaultParamEnricher()`.
- State lives in SQLite, `~/.tclaude/data/db.sqlite`. Agents may reach
  `~/.tclaude/api/` (the daemon's socket), never `~/.tclaude/data/`.
- Ask the harness what it can do (`Supports*`, `Can*`), not which one it is, and
  degrade gracefully.
- Text sent into a pane with tmux `send-keys` is an injection sink: lifecycle
  commands are compile-time constants, and text from users passes the existing
  charset and length gates.
- A folder that somebody chooses goes through `chosenFolder`, a repository through
  `repogit.Find`: CodeQL knows them (`.github/codeql/extensions`).
- Check an id or a file name with a regexp or `filepath.IsLocal`, or open it
  through `os.Root`: CodeQL doesn't see a check written by hand.
- Platform code uses build tags (`_linux.go`, `_darwin.go`, `_unix.go`).

## Tests

- Test what a user sees: CLI and API results, listings, dashboard snapshots.
- Flow tests go through the daemon's HTTP mux; only outer programs are swapped.
  They are in `pkg/claude/agentd/*_flow_test.go` and `pkg/claude/daemon/flowtest/`.
  See "Writing flow tests" in `CONTRIBUTING.md`.
- Never rely on a fixed sleep: poll until it holds, up to a limit. A wider margin
  is no fix for a flaky test.
- For paths use `testutil.CanonicalTempDir(t)`; a raw `t.TempDir()` can contain
  links on macOS.
- `docs/e2e-manual-verification.md` is run only when the operator asks.

## Dashboard

- Look at your change in the sandbox (`scripts/sandbox/ui.sh up`) with Playwright
  before you open the PR, and say so there.
- For a question of taste, send the operator pictures as you build, with your
  recommendation (`tclaude agent notify-human -a out.png "…"`, or through your
  lead), and go on with that. Wait for an answer only when they ask you to; they
  correct it on the way or later. A small HTML mock is often enough to begin
  with: see "Mock a question of taste" in `CONTRIBUTING.md`.
- Images in the README and `docs/` come from `scripts/docs/screenshots.sh`.

## Git and PRs

- Work on a feature branch. Force-pushing it is fine; never force-push `main`.
- Stage specific paths, never `git add -A`.
- No session links in commits, PRs or comments: no `Claude-Session:` trailer, no
  `https://claude.ai/code/...`. A plain `Co-Authored-By` is fine.
- A PR starts with **Background / Purpose**: why it exists, and what the operator
  has decided. Then what changed, and how it was tested.
- Every PR gets a cold review, by a fresh agent that had no part in the work
  (`tclaude agent spawn`; if you may not, a subagent of your harness). Give it
  the diff and Background / Purpose, not how you got there. Fix what's valid,
  and write in the PR who reviewed, how, and what you skipped. For small routine
  PRs an actual CodeRabbit review is enough.
- The maintainers (GiGurra, mikaelstaldal, Taure) may merge their own PRs after a
  cold review. PRs from anybody else are read by a maintainer too, and one of them
  merges. An agent's PR counts as that of the maintainer it works for; how they
  handle the merge is up to them.
- GiGurra and mikaelstaldal know the core that everything builds on: the database,
  permissions, the sandbox, starting and stopping agents, messages between them.
  Anybody else talks with one of them before changing or removing something there.
  New features, integrations and harnesses don't need that.

## Plans

Plans and roadmaps live in the external tracker, not here, and no private links
or credentials either. The one exception is `docs/v2-plan-and-ideas/`: early
drafts, no guidance for regular work.
