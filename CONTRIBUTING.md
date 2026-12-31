# Contributing

## Quick start

```bash
git clone https://github.com/tofutools/tclaude
cd tclaude
go install . ./cmd/...
```

The repo builds three binaries: the `tclaude` CLI at the module root, and
under `cmd/` the standalone `tclaude-agentd` daemon and the `tclaude-hub`
federation relay (see `docs/federation.md`). A bare `go install .` builds
only the root package, so name both patterns — `./cmd/...` matches the
daemon and the hub. Do not widen it to `go install ./...`: that would also drop the
non-production tools under `scripts/` into your `GOBIN`.

The daemon is built into the CLI as `tclaude agentd serve`, so the second
binary matters mainly when you are working on it or running a daemon-only host.
Installing the pair keeps them from drifting apart across rebuilds.

## Running tests

```bash
go build ./...
go test ./...
golangci-lint run ./... ./pkg/testdata/*/
```

Platform sandbox assumptions are separate hardware-backed hard gates; the
contract lives in `pkg/claude/sandboxassumptions`. On a compatible Linux
host:

```bash
TCLAUDE_SANDBOX_ASSUMPTIONS=1 \
  go test ./pkg/claude/sandboxassumptions \
    -run '^TestBubblewrapAssumptions$' -count=1 -v -timeout=180s
```

### What PR CI actually runs

`go test ./...` locally runs everything. PR CI does not: each shard is graded
against the pull request's base commit by `scripts/ci/affected`, which walks
the real import graph — including test-only imports — and runs only the
packages a change can reach. The step log always names the verdict and why it
was reached.

The selector is deliberately conservative. A changed file it cannot attribute
to a Go package — `go.mod`, a workflow, a shell script — falls back to running
the whole shard, as does a change to the selector itself or setting
`TCLAUDE_CI_FULL_TESTS=1`. Documentation (`docs/`, `mkdocs.yml`, root-level
Markdown) is the exception: it feeds no build, so a changed doc selects only
the packages whose tests declare reading it with a `//ci:reads docs/x.md`
comment line (or a `docs/dir/` prefix) — in a Go test file or a `.test.mjs`
suite, which counts for the Go package that runs it — and nothing at all
otherwise. A PR
that changes only docs skips the Go jobs entirely. Release and
manual-release always run every Linux shard in full, so the merge commit is measured
without selection before anything ships.

Before any of that, the `Changes` job decides which whole jobs run at all
(`scripts/ci/classify-changes.py`, unit-tested by `test_classify_changes.py`),
so a job the change cannot need never claims a runner:

- **docs**: only docs changed — only the job with the mkdocs and Learn-commands checks runs.
- **ui**: only dashboard/jstest assets, agentd's `dashboard_*_test.go` and
  docs changed — the Linux agentd, flowtest, rest and both jstest shards run (plus lint when
  a Go test changed); every smoke is skipped.
- **code**: everything else runs every test shard. Sandbox, proxy, session
  and harness-launch code also runs the filtered-proxy and proxy-posture
  smokes. The Copilot, Gemini and pi smokes, steps of one job, each run when
  `scripts/ci/affected` says the change reaches their fixture package. Lint also type-checks, in a
  parallel job, every package and its tests as `GOOS=darwin`
  (`scripts/ci/darwin-vet.sh`), so a darwin compile break fails on Linux.
- **full**: `.github/`, `scripts/ci/`, `scripts/test.sh`, `go.mod`, `go.sum`,
  `mise.toml`, an unknown path or an empty diff — everything runs.

PR CI runs on Linux only unless the PR opts into macOS; see [macOS CI](#macos-ci). `CI complete` checks every
job against that verdict, and release.yml runs every job on every merge to main, but for the
macOS tests, which run [when they are due](#macos-ci).

### CodeQL

GitHub's security scan runs by its default setup, beside our CI: on every pull request to `main` whose branch is in this
repository, and on `main`. `CI complete` waits for its result and is red when a pull request brings in a report that
`main` doesn't have, of any level. The job's log names rule, file and line. Then:

- fix it, or write the check so that CodeQL sees it (see "Architecture guardrails" in `CLAUDE.md`), or
- if it is a false alarm or meant to be so, somebody with write access dismisses it on GitHub, with the reason. After
  that, run `CI complete` again; nothing else has to run.

A pull request that changes nothing CodeQL reads, only Markdown for example, doesn't wait for it. One that was opened
for another branch than `main` and is then moved to `main` needs a new push, so that it is scanned and checked.

**Pull requests from a fork** aren't scanned by the default setup, also not after somebody here pushed to their branch.
So they aren't merged themselves, unless there is nothing to scan: `CI complete` is red, and its log has the commands
that copy the commits to a branch here, with a pull request of its own. Read all of it before you push it: a branch here
runs with more rights than one in a fork. Close the original with a thank-you and a link.

In a pull request CodeQL reports only what has to do with a changed line. When a change makes an unchanged line
dangerous, only the scan of `main` finds that, so look at the open reports there after a release.

### macOS CI

macOS on PRs is opt-in by design, not a gap to close. GitHub's hosted macOS
capacity is too small for this repository, and there is one self-hosted
runner. Darwin coverage relies on the macOS jobs that run on main.

**A run of the macOS tests costs the Mac's SSD tens of GB of writes** (measured in
December 2026: `agentd` about 28 GB, `rest-all` about 13 GB, the build about 9 GB), and that disk
is to last for years. So they run as seldom as they can: on main as said below, and
on a PR only when it is about macOS, once, at its final head.

Hosted macOS runners are concurrency-capped, and PR CI and Release share them.
When none is free, a job fails with "The job was not acquired by Runner of type
hosted even after multiple attempts" (in the jobs API: `conclusion: cancelled`,
`runner_id: 0`, no steps), and that failed `CI complete` and Release without
anything having been tested. So:

- **PRs run no macOS jobs unless they opt in** (below). The macOS parts of
  `copilot-lab.yml`, `group-route-feasibility.yml` and `macos-pf-probe.yml`
  run on macOS only when started by hand (`workflow_dispatch`). Lint's
  `GOOS=darwin` vet still catches darwin compile breaks on every PR.
- **On main there are three macOS jobs**, in `release.yml`
  (and `manual-release.yml`, which always runs all three):
  - `macos` runs the darwin goreleaser build, then the Sandbox v2 Seatbelt
    smoke (`.github/actions/seatbelt-smoke`), in every release;
  - `macos-agentd` runs the `agentd` test shard;
  - `macos-rest` runs the `rest-all` shard.

  The two test jobs run at most every 12 hours. Besides that they run when what changed
  since their last green run is about macOS, and after a red run, in each release until they are
  green. `scripts/ci/mac-tests-due.py` has the rules, unit-tested by `test_mac_tests_due.py`; the job
  "macOS tests due?" says in its summary what it decided and why. A release goes out
  without them when they are not due, and not when they failed.

  The two test jobs run on the self-hosted runner (below), one after the
  other: agentd about 3.5 minutes, rest-all about 1.5. The build job runs on
  hosted `macos-latest`, about 6 minutes. macOS skips the
  `jstest` shards, which run browser JS under Node and LinkeDOM and do not vary by OS. A darwin-only
  break can therefore show up as a red Release some hours after the merge, and
  then blocks publishing until it is fixed on main.

  These used to be one job run in sequence, so a merge asked the capped pool
  for a single slot. That job took about 23 minutes and was the critical path
  of every Release, so the operator chose three slots per merge for the
  shorter wall clock. On the self-hosted runner, separate jobs cost only about
  5 seconds of setup each, and a failed one can be rerun alone. To go back to
  one job, move the two shards' test-suite
  steps into `macos` after the build, with `if: ${{ !cancelled() }}`, and
  drop `macos-agentd` and `macos-rest` from the `release` job's `needs` and
  the `homebrew` job's `needs` and `if`.

#### Opting a PR into macOS

A PR gets the macOS jobs (the `agentd` and `rest-all` test shards and the
Sandbox v2 Seatbelt smoke) when either of these holds:

