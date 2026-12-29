#!/usr/bin/env python3
"""Decide whether a release runs the two macOS test jobs, macos-agentd and macos-rest.

They write tens of GB to the self-hosted Mac's SSD each time, so release.yml runs them
at most every 12 hours, and besides that only:

  - when what changed since their last green run is about macOS (about_macos), or
  - when their last run was red: then in each release, until they are green.

The darwin build with its Seatbelt smoke (the `macos` job) is not decided here: it is in
every release.

Usage: mac-tests-due.py            (in release.yml; reads GITHUB_REPOSITORY, GITHUB_RUN_ID)

Prints `due=true|false` for $GITHUB_OUTPUT and the reason to stderr, and adds it to
$GITHUB_STEP_SUMMARY. It never fails. When it cannot tell (an API error, jobs it does not
find), a fault must not make them run in every release: they run only in the first one of
each half day, by the commits' own times, for which nothing has to be asked.
"""
import datetime
import json
import os
import re
import subprocess
import sys

EVERY = datetime.timedelta(hours=12)
WORKFLOW = "release.yml"
BRANCH = "main"
# As the jobs are named in release.yml; test_mac_tests_due.py compares them.
JOBS = ("macOS (test, agentd)", "macOS (test, rest-all)")

# --- what is about macOS ---

NAMED = re.compile(r"darwin|macos|seatbelt", re.IGNORECASE)
MAC_SCRIPTS = {"scripts/ci/self-hosted-runner.sh"}
# The sandbox's own code. Its other parts (profiles in the dashboard, the smokes'
# fixtures) wait for the next run by time.
SANDBOX = re.compile(r"^pkg/claude/(session/[^/]*sandbox|common/sandboxpolicy/|common/confine/|sandboxassumptions/)")
ELSEWHERE = re.compile(r"_test\.go$|_linux|_other\.go$|bwrap|bubblewrap|netns|landlock")
# Code that is built for macOS alone.
BUILD = re.compile(r"^//go:build (?!.*\blinux\b).*(?<!!)\bdarwin\b", re.MULTILINE)


def about_macos(path, source=lambda path: ""):
    """Is a changed path about macOS? source gives a Go file's text."""
    # Nor is release.yml, which decides about these jobs.
    if path.endswith(".md") or path.startswith("docs/") or path == f".github/workflows/{WORKFLOW}":
        return False
    if NAMED.search(path) or path in MAC_SCRIPTS:
        return True
    if SANDBOX.match(path) and not ELSEWHERE.search(path):
        return True
    return path.endswith(".go") and bool(BUILD.search(source(path)))


# --- the last run ---

class Doubt(Exception):
    """What was asked for is not there."""


def when(text):
    return datetime.datetime.fromisoformat(text.replace("Z", "+00:00"))


def verdict(jobs):
    """How the two jobs ended in one run: ('green'|'red', when they started), or
    (None, None) when they did not run there: skipped, or never given a runner."""
    ran = [job for job in jobs if job["name"] in JOBS and job["conclusion"] != "skipped" and job.get("steps")]
    if any(job["conclusion"] != "success" for job in ran):
        return "red", max(when(job["started_at"]) for job in ran)
    if len(ran) == len(JOBS):
        return "green", max(when(job["started_at"]) for job in ran)
    return None, None


def decide(now, runs, jobs_of, changed):
    """(due, reason). runs are the workflow's earlier runs on main, the newest first;
    jobs_of(run) gives a run's jobs and changed(sha) the paths about macOS since then."""
    seen = known = 0
    for run in runs:
        # A run from before is no answer: the next one is due by time whatever it said.
        if now - when(run["created_at"]) > EVERY:
            break
        if run["status"] != "completed":
            continue
        jobs = jobs_of(run)
        if run["conclusion"] == "success":
            seen += 1
            known += {job["name"] for job in jobs} >= set(JOBS)
        how, started = verdict(jobs)
        if how == "red":
            return True, f"their last run was red ({run['html_url']})"
        if how == "green":
            if now - started >= EVERY:
                break
            paths = changed(run["head_sha"])
            if paths:
                more = f" and {len(paths) - 1} more" if len(paths) > 1 else ""
                return True, f"about macOS, changed since their last green run: {paths[0]}{more}"
            return False, (f"green at {started:%Y-%m-%d %H:%M} UTC ({run['html_url']}), less than "
                           f"{EVERY.seconds // 3600} hours ago, and nothing about macOS has changed since")
    if seen and not known:
        raise Doubt(f"no run has jobs named {' and '.join(JOBS)}")
    return True, f"no green run in the last {EVERY.seconds // 3600} hours"


def first_of_half_day(before, head):
    """Is head the first commit of its half day (UTC)? Both are times in seconds."""
    return int(before) // EVERY.seconds != int(head) // EVERY.seconds


# --- asking ---

def output(*command):
    return subprocess.run(command, capture_output=True, text=True, check=True, timeout=60).stdout


def earlier_runs(repo, own):
    page = 1
    while page <= 3:
        answer = json.loads(output("gh", "api", f"repos/{repo}/actions/workflows/{WORKFLOW}/runs"
                                                f"?branch={BRANCH}&per_page=50&page={page}"))
        # None at all is an answer that cannot be: this run is one of them.
        if page == 1 and not answer["workflow_runs"]:
            raise Doubt("GitHub lists no runs")
        yield from (run for run in answer["workflow_runs"] if str(run["id"]) != own)
        if len(answer["workflow_runs"]) < 50:
            return
        page += 1


def jobs_of(repo):
    return lambda run: json.loads(output("gh", "api", f"repos/{repo}/actions/runs/{run['id']}/jobs?per_page=100"))["jobs"]


def changed_since(sha):
    def source(path):
        # As it is now or, when it was removed, as it was.
        for commit in ("HEAD", sha):
            got = subprocess.run(["git", "show", f"{commit}:{path}"], capture_output=True, timeout=60)
            if got.returncode == 0:
                return got.stdout.decode(errors="replace")
        return ""
    paths = output("git", "diff", "--name-only", "--no-renames", "-z", sha, "HEAD").split("\0")
    return [path for path in paths if path and about_macos(path, source)]


def main():
    try:
        repo = os.environ["GITHUB_REPOSITORY"]
        due, reason = decide(datetime.datetime.now(datetime.timezone.utc),
                             earlier_runs(repo, os.environ.get("GITHUB_RUN_ID", "")), jobs_of(repo), changed_since)
    except Exception as err:  # noqa: BLE001 - whatever it is, it must not run them each time
        said = (getattr(err, "stderr", "") or str(err) or type(err).__name__).strip().split("\n")[0]
        try:
            due = first_of_half_day(*output("git", "log", "-2", "--first-parent", "--reverse", "--format=%ct").split())
        except Exception:  # noqa: BLE001
            due = False
        reason = f"cannot tell when they ran last ({said}), and this is {'the' if due else 'not the'} first release of its half day"
    line = f"The macOS test jobs {'run' if due else 'are skipped'}: {reason}."
    print(line, file=sys.stderr)
    if os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as summary:
            summary.write(f"### macOS tests\n\n{line}\n")
    print(f"due={'true' if due else 'false'}")


if __name__ == "__main__":
    main()