- **Per commit:** the PR's head commit has the trailer `CI-macOS: true` in the
  last paragraph of its message, next to `Co-Authored-By:`. The opt-in lasts
  for that commit only: the next push without the trailer runs Linux only, and
  a trailer on any other commit of the PR counts for nothing. Git only parses
  the last paragraph for trailers, and each `-m` starts a new paragraph, so
  put `CI-macOS: true` in the same `-m` (or heredoc paragraph) as the other
  trailers: `-m "CI-macOS: true" -m "Co-Authored-By: ..."` silently opts
  out. Check with `git log -1 --format='%(trailers:key=CI-macOS)'`. To opt in
  without changing code, push an empty commit:
  `git commit --allow-empty -m "ci: run macOS" -m "CI-macOS: true"`.
- **Per PR:** the PR has the `ci:macos` label (create it once with
  `gh label create ci:macos` if the repository lacks it). Adding a label
  starts no CI run, so after adding it, push, or rerun the PR's CI run in
  full (`gh run rerun <run-id>`, not `--failed`). The `Changes` job reads the
  labels when it runs, so a rerun picks up the change, and removing the label
  works the same way.

`CI complete` then requires the macOS jobs to pass, exactly as it requires the
Linux ones. Each run costs the Mac's SSD tens of GB (above), and a starved macOS job
blocks the PR, so opt in once, on the final head, and not on each push; the label does it on
each push, so prefer the trailer. Do opt in before merging changes that mostly matter on
darwin and that Linux CI cannot exercise: `_darwin.go` / `_unix.go` files or
`//go:build darwin` code, cgo, Seatbelt profiles and the macOS sandbox
launcher, macOS paths (`/var/folders` vs `/private/var/folders`, `~/Library`),
and the `scripts/seatbelt-smoke` driver. Nothing else opts in: it gets darwin
coverage on main. Fork PRs can use the trailer too (a label needs
triage rights), but their macOS jobs run on hosted runners; see below.

#### Running macOS on every PR again

To make macOS the default rather than an opt-in, have the classifier treat
every PR as opted in (`macos=True` in its `main`), or bring back the
platform-file rules that decided per change which PRs needed macOS. Find them
with `git log --oneline -S needs_macos -- scripts/ci/classify-changes.py`; the
newest hit removed them, and its parent has them together with their tests.
The macOS jobs and their gate wiring already exist, so no ci.yml change is
needed. `CI complete` compares each job with the classifier's `expected`
verdict, and its full-run check exempts only `OPT_IN_JOBS`; empty that tuple
(and the matching `opt_in` set in ci.yml, which a test pins to it) if the
Seatbelt smoke becomes unconditional. In the other workflows, remove
`if: github.event_name != 'pull_request'` from `group-route-feasibility.yml`'s
`darwin` job, restore the `pull_request` paths in `macos-pf-probe.yml`, and
make `copilot-lab.yml`'s `platform` list include `macos` for every event. Those
three use the self-hosted Mac, so first give them a `runs-on` that keeps fork
PRs on `macos-latest`, and don't let PRs change that machine.

#### Restoring the full macOS test matrix on main

To run every shard on macOS (`jstest` included) and the darwin build in the
Linux `build` matrix, as an older layout did, find the commit with
`git log --oneline -S 'os: [ubuntu-latest, macos-latest]' -- .github/workflows/release.yml`
(the newest hit) and restore `release.yml`, `manual-release.yml` and
`.github/workflows/reusable-sandbox-v2-seatbelt-smoke.yml` from its parent
(`git show <sha>^:<path>`). That parent has `macos-latest` in the test matrix
`os` list (every shard, `jstest` included) and in the `build` matrix, plus the
Seatbelt smoke as its own reusable workflow. If you do this, put the `release`
job's `needs` and the `homebrew` job's `if` back on those jobs. Also set
`SAVERS` in `scripts/ci/build-cache.py` to the number of release jobs that
save a build cache (the `agentd` and `sandbox` shards on each OS).

#### Self-hosted macOS runners

The self-hosted macOS runner is one Mac mini (`mini`, in the runner group
`tclaude-mac`, which only this repository can use). It runs:

- PR CI's opted-in macOS jobs, when the PR's head branch is in this
  repository. A fork's PR uses hosted `macos-latest`.
- The macOS jobs of three workflows started by hand, which need the operator's
  OK first; see below.
- The three macOS jobs of `release.yml` and `manual-release.yml`: the two test
  jobs, and the release build with its Seatbelt smoke.

It takes one job at a time, so a merge and an opted-in PR wait for each other.
Neither cancels the other: CI and Release are in separate concurrency groups.
Waiting does not count toward a job's `timeout-minutes`, but GitHub fails a job
that has queued for 24 hours. A failure on `mini` that has nothing to do with
the change (job setup, a cache or toolchain error, a timeout) may be the
runner, so rerun the job. If it persists, report it, and switch back to
GitHub's runners. A failure in darwin-specific code is still most likely real.

**Switching back to GitHub's macOS runners**, for example when `mini` is
offline, takes a repository variable and no commit:

```bash
gh variable set MACOS_RUNNER --repo tofutools/tclaude --body macos-latest
gh variable delete MACOS_RUNNER --repo tofutools/tclaude   # back to mini
```

It moves the release jobs and opted-in PR jobs, for every run started
afterwards. A job already
queued for `mini` keeps waiting for it, and holds up later releases, so cancel
that run. If a newer Release run is already queued, that is all: it contains
the same commits, and rerunning the older one would fail on a version tag the
newer one has taken. Otherwise rerun it:

```bash
gh run cancel <run-id> --repo tofutools/tclaude
gh run rerun <run-id> --failed --repo tofutools/tclaude
```

GitHub does not document whether a rerun reads the variable's new value. The
job's labels show which it got
(`gh run view <run-id> --json jobs`, or "Set up job" in its log). If it still
asks for `mini`, cancel it and start a new run on main's head instead:
`gh workflow run release.yml --ref main`.

For a PR, rerun the whole CI run (without `--failed`, which reuses the runner
that the `Changes` job already picked), or push a commit. If the PR opted in
with the `CI-macOS: true` trailer, the new commit needs it too.

**The release build** (`reusable-macos-release-build.yml`: the darwin
binaries, then the Seatbelt smoke) makes what ships, on a machine that is
persistent and shared with PR jobs. It therefore uses nothing earlier jobs left
where that can be avoided:

- It empties the workspace, `.git` included, before checking out.
- `scripts/ci/build-darwin-release.sh` builds in an empty environment with a new
  `HOME`, so no `go env -w`, git config, `GOFLAGS` or `GOPROXY` of the machine
  applies. The module and build caches start empty, and Go and goreleaser are
  downloaded and checked against their published checksums, not taken from the
  tool cache.
- It uploads the binaries before the smoke runs, and removes its caches and
  `dist` at the end. The release job downloads only the build jobs' artifacts,
  by ID, because any other job can upload one too.

Still shared: macOS, Xcode and its SDK, the runner with its bundled Node and its
cached actions, the tools the workflow steps find on `PATH` (bash, git,
python3), and the account itself, so a process an earlier job left running, or a
change it made to the runner, could still reach a build. The smoke also uses the
tool cache's Go and Node, after the upload. Code from this repository's own
branches is trusted that far; that is one more reason a fork's code must never
run on `mini`.

The binaries target macOS 26 (`MACOSX_DEPLOYMENT_TARGET`), and a step fails the
job if one needs a newer version; left unset, the target follows the build
machine.

**Don't start these on `mini` without the operator's OK, each time.** They run
only by hand and use the same runner, but they change the machine:

- `copilot-lab.yml` installs the Copilot CLI globally and runs it.
- `group-route-feasibility.yml` installs tmux with Homebrew.
- `macos-pf-probe.yml` turns on the firewall, adds rules and creates a group,
  with sudo.

`MACOS_RUNNER=macos-latest` moves them to GitHub's runners as well.

- **Routing.** The `Changes` job passes `--self-hosted-macos` to the
  classifier only when `github.event.pull_request.head.repo.full_name` equals
  `github.repository`, that is `tofutools/tclaude` (a fork's own CI has no
  such runner), and `MACOS_RUNNER` is unset. The classifier then gives the macOS test entries and the
  Seatbelt smoke (through its `macos_runner` output) the runner's default
  labels, `[self-hosted, macOS, ARM64]`, instead of `macos-latest`.
  `test_classify_changes.py` pins this.
- **Disk.** Every job that builds Go on it starts with
  `.github/actions/self-hosted-runner`, which prints the free space and the
  size of each folder CI fills, and stops the job with one clear line when less
  than 10 GB is free. CI's Go build cache is `_work/_tclaude-go-build-cache`,
  not the account's own, which other projects share. In both, entries not used
  for 24 hours are removed; over 15 GB, CI's own also loses those not used for
  3 hours. In the account's temp folder, `tclaude-*`, `Test*` and `go-build*`
  are removed when nothing in them is younger than 3 days. A program started
  with `go run` longer ago keeps running, but its file goes.
- **Caches.** The runner keeps `~/go/pkg/mod` and that build cache between jobs,
  and those local caches replace setup-go's: both composite actions pass
  `cache: ${{ runner.environment != 'self-hosted' }}`, because restoring the
  module cache over Go's read-only module files fails with "Can't unlink
  already-existing object". Hosted runners still use setup-go's cache. Main's
  build snapshots (`scripts/ci/build-cache.py`) are never used there, and no
  macOS job saves one: saving deletes every `GOCACHE` entry the job did not
  use, and needs an `actions: write` token that `mini` should not get.
- **Security.** This repository is public. A fork's pull request can run
  arbitrary code on any runner it reaches, so never let fork PRs reach
  self-hosted runners. The `CI-macOS: true` trailer is fork-controlled, which
  is why the head repository decides the route. That check stops accidental
  routing only: a fork PR's workflow is read from its own merge commit, so a
  fork can edit `ci.yml` itself. The real safeguard is in the repository
  settings: require approval for all outside contributors' workflow runs
  (Settings › Actions › General), read a fork's changes to `.github/` and
  `scripts/ci/` before approving, and keep the runner in its group
  restricted to this repository. Approving a fork's run can let its code run
  on `mini`, as the account the runner uses, with access to that account's
  files.
- **Ephemeral runners.** Prefer ephemeral runners (`config.sh --ephemeral`,
  one job per machine). The sandbox tests change their environment, and the
  Seatbelt smoke starts real servers, so a persistent runner can carry state
  from one job into the next.
- **Concurrency.** The pool size is how many macOS jobs run at once. With
  macOS back on PRs, each code PR asks for up to three (the agentd and rest-all
  shards plus the Seatbelt smoke), and so does each merge. Jobs queue
  rather than fail on self-hosted runners, but a small pool still makes PRs
  wait, so size it for the PRs you expect at once.

**A pull request may start only so many jobs.** GitHub runs about 20 of ours at a
time, so each further job makes other PRs and the release wait for a runner.
`maxPRJobs` in `pkg/treeguards/ci_jobs_guard_test.go` is the limit, and the test
there fails above it. Instead of a new job, add a step to an existing one or make
a slow test faster; if it has to be a job, join two others or drop one.

A test that reads a file outside its own package directory without importing
that package is invisible to the graph. Keep such reads inside the package, or
reach the file through an import, as `pkg/claude/agentd/jstest` does. When a
test genuinely has to scan the whole module — the structural guards that parse
every production file, for instance — no import graph can predict it, so put a
`//ci:whole-tree` comment in the file. That opts its package out of selection
entirely: every change selects it. `scripts/ci/affected` has a guard test that
fails when a module-root scanner is missing the marker, so this is enforced
rather than remembered. A second guard fails when a test climbs out of its
package and names the docs tree without a `//ci:reads` directive.

Two more things worth knowing. A green PR check means "everything this change
can reach passed", not "the whole suite ran". And running the selector by hand
against your working tree under-reports untracked files, since it grades a
`git diff`; commit first, or pass `-head`.

### A HOME for tests

A test never uses the `~/.tclaude` of the account that runs it: `TclaudeDir()`
panics there in a test binary. Give the test a HOME of its own with
`t.Setenv("HOME", t.TempDir())`, or its whole package with `testhome.Run` in
`TestMain`. A package variable is set before both: use `testhome.AtLoad` there.

### Filesystem paths in tests

A temporary directory's spelling is not its identity. macOS commonly returns
`/var/folders/...` while Git and filesystem canonicalization return
`/private/var/folders/...`. `filepath.Clean` and `filepath.Abs` do not resolve
symlinks.

Use `testutil.CanonicalTempDir(t)` from `pkg/testutil` for fixtures that need a
canonical path: Git identity comparisons, resolved sandbox grants, and
no-follow filesystem operations. The helper retains `t.TempDir` cleanup and
has no application dependencies, so low-level packages can import it too.
Migrate existing fixtures when touching them; ordinary temporary files do not
need a repository-wide rewrite.

To read a file elsewhere in the repository, start from `testutil.ModuleRoot(t)`,
or embed the file when tests of other packages need it. Do not use
`runtime.Caller`: with `-trimpath` it gives a module path that is no file.

When testing a public API that accepts paths, explicitly include a symlinked
input and check the intended contract: preserve the supplied spelling, resolve
it, or reject it. Do not canonicalize those inputs merely to make assertions
pass, and do not weaken production no-follow checks to accommodate a fixture.

Run focused tests through the shared wrapper:

```bash
scripts/test.sh ./pkg/claude/agentd -run '^TestMaterializeAgentDirectories' -count=1
```

It forwards all arguments to `go test` (defaults to `./...`), supplies a fresh
symlinked `TMPDIR`, and removes its scratch directory after the command exits.
Tests and subprocesses therefore see the alias even on Linux. The shared CI
action uses this wrapper for Linux shards; macOS retains its native temp
layout. A fresh `TMPDIR` can invalidate cached test results for tests that read
it. The wrapper does not simulate other macOS behavior or replace macOS CI.

### Deterministic timing in tests

Make correctness conditions causal. Use a channel, barrier, callback, wait
group, or observable state to prove that work reached the relevant point before
allowing it to continue. Do not sleep to “give a goroutine time,” and do not
prove that an action was suppressed by observing nothing for a few
milliseconds. For example, a queued-writer test should wait until the writer is
actually contending on the lock through an explicit hook or channel barrier,
then assert state before releasing it.

Never rely on a single fixed sleep. When a test checks a timeout, a delay or
any other async behaviour, poll until the condition holds, up to a time
limit, and fail with a clear message when the limit is hit: `waitForCondition`
in the jstest suites, `require.Eventually` / `assert.Eventually` (or the local
equivalent) in Go. An empirically tuned sleep or a widened margin is not a
fix. A fixed wait is acceptable only to show that something does *not* happen
within a window, and even then prefer driving a fake or injected clock.
In the jstest suites that clock is `holdClock(t)` and `pass(ms)` (`held-clock.mjs`):
timers of 40 ms and more run only when the test lets the time pass.

Use the narrowest timing mechanism that matches the boundary:

1. Prefer causal handshakes or observable state when ordering is the contract.
2. Use Go's `testing/synctest` when all relevant goroutines, channels, timers,
   tickers, and contexts can live and durably quiesce inside one bubble.
3. Inject a clock, timer, or sleeper when production behavior is genuinely
   time-driven and the system cannot fit in a synctest bubble.
4. At real filesystem, subprocess, tmux, network, or other OS boundaries, poll
   production-observable state with a generous failure deadline and useful
   diagnostics, or add a controlled helper-process handshake.
5. Assert real elapsed time only when wall-clock performance is itself the
   contract.

`testing/synctest` does not virtualize external I/O, and `synctest.Wait` does not
treat mutex contention or syscalls as durable blocking. Use explicit hooks or
channel barriers for mutex/OS-lock contention. Real subprocesses, fsnotify
watcher descriptors, and database or daemon goroutines created outside the
bubble usually need a handshake, injected-time seam, or observable-state
polling instead. Pure debounce or state-machine logic fed by bubbled channels
can still be a good synctest candidate. Do not distort production boundaries
merely to force them into a bubble.

A generous deadline that only prevents a hung test is a liveness guard, not a
correctness assertion, and is acceptable. Keep it well outside normal
operation, make timeout failures diagnostic, and never replace a flake by
broadly increasing sleeps or retrying the whole test. A deadline created inside
a synctest bubble advances in fake time and tests controlled behavior; it is not
a wall-clock hang guard. Rely on the outer `go test -timeout` watchdog for a
stuck bubble. Preserve shared test harnesses and parallelism; deterministic
conversions should keep total suite time flat or make it faster.

## Dashboard frontend

### See your change in the sandbox

Before you open a PR that changes the dashboard, look at the change in a real
browser. `scripts/sandbox/ui.sh` serves the real dashboard and daemon API from
your working tree, over seeded data that fills every page and tab. It runs
under a throwaway HOME with tmux simulated, so it never touches `~/.tclaude`,
your daemon or your tmux. See `scripts/sandbox/README.md` for what the data
covers and what it cannot show (live terminals). For Fleet and federation
work, `--peer` links a live second node through a hub.

```bash
scripts/sandbox/ui.sh up            # build, seed, print the URL (about 5s warm)
scripts/sandbox/ui.sh up --peer     # plus a live federation peer and hub
scripts/sandbox/ui.sh tour          # every route: no errors, no empty pages
scripts/sandbox/ui.sh tour --peer   # the same, plus the live peer's pages
scripts/sandbox/ui.sh smoke [NAME]  # the Playwright smoke tests
scripts/sandbox/ui.sh down          # stop it and delete its data
```

**Drive it with Playwright.** `scripts/sandbox/smoke` pins `@playwright/test`
and uses the system Chrome, so nothing is downloaded. To look at a page,
`playwright-cli` or a short Playwright script against the printed URL is
enough. A check worth keeping goes into `smoke/tests/`. If Playwright is not
available, fall back to headless Chrome:

- `google-chrome --headless=new --virtual-time-budget=10000 --window-size=1440,900
  --screenshot=out.png URL`. The budget lets the dashboard finish booting;
  without it the shot shows the loading curtain.
- The step-wise driver `scripts/e2e/drive`.

**Under an agent sandbox**, point `XDG_CONFIG_HOME`, `XDG_CACHE_HOME` and
`XDG_DATA_HOME` at a writable temp dir before you start Chrome yourself.
Chrome's crashpad aborts when `~/.config` is unwritable. `ui.sh smoke` and
`ui.sh tour` already do this.

**Show it to the operator** with `tclaude agent show :PORT`, which needs
`self.page`. On a host-network agent, the stage shows only a server inside
your own process tree. A plain `ui.sh up` detaches its server, so serve it in
the foreground instead, kept alive by your harness's own background run
(Claude Code's `run_in_background`, for example):

```bash
scripts/sandbox/ui.sh up --foreground --port 7790 > sandbox-out/fg.log 2>&1   # as a background run
tclaude agent show :7790 --name sandbox
```

A bare `&` works only in a shell that stays alive. A tool call's shell exits
when the command returns, and its orphaned jobs leave your process tree.

The operator then sees the seeded dashboard, live, in their own. This works
for the `full` fixture and the other docshots fixtures, but not `page`. To see
it yourself, `tclaude agent page snapshot sandbox` waits for the dashboard to
finish loading before it captures, and `page snapshot sandbox --watch` shows it
go from the loading curtain to painted, tick by tick (see "Marks, snapshots and
DOM reads" in `docs/live-page.md`). Playwright on the URL works too.

**Say so in the PR.** Say what you looked at and how: for example, "checked
the Task board edit form in the sandbox with Playwright; `ui.sh tour`
passes".

**A new page or tab** is toured automatically, since the tour reads the
router's route list. The tour fails until the `full` fixture
(`pkg/claude/agentd/sandbox_serve_test.go`) seeds it, or until the tour's
`ALLOW` list says why it stays empty.

### Mock a question of taste

When it's open which control or layout is right, don't try the alternatives in the
real frontend. Write them side by side in one HTML file, about in the dashboard's
colours, and render it with the host's Chrome:

```bash
google-chrome --headless=new --no-sandbox --screenshot=out.png \
  --window-size=1200,800 --hide-scrollbars file:///path/to/mock.html
```

In an agent's sandbox, first point `XDG_CONFIG_HOME`, `XDG_CACHE_HOME` and
`XDG_DATA_HOME` at a folder that is writable and can go: Chrome aborts when
`~/.config` isn't writable, whatever `--user-data-dir` says.

Send the operator the picture with your recommendation:
`tclaude agent notify-human -a out.png "..."`, or through your lead when you may
not. Between agents, `tclaude agent send <peer> --attach out.png "..."` does the
same. Then go on with your recommendation, and send pictures of the real thing as it
grows. Wait for an answer only when the operator asks you to.

### Docs drift

`.claude/skills/docs-drift` compares what `docs/` says with what the dashboard
shows and files what differs as tickets for review. `scripts/docs/drift.sh` records
each page in `scripts/docs/tour.json` from a seeded throwaway server, and
`scripts/docs/drift-file.sh` files each finding once. Neither touches the docs, the
UI or a running daemon. To run it on a schedule, opt in with the `cron` command in
the skill.

### The website

https://tofutools.github.io/tclaude/ is built from `docs/` with mkdocs. A push to
`main` that touches `docs/` or `mkdocs.yml` publishes it. The theme is our own, in
`docs/theme/`:

- **The home page:** its words are in `home.html`, and the house that follows the story
  is in `home/`. `docs/index.md` is what GitHub and the Steward show instead.
- **The docs:** `docs.html` is their first page, at `/docs/`, `main.html` all others,
  and `docs/` has their styles and scripts. The sections and groups of the menu are in
  `mkdocs.yml`.
- **`house/`** draws the rooms and agents for both.

Write a page as plain Markdown, for GitHub and the Steward too. `hooks.py` makes more of
some of it on the website:

- **Tabs "Click it, Type it, Ask your Steward":** in one `##` section, a quote that begins with
  `**You, to the Steward:**`, a paragraph that begins with `In the dashboard:`, and
  a `<details markdown="1">` whose summary is `With commands`. Two of them are enough.
  For a **Click it** tab, put `In the dashboard:` on its own line, then a blank line,
  a numbered list of steps and the walk-through image immediately after the list.
  The docs build checks each Click it tab for its own walk-through.
- **A walk-through** that the reader clicks and types through: a picture `name.png` for
  which there's a folder `docs/assets/walks/name`. A numbered list right before the
  picture goes into a fold, as it says the same. GitHub shows the list and the picture.
- **A scene in the house:** a picture `name.svg` for which `docs/theme/docs/scenes.js`
  has a scene called `name`.

Long lists belong on a reference page, and a guide stays short: details that few readers
need go into a fold (`<details markdown="1">`). The search finds them there too.

To look at a change: `mkdocs serve`, with `pip install mkdocs-material` in a virtual
environment.

### Documentation screenshots

Every dashboard image in `docs/assets/` comes from one command:

```bash
scripts/docs/screenshots.sh                  # capture and install changed images
scripts/docs/screenshots.sh --dry-run        # capture and report only
scripts/docs/screenshots.sh --only 'learn-'  # capture matching shots
```

A shot with a `walk` is recorded as a walk-through: a picture of each screen, with the
place to click or write in. Each frame has what the reader is told (`say`) and what they
do it to (`at`, with `value` if they write, or `to` if they drag it there). Then the
command does the same and goes on. With `"dialog": true` the reader sees the whole dialog
around `at`: set it where one should read before the click.

The manifest `scripts/docs/shots.json` lists each shot's name, fixture, page,
tab, target and setup steps, and, where needed, `clip` (a CSS selector: only that
element is in the image) or `phone` (the phone's layout). To add an image, add a shot; to add data, extend
the seeds in `pkg/claude/agentd/docshots_test.go`. `TestDocShotsManifest` fails
in CI if a docs image is missing from the manifest. Terminal images
(`term-*.png`) are drawn by hand.

- Data is invented. The server runs from the flow-test harness under an isolated
  `HOME`, and a shot fails if the page shows the host's user, hostname or home.
- Time is frozen. A build overlay stops the server's wall clock at the manifest's
  `frozenTime` and gives agents a fixed id sequence, and the browser clock stops
  at the same instant. No shipped code changes.
- A missing page, tab or element fails the run, and nothing is installed.
- An image is replaced only when over 0.05% of its pixels changed, so rendering
  noise causes no diff. Review `docshots-out/contact-sheet.png` before committing.
- It needs Chrome or Chromium, plus the Noto Sans, DejaVu Sans Mono and Noto Color
  Emoji fonts. The first run takes a few minutes because the overlay rebuilds
  everything above package `time`.

### Vendored dependencies

The dashboard uses browser-native ES modules. Preact islands use HTM for
component templates, so editing or running the dashboard requires no Node
install, compiler, or frontend build step: the normal `go install` workflow
embeds everything it needs. Runtime modules are pinned and committed under
`pkg/claude/agentd/dashboard/third_party/preact/`; the dashboard never loads them
from a CDN.

Dependency upgrades are deliberately rare and reviewed as vendored-code
changes. Update the exact versions, hashes, source maps, and license metadata
in that directory's `README.md` together, then run the ordinary Go test suite.

### Standard controls

Buttons, selects, text fields, checkboxes and menus use the `ui-*` classes in
`pkg/claude/agentd/dashboard/ui.css`: `ui-btn` plus at most one of
`ui-btn-primary` (the main action), `-success` (approve, run, start),
`-danger`, `-ghost` or `-link`, with `ui-sm` for row and toolbar sizes;
`ui-input`, `ui-select`, `ui-textarea`; `ui-check` and `ui-switch`; and
`ui-menu` with `ui-menu-item`, `ui-menu-sep` and `ui-menu-heading`. State goes in
attributes (`disabled`, `aria-pressed`, `aria-busy`, `aria-invalid`), and
colours are `--ui-*` variables that the wizard and slop skins override, so a
new control needs no CSS of its own.

Preact code uses the components in `dashboard/js/ui-components.js` rather than
the raw classes: `Button` (`variant`, `size="sm"`, `icon`, `busy`, `pressed`),
`Select`, `Input`, `Textarea`, `Check`, `Switch`, `Seg`, and `Menu` with
`MenuItem`, `MenuSep` and `MenuHeading`. They pass other props through, take
extra classes as `class`, and hand their element to `domRef`, because a Preact 10
function component cannot take `ref`. `Button` defaults to `type="button"`. The
classes stay for innerHTML and `createElement` code, where `uiButtonClass()`
builds a button's class list.

An optional setting, one that is either left unset (inherit a profile, the
group or the harness default) or set, uses `OptionalSelect`. With no
`options` it is inherit / on / off on the values `''` / `'1'` / `'0'`
(`triValue` and `readTri` in `management-model.js` convert those to and from a
nullable boolean). `unset`, `on` and `off` relabel it, `options` makes it
inherit / value, and `unsetValue` keeps a wire value such as `'inherit'`.
`onChange` gets the value, not the event. `jstest/ui-optional-select.test.mjs`
fails when a file hand-writes those options again.

`jstest/ui-controls.test.mjs` fails when a file gains a `<button>` or `<select>`
without a `ui-*` class. Mark a deliberate one-off, such as an overlay window
control, with `data-ui-exempt`. Older markup is held by a per-file baseline;
after moving an area onto the standard classes, lower it with
`UPDATE_UI_CONTROLS_BASELINE=1 node --test jstest/ui-controls.test.mjs`.

### Foldable sections

Keep controls out of `<summary>`. Interactive content inside a `<summary>` is
invalid: Chrome's Issues panel flags every button, link, input or focusable
chip in one, and a screen reader announces the whole header as a single
button. A closed `<details>` also hides everything but its `<summary>`, so the
controls cannot sit beside it either. A bare `<details>` whose `<summary>` is
only text is fine.

When a foldable section's header carries controls (the group boxes, the
Agents / Resources / Subgroups lines, Triggers), use `Disclosure` from
`dashboard/js/disclosure.js`. It draws a header row with a real fold button
(`aria-expanded`, `aria-controls`) around the title, the controls beside that
button, and the body. The caller owns the open state and persists it in
`onToggle`. `foldOnHead` folds on a click in the header's empty space,
`keepBody` keeps a folded body in the document (hidden), and `headAttrs`
carries a drag handle's `draggable` and data attributes.

### Table columns

For a new dashboard table, the default is bounded auto-width: every column
is as wide as its content, between a minimum and a maximum, and text wraps
past the maximum (no ellipsis on content a reader needs). The columns pack to
the left, and the spare width of a wide screen goes to one trailing column or
a filler, never to a content column such as Name. No table sizes its columns
from another table's. The task list and Resources use it.

This is a default, not a mandate: do not migrate existing tables to it. A
table may deliberately do otherwise, and these are valid choices:

- breaking a name mid-word when the name has no spaces to wrap at;
- a fixed-width or right-aligned value column, such as the costs on the
  Usage tab;
- columns that hide when space is tight.

`ui.css` carries the convention. Give the table `ui-table-auto`, each content
column `<col class="ui-col-fit">`, and the trailing one `ui-col-rest`. Bound a
cell that can grow, such as a name or a title, by wrapping its content in
`.ui-fit` (a block box, whatever the element), and set `--ui-fit-min` / `--ui-fit-max` on it (the task list's
Name: 12em to 30em). Use a fixed track, `<col class="ui-col-track">` with
`--ui-track`, only where tables must line up with each other, such as one list
drawn as two tables (Resources). Check a table at about 1280px and 2000px wide
with short and long content.

### Layers

Every `z-index` is a layer from `ui.css`. From bottom to top:

1. `--z-content`
2. `--z-window`
3. `--z-chrome`
4. `--z-panel`
5. `--z-dialog`
6. `--z-popover`
7. `--z-confirm`
8. `--z-toast`

`--z-system` sits above the scale, for the boot bar, the disconnect screen and
skin effects. To order things within a layer, use `calc()` of the layer plus a
small step, for example an editor that opens over another dialog. A raw 0–9
orders the parts of a single component. `jstest/ui-layers.test.mjs` fails on any
other number.

Anything opened from the panel layer up paints over the overlay windows and
never moves or minimizes them.

### Component tests

Component tests live in `pkg/claude/agentd/jstest/*.test.mjs` and use Node's
built-in `node:test` runner plus `createPreactHarness` from
`jstest/preact-harness.mjs`. The harness loads the real dashboard import map,
exact vendored Preact modules, HTM, Signals, Preact test utilities, and a
committed LinkeDOM runtime. It provides `mount`, `act`, `input`, `fireEvent`,
`getByRole`, `getByLabelText`, and `importDashboardModule` helpers.

Prefer behavioural assertions through accessible roles and labels. Dispatch
real DOM events, use stable keys, and unmount every tested component so effect
cleanup is observable. Run a focused file directly with:

```bash
node --test pkg/claude/agentd/jstest/your-component.test.mjs
```

The ordinary `go test ./...` command also runs every `*.test.mjs` file. CI has
Node installed and fails loudly if Node or a committed test-runtime dependency
is missing. No npm install, browser, CDN, or network access is needed.

### State and DOM ownership

`snapshot-poll.js` owns the dashboard's single 2-second snapshot schedule;
`refresh.js` owns the request/render/publish transaction. Accepted server state
flows through `snapshot-store.js` and bounded feature-state adapters. Feature
components read their state there and route refreshes, retries, and mutations
through explicit action modules. Islands must not import `refresh.js`, start
competing poll timers, or infer application state from DOM nodes.

Every island owns reconciliation of the hosts declared by its loader.
Non-component modules must not independently replace a claimed host or treat
its DOM as durable application state. Narrow adapters are allowed only when the
island explicitly exposes the boundary: delegated actions may read an event
target's `data-*`; transient editors may hide a managed node and insert a
sibling; and the native `SlopMachine` component mounts its reel tree into an
explicit opaque child host that `slop-fx.js` may temporarily replace. Keep those
constraints covered behaviorally and do not widen them. Code outside claimed
hosts may remain imperative where it has a clear owner.

The global Signals boundary is for server-backed snapshot data, connection and
poll metadata, the active tab, and computed feature views. Ephemeral UI state
such as focus, hover, an open disclosure, draft form text, or a local selection
belongs in the owning component. Persisted preferences remain server-backed:
write them through an explicit action and let the authoritative snapshot
confirm the resulting state. Follow the established `*-state.js`,
`*-island.js`, and `*-actions.js` split when a feature has distinct reactive
state, rendering, and mutation responsibilities; do not create layers that
have no separate ownership job.

### Preact island lifecycle

Every production island uses `mountFeatureIsland` from
`dashboard/js/island-lifecycle.js`. Give it a stable feature name, every host
subtree the feature owns, and a loader callback that dynamically imports the
optional Preact feature graph. The callback returns the feature state (when the
authoritative poll needs it) and a mount function. That function receives
`registerCleanup`; after each render, listener, timer, or subscription is
created, register its idempotent cleanup immediately before starting the next
side effect. The lifecycle can then roll back a partial mount in reverse order.
It claims hosts, registers state, requires cleanup, and keeps load failures
inside the primary host. Do not write another feature-local registry or loader
lifecycle.

Host ownership is exclusive. Non-component code may fetch and publish feature
data but must not independently reconcile or replace a claimed host; the
bounded opaque and transient adapters above are explicit exceptions. Island
cleanup must release effects, listeners, timers, subscriptions, and registry
entries; component tests should call cleanup twice to prove it is idempotent.
Every registered cleanup is attempted even if another throws; host ownership is
released only after they all succeed, so a partial unmount cannot overlap a
later mount. Keep feature modules behind the dynamic loader so a missing
optional asset cannot prevent the static dashboard module graph from linking.

Use `AsyncLoadState` only for the shared accessible loading/error/retry notice.
The feature still owns stale-content layout, request generations, paging,
dialogs, focus policy, and mutations. Extract broader controls only when
multiple features demonstrate the same behavioral contract.

Signals hold durable or derived state. Use effects only to synchronize with an
external system, keep server effects in explicit action modules, use stable
domain IDs as component keys, and reserve imperative refs for widgets or focus
operations that cannot be expressed declaratively.

### Maintained imperative boundaries

Some browser integrations deliberately remain outside Preact reconciliation:

- xterm owns the terminal canvas, hidden textarea, addons, WebSocket stream,
  and terminal-specific input listeners below its stable host;
- `process-graph.js` owns its SVG viewport and pointer mechanics while the
  Processes island owns the surrounding lists, dialogs, and selected data;
- `costs-chart.js` owns its imperative DOM bar chart below the Costs component's host;
- `vegas.js`, `slop-audio.js`, `slop-fx.js`, and `wizard-fx.js` own media,
  audio contexts, transient animation nodes, and their one-way event buses.

Treat these as opaque children: components may mount a stable host and publish
inputs, but must not reconcile the integration's descendants. Lifetimes are
explicit: xterm pane close and graph/chart disposal clean up feature instances,
while the Vegas/slop/wizard binders are installed once for the document lifetime
and do not participate in island cleanup. Moving one behind a component requires
an explicit lifecycle adapter and behavioural coverage for cleanup, focus/input,
and reconnect or animation state.

### Imperative boundary markers

Preact is the default owner for operator-facing markup, drafts, validation,
busy/error state, dialogs, lists, and forms. Static dashboard HTML may provide
an empty stable host, but it must not contain a second dialog implementation.
Snapshot polling and reconciliation must not inspect UI draft state or pause
because an editor is open. Cross-feature `data-act` routing snapshots an
immutable plain descriptor before starting an operation; DOM attributes are
not request or application state.

Imperative code remains only at the following explicit boundaries. A module
that directly creates or injects DOM carries a
`dashboard-imperative-boundary` marker naming a category; the architecture test
discovers markers rather than maintaining a filename allowlist. It accepts eight:
`browser-io`, `config-adapter`, `cost-chart`, `media-effects`, `platform-layout`,
`preact-compat`, `process-graph` and `text-editor`. The xterm core and drag and drop rows below
are surfaces with the same contract, not markers.

| Marker / surface | Ownership | Lifetime and disposal | Behavioral test expectation |
|---|---|---|---|
| xterm terminal core | Preact owns terminal tabs, shells, and stable hosts; xterm owns only the opaque descendants handed to `terminals-core.js`. `terminal-diagnostics.js` (marked `platform-layout`) owns the Diagnostics readout it appends to that same host while the device has it on. `terminal-images.js` (same marker) owns the canvas it lays over xterm's screen once a picture arrives. | Terminal close/unmount disposes the terminal, addons, socket, resize observer, and listeners, and stops the readout (its panel, interval, animation frame and observer) and the pictures (canvas, bitmaps and animation frame). Reconciliation may retain or retire a host but never rebuild xterm children. | Mount/close/pop-out and roster reconciliation tests must prove opaque-node identity and teardown. Diagnostics tests cover the readout's numbers; image tests cover the output filter, placement and disposal. |
| `process-graph` | Preact owns editor/dialog state; `process-graph.js` and `process-graph-adapter.js` exclusively own their SVG/canvas-like host. The connector-drop `process-node-chooser.js` owns its anchored combobox/listbox subtree. | The adapter removes pointer/key listeners, connection bands, and graph instances on keyed replacement/unmount. Closing or disposing the chooser removes its document listener and subtree; cancellation restores focus, while unmount disposal leaves focus to the next owner. | Graph interaction tests cover selection, drag/connect, rerender identity, and disposal; chooser tests cover selection, cancellation, focus, click-away, and idempotent disposal. |
| `text-editor` | Preact owns the draft, the list of names, the buttons and an empty host in `chat-tab-textarea.js`; CodeMirror owns everything below that host. `chat-tab-editor.js` makes the small widgets that CodeMirror places in the text: a code block's top with its language field, its foot, bullets and checkboxes. The document is the draft's text and nothing else. | Mounted once per field, when the library is loaded; the effect that mounts it destroys the view, and callbacks that are still on their way do nothing after that. A draft that changes from outside is put in with `set`, never by touching the nodes. | `chat-tab-lines` tests cover what keys do to the text; the chat's browser tests cover drawing, sending, changing a post, undo, and drafts across channels. |
| `cost-chart` | Preact owns filters, data derivation, and the chart host; `costs-chart.js` owns the chart's drawing nodes only. | Each effect clears/replaces the chart host and returns cleanup before the next draw or unmount. | Costs tests cover filtered redraw, empty/error states, and chart cleanup without asserting incidental node layout. |
| drag and drop | Preact emits live keyed producers and semantic `data-*` descriptors; `dnd.js`, `group-reorder.js`, `dock-dnd.js`, and `dock-save-dnd.js` adapt native `DataTransfer` events. | Every binder is idempotent, returns cleanup, resets gesture state on `dragend`/unmount, and rejects detached producers. | DnD tests cover copy/move/delete intent, cancellation, cleanup, and live-source guards. |
| `media-effects` | The Vegas audio player and slop/wizard cosmetic modules are boot-time, page-lifetime effects that own media elements, particles, and the explicitly opaque reel host. `drop-landing.js` owns the fixed `#drop-landing-layer` and the blip / in-transit overlays it draws over a drop's landing place. They do not own operational state. | Their delegated document listeners intentionally live until navigation and are not `pageCleanups`. Within that page lifetime, transient nodes self-remove, Vegas stops audio and polling timers when inactive, and identity tokens prevent stale timers from overwriting a newer Preact host. | Reduced-motion, stale-timer, inactive-audio, and opaque reel hand-back tests are required. |
| `platform-layout` | Scoped browser effects own focus traps, resize, horizontal scroll, navigation history, overlay stacking, and stable shell/dock re-homing. The dashboard profile controls are Preact-owned inside named stable hosts; the hosts move between the toolbar and dock while each chip can turn into an inline picker. `island-lifecycle.js` owns only its claimed host's load-failure alert. `peer-view-limits.js` owns one generated `<style>` in the head that greys the controls a peer view refuses. `process-editor-place.js` owns the process editor's mount, which it re-homes between the Processes tab's slot and an overlay tab's slot with the live editor in it, and the open-failure alert in that mount. `layout-boot.js` owns the viewport meta and the phone stylesheet links (`phone.css`, then one `phone-<view>.css` per view) it adds to the head in phone mode, before the first paint. | Effects attach to refs/stable shell nodes and return cleanup. Focus returns to the remounted chip after keyboard cancellation. Island failure rendering replaces only the claimed host; successful cleanup releases host ownership. The peer-view style is recomputed with the snapshot and removed by the limits' disposer. The process editor's mount is destroyed with its editor when its last place lets it go: the docked tab's unmount, or its overlay tab closing for good. The layout nodes live for the page: the layout never changes within a load, and switching it reloads the page. | Binder lifecycle, inline-picker focus, overlay stack, dock identity, refresh-generation, and island rollback/ownership tests cover these contracts; peer-view limit tests cover the generated rule and its removal. Process editor placement tests cover the hand-over, re-adoption without reopening, and teardown on close. Layout boot tests cover desktop mode adding nothing, phone mode's nodes, and the override's precedence and persistence. |
| `browser-io` | Operation modules may create a short-lived download anchor, clipboard textarea fallback, or standalone Preact host solely to invoke a browser API. `chat-tab-one-line.js` makes a canvas to measure the text of a plain field with, and never attaches it. `xterm-loader.js` owns the non-visual script node used to fetch the classic xterm runtime on first valid terminal intent. | Temporary operation nodes and object URLs are removed/revoked in the same operation; no draft or request state is stored on them. The xterm script and installed global intentionally live for the page lifetime, while an in-flight promise deduplicates concurrent opens and a failed load is retryable. An auth-aware HEAD preflight preserves the dashboard's expired-session redirect before script injection. | Payload/download/clipboard tests assert the invoked browser contract and cleanup. `chat-tab-one-line` tests cover when a field is one line. The xterm loader test proves imports cause no fetch, auth failure causes no injection, concurrent requests append one script, and a ready runtime is reused; facade tests prove canceled/invalid requests do not prepare it. |
| `config-adapter` | `config-form-adapter.js` is a bounded adapter for server-described native controls embedded in Preact-owned config surfaces. | Activation is generation-guarded; option/list replacement is scoped to the supplied control, and the Config island owns activation cleanup. | Config activation and retry tests must prove stale loads cannot publish into a replacement control. |
| `preact-compat` | Preact remains the visual owner. This marker covers trusted legacy readback HTML and standalone process-dialog wrappers used outside the main editor tree, not permission to build new imperative UI. | Injected markup is escaped/trusted at its model boundary; standalone hosts unmount Preact and remove themselves on completion. | Readback escaping and standalone-dialog close/disposal tests are required. New uses need explicit review and documentation here. |

One surface sits just inside that allowance and is worth naming, because it
reads at a glance like an exception: `menu-filter.js`, the type-to-filter core
behind the ⚙ cog menus, decides which items a query keeps by **reading the
rendered menu** rather than from data. It is not new imperative UI — it creates
no nodes, and Preact still owns the box, the query and every item — but it does
mark items on a Preact-rendered subtree. Two properties keep that safe. Its
four `data-menu-*` attributes are declared by no vnode, so Preact never diffs
them and a snapshot publish cannot fight them; and `ActionMenu` re-applies the
filter after every render, so items that appear or disappear with the snapshot
are re-evaluated. Reading the DOM is also the only complete option here: several
items (`NotifyMenuItem`, `RemoteMenuItem`, `RestartMenuItem`,
`SandboxRestartMenuItem`) compute their own label inside the component from live
member state, so no call site knows what they say — and matching the rendered
text means the filter cannot drift from the labels the operator can see.

The guard intentionally allows ordinary ref-based effects (`focus`, measure,
scroll, browser APIs) and rejects undocumented DOM ownership. If a new surface
needs imperative ownership, first prove that Preact cannot own the ordinary UI,
add a documented category/lifecycle/test contract, and then add the source
marker. Do not solve a guard failure with a compatibility re-export, static
dialog markup, or a blanket filename exception.

### Lists that span fleet nodes

A fleet view that pages one list across several nodes (the fused Messages
folders and the fused audit's "all nodes" view are the references) queries each node on demand and never copies a
peer's rows into this node's database, so revoking a peer cuts its rows off
at once. The parts:

- **Server:** the node's list endpoint is bounded and paged in SQL and accepts
  a keyset cursor, `before=<id>`: the page of rows older than that id in the
  node's own newest-first order. It reports `total` (the filtered count),
  `has_more`, and `cursor_paging: true`, so a client can tell it from an older
  build that ignores the parameter. See `mailboxWindow` in
  `pkg/claude/agentd/dashboard_mailbox.go` and `handleDashboardAudit`.
- **Client:** `dashboard/js/fleet-pager.js` turns per-node pages into one
  merged page. A page is a cursor vector (one cursor per node). Page p reads
  one page from each node below its cursor, merges the streams by taking the
  newest head each time, and keeps the first page's worth. The last row taken
  from each node becomes that node's cursor for page p+1. No row is skipped
  or shown twice, a page reads at most nodes × page size rows, and polling
  re-reads the same vector. Counts are the nodes' summed totals.
- **Navigation:** Prev uses the vector kept for the earlier page. There is no
  random access, so a deeper page (Last, or a page restored from the URL) is
  reached by walking forward one read per page (`walkTarget`). Fold each
  merged page into the walk with `recordVector`: it rewrites the next vector
  when the page's boundary moves (new rows on page 1, deletions), and restarts
  the walk when the set of unreachable nodes changes, because a node that was
  down has no cursor in the vectors recorded meanwhile.
- **Mixed versions:** a node without `cursor_paging` is read newest-first to
  the depth the page needs and cut at the cursor client-side
  (`legacyStream`), which stays exact down to the server's largest page.

- **Engine:** `createMergedList` in `fleet-pager.js` does all of the above
  for a list read imperatively (the fused audit view uses it). Give it
  `readPage(node, { before, depth }, ctx)` for one node's page and a refusal
  wording, and it walks, merges, and applies the fleet's liveness rules:
  - A node reported offline is not asked, and it shows as offline, not as
    an error.
  - A node that checks in as online is asked on every refresh. It is only
    given up on when its read fails (a peer read times out after 15s), and
    the message says so.
  - A slow node does not hold up a newly opened page: after
    `SLOW_NODE_MS` the page shows the nodes that answered and names the
    ones still awaited. A refresh keeps the page on screen whole.
  - A walk steps past nodes that just failed, so a silent node costs one
    wait rather than one per page.
- **Pager:** render the footer with `Pager` from `pager.js` (the `pages`
  layout); `stepping` names the page a forward walk is heading for.

Reuse these for any other merged list rather than reading every node down
to the page shown.

## Writing flow tests

Flow tests, in `pkg/claude/agentd/*_flow_test.go` and in packages of their
own under `pkg/claude/daemon/flowtest/` (`chat`, `processes`, `taskboard`), are regular Go tests
— they run under bare `go test ./...`. Boundaries (`tmux`, the
`tclaude session new` subprocess) are mocked by assigning fake
implementations to package-wide interface vars (`clcommon.Default`,
`agentd.Spawn`) at test setup, with `t.Cleanup` restoring the
production singletons. No toolchain dependency, no build tag, no
wrapper script.

A part of the daemon whose flow tests have a package under `flowtest/` gets
its new ones there; the others are still in `pkg/claude/agentd` (e.g.
`spawn_flow_test.go`). In a package of its own, a test after a change takes
less than half as long: Go compiles `agentd` once, not a second time
together with its inner tests. For that, all files in such a package are
tests in the outer package (`package chat_test`), and one of them has
`func TestMain(m *testing.M) { flowtest.Main(m) }`, which keeps the tests
away from the real `HOME` and tmux server. Run them with
`scripts/test.sh ./pkg/claude/daemon/flowtest/chat -run '^TestChat_…'`.

What several groups of flow tests need is in the package `flowtest`
(`pkg/testdata/flowtest`). A test-only
name of `agentd` that they need goes into a `testonly_*.go` file there, and
first see whether the test can go the public way instead. Every function in
those files begins with `onlyInTests()`. What gets around a check belongs in
`testonly_checks.go`, what moves a limit in `testonly_limits.go`. No other code may use these names or import `flowtest`;
`TestTestOnlyNames` guards that.

Helpers that tests of several packages share are ordinary Go files, not
`_test.go`, and GitHub's code scan would take their made-up requests for real
ones. So they are in `pkg/testdata/`: Go, and the scan with it, leaves out
folders called `testdata`, unless something imports them. Only tests may;
`pkg/treeguards` and `TestTestOnlyNames` guard that. `./...` leaves the helpers
out too, so what is to read them names them: CI's lint, the macOS vet, and the
selection of tests (`scripts/ci/affected`). Tests of a helper are outside, as
those in `pkg/testharness`, so that `go test ./...` runs them.

Flow tests use the
[`pkg/testdata/testharness`](pkg/testdata/testharness) DSL. A scenario reads as
Given / When / Then:

```go
package chat_test

func TestSpawn_RenamesAndResumes(t *testing.T) {
    f := flowtest.NewFlow(t)

    f.HaveGroup("alpha")

    spawn := f.AsHuman().Spawn("alpha", "worker")

    f.AssertSentContains(spawn.TmuxTarget(), "/rename worker", 5*time.Second)
    f.AssertGroupMember("alpha", spawn.ConvID, "worker", 5*time.Second)

    f.MarkOffline(spawn.TmuxSession)
    resume := f.AsHuman().Resume(spawn.ConvID)
    f.AssertResumeSpawned(resume)
}
```

`flowtest.NewFlow(t)` (`newFlow(t)` in `pkg/claude/agentd`) swaps `clcommon.Default` (Tmux interface) and `agentd.Spawn`
(Spawner interface) for simulator-backed fakes. Scenarios that need
to override further can shadow with another assignment after
`NewFlow` returns; the original cleanup still runs and restores the
production singletons.

Two more boundaries are swapped only where a test needs them:

- `agentd.runPluginShell` runs a plugin's shell commands.
- `session.SetCodexEffectiveConfigProbeForTest` stands in for the `codex app-server` that tells
  which provider a filtered Codex launch uses. `agentd`'s `TestMain` sets a default for all its
  tests; only one that needs a certain provider sets its own.

When adding a new scenario:

1. Pick a verb on `Flow` that captures the action — `Spawn`,
   `Resume`, `Reincarnate`, `Clone`, `Delete` are there. New verbs
   go in `pkg/testdata/testharness/flow.go`.
2. Pin the bug class in the test name + a comment paragraph at the
   top — what coordination this guards, what the regression would
   look like.
3. Keep the body short. If a scenario needs more than ~20 lines of
   imperative setup, the harness probably wants a new `Have*`
   helper.
4. Assert at real surfaces (e.g. `GET /v1/groups/{name}/members`,
   `conv.ListSessions`) — not at the simulator's `.jsonl`. The
   simulator writes the file so the real production read path has
   something realistic to walk; the test verifies the surface.
5. When a new Claude Code or tmux quirk bites in production, encode
   it in the simulator (`cc.OnInput` for behavior,
   `cc.SetCommandDelay` for timing) so the regression fails the
   relevant flow test. Over time the sims accrete the institutional
   knowledge of "things that have surprised us".

### Shrinking production timings

Flow fixtures shrink production waits so a scenario costs milliseconds instead
of seconds. Shrinking two related timings *proportionally* is the trap: it
preserves their ratio and discards their absolute separation, and scheduler
jitter is absolute.

TCL-1028 is the worked example. A soft stop runs two concurrent actors with
nothing ordering them: the bounded re-injection ladder spends its attempts by
~8 s, and the escalation watchdog's deadline is 10 s — 2 s of separation that no
amount of runner load can close. The fixture scaled both down, to 1 ms retries
against a 20 ms deadline. Same ratio, and now a single 20 ms deschedule reorders
them. Two scenarios in `soft_exit_retry_flow_test.go` failed intermittently on
loaded macOS runners — in *opposite* directions, over-running and under-running
the same attempt count — while passing 40/40 on an idle Linux box. The fixture
had not modelled production faster; it had moved the system into a regime where
two actors production never races can be reordered by nothing more than a busy
runner.

So before shrinking a wait, ask which other actor it is separated from, and
whether the shrunken separation is still large next to a scheduler pause (tens
of milliseconds on a loaded CI runner). When it is not, do not go looking for a
bigger margin — order the two actors, per "Deterministic timing in tests" above:
park one on a hook, wait for observable state proving the other reached the
point under test, then release. A margin that needs tuning is the symptom; the
missing order is the bug.

## Code conventions

- Focused single-topic commits. See `git log` for the style:
  `agent: …`, `db: …`, `test: …`, `docs: …`.
- HEREDOC commit messages.
- Co-Authored-By trailer on AI-assisted commits — but **no session /
  remote-access links** (`Claude-Session:` trailers,
  `https://claude.ai/code/...` URLs) in commit messages or PR
  descriptions, even if the coding harness's default instructions ask
  for them.
- Make sure your changes at least build (and pass any focused tests
  you relied on) before pushing, but don't duplicate the full
  test/lint suite locally — push early and let CI run:
  ```bash
  go test ./...
  golangci-lint run ./... ./pkg/testdata/*/
  ```
- Don't add comments that restate what the code does. Add WHY
  comments only when the reason is non-obvious (a hidden
  constraint, a workaround for a specific bug, or behaviour that
  would surprise a reader).
- Don't `git add -A` — some dotfiles in the repo root are mounted
  as char devices in dev sandboxes and break the add. Stage by
  path.

## Layout

High-level:

- `pkg/claude/` — main packages (session, conv, agent, agentd, etc.).
- `pkg/claude/common/` — shared utilities (config, db, tmux,
  notify, etc.).
- `pkg/testdata/testharness/` — flow-test DSL (CCSim + TmuxSim + Given/When/Then);
  its own tests are in `pkg/testharness/`.
- `pkg/testdata/flowtest/` — what the daemon's flow tests share.
- `pkg/common/` — generic utilities (dirs, locking, size parsing).
- `pkg/claude/daemon/` — the thin top of the daemon. It hands `agentd` the page,
  the docs and the chat's skill, so that an edit of them doesn't compile `agentd`
  again.
- `pkg/claude/daemon/core/` — what `agentd`, the chat, the processes and the task
  board share. It decides nothing about rights.
- `pkg/claude/daemon/chat/` — the chat in the daemon. It stands beside `agentd`:
  neither imports the other. What each has from the other is in the two lists of
  `pkg/claude/daemon/chatseam/`, and `pkg/claude/daemon` hands them in. A right is
  checked by `agentd`'s functions, which the chat calls as `need.Rights.…`.
- `pkg/claude/daemon/processes/` — the processes in the daemon: runs, templates and
  the steps that agents take. They stand beside `agentd` in the same way, with
  their lists in `pkg/claude/daemon/processseam/`. The engine that works out what
  a run does next is in `pkg/claude/process/`.
- `pkg/claude/daemon/taskboard/` — a group's task board in the daemon: tasks,
  comments, files, options and questions to the operator. It stands beside
  `agentd` in the same way, with its lists in `pkg/claude/daemon/taskboardseam/`.
- `pkg/claude/agentwire/` — what the CLI (`agent`) and the daemon (`agentd`) share:
  the requests and answers, the client, and how names and ids are found and shown.
  Neither of the two imports the other.

Go compiles a package again after each change in anything it imports, so the
order matters: `TestImports_PackagesUseOnlyWhatIsBelowThem` in `pkg/treeguards`
says who may import `agentd`, the page, the docs and the CLI.

When a change only moves code, prove it with `scripts/surface.py`: it lists the
tests, routes, permissions, settings, schema and commands without file names.
Run it before and after, and put the difference in the PR.

For feature-level architecture, prefer the focused docs under `docs/` and the
package comments near the code. `CLAUDE.md` / `AGENTS.md` is intentionally only
agent startup context, not a complete architecture inventory.
