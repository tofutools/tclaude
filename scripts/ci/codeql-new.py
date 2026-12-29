#!/usr/bin/env python3
"""Fail when a pull request brings in a CodeQL report that main doesn't have.

Usage: codeql-new.py --pr N --commit SHA --from OWNER/REPO

ci.yml's `CI complete` runs it for a pull request to main that changes something
CodeQL reads. The scan itself is GitHub's default setup: it runs beside our CI,
for all its languages, on every pull request to main whose branch is in this
repository. This waits until GitHub has processed a result of each of them for
this commit, and asks which reports are open there. One that is open on main too
doesn't count; nor does one that somebody dismissed on GitHub, as it isn't open.

The default setup never scans a branch in a fork (--from is another repository).
Such a pull request isn't merged itself but copied to a branch here, so this
fails at once and says how.

Every doubt is red: a language without a result, a result with an error, an
answer from GitHub that is none. GH_TOKEN needs `security-events: read`.

In a pull request CodeQL reports only what has to do with a changed line. When a
change makes an unchanged line dangerous, only the scan of main finds that.
"""
import argparse
import json
import os
import subprocess
import sys
import time

# Those of the default setup (Settings -> Advanced Security -> CodeQL analysis).
LANGUAGES = ("actions", "go", "javascript-typescript", "python")
WAIT = 900  # seconds; the slowest language takes 3 minutes, and 10 without a copy of main
EVERY = 10

HELP = """\
What to do:
  - Is it a real problem? Then fix it.
  - Is the value checked already? Write the check so that CodeQL sees it: a regexp,
    filepath.IsLocal or os.Root. See "Architecture guardrails" in CLAUDE.md.
  - Is it a false alarm, or meant to be so? Somebody with write access dismisses it
    at the address above, with the reason. Then run this job again; the scan itself
    needn't run again."""


COPY = """\
This pull request comes from a fork, and GitHub's CodeQL doesn't scan those. So it
isn't merged itself. For somebody who can push here:

  1. Read all of it first: a branch here runs with more rights than one in a fork.
  2. Copy exactly the commit that you read, and open a pull request from it. The
     author's commits stay theirs.

       git fetch origin pull/{pr}/head
       git push origin {commit}:refs/heads/outside-{pr}
       gh pr create -R {repo} --head outside-{pr}

  3. Merge that one when it is green, and close this one with a thank-you and a link."""


class Unclear(Exception):
    """Nobody can say whether there is a new report."""


def gh(path):
    """All pages of a list in GitHub's API."""
    res = subprocess.run(["gh", "api", "--paginate", "--slurp", path], capture_output=True, text=True)
    if res.returncode != 0:
        raise Unclear(f"GitHub didn't answer {path}: {res.stderr.strip()[:400]}")
    try:
        pages = json.loads(res.stdout)
        items = [item for page in pages for item in page]
        if not all(isinstance(item, dict) for item in items):
            raise TypeError
    except (ValueError, TypeError):
        raise Unclear(f"GitHub's answer to {path} is no list") from None
    return items


def category(language):
    return f"/language:{language}"


def wait_for_results(get, repo, ref, commit, languages, sleep=time.sleep, wait=WAIT):
    """Return once GitHub has a processed result per language for the commit."""
    missing = sorted(languages)
    problem = ""
    for waited in range(0, wait + 1, EVERY):
        if waited:
            sleep(EVERY)
        try:
            found = get(f"repos/{repo}/code-scanning/analyses?ref={ref}&per_page=100")
            problem = ""
        except Unclear as err:  # also before the first result of a pull request: 404
            problem = str(err)
            continue
        here = {}
        for a in found:  # the newest first
            if a.get("commit_sha") == commit:
                here.setdefault(a.get("category"), a)
        missing = sorted(lang for lang in languages if category(lang) not in here)
        if not missing:
            broken = {lang: here[category(lang)].get("error") for lang in languages}
            broken = {lang: error for lang, error in broken.items() if error}
            if broken:
                raise Unclear(f"GitHub couldn't use the results: {broken}")
            return
    raise Unclear(problem or f"after {wait} seconds GitHub has no result for {', '.join(missing)} at {commit}")


def patiently(get, sleep, tries=3):
    """get, which asks again when GitHub doesn't answer."""
    def ask(path):
        for left in reversed(range(tries)):
            try:
                return get(path)
            except Unclear:
                if not left:
                    raise
                sleep(EVERY)
    return ask


def new_reports(get, repo, ref):
    """The reports that are open for ref, and not on main."""
    main = {a["number"] for a in get(f"repos/{repo}/code-scanning/alerts?ref=refs/heads/main&state=open&per_page=100")}
    return [a for a in get(f"repos/{repo}/code-scanning/alerts?ref={ref}&state=open&per_page=100")
            if a["number"] not in main]


def escape(text, more=""):
    """Text in a workflow command."""
    for char in "%\r\n" + more:
        text = text.replace(char, f"%{ord(char):02X}")
    return text


def plain(text):
    """Text in the log. The runner finds a command also after spaces, and its old form anywhere in a line."""
    return escape(text).replace("::", ": :").replace("##[", "## [")


def show(alert):
    rule, at = alert["rule"], alert["most_recent_instance"]["location"]
    level = rule.get("security_severity_level") or rule.get("severity") or "no level"
    title = f"CodeQL: {rule['id']} ({level})"
    said = (alert["most_recent_instance"].get("message") or {}).get("text") or ""
    said = "\n".join(dict.fromkeys(said.splitlines()))  # once per way that leads there
    where = f"file={escape(at['path'], ',:')},line={at['start_line']}"
    print(f"::error {where},title={escape(title, ',:')}::{escape(rule['description'] + '. ' + said)}")
    print(f"\n{plain(at['path'])}:{at['start_line']}\n  {plain(title)}: {plain(rule['description'])}")
    for line in said.splitlines():
        print(f"  {plain(line)}")
    print(f"  {alert['html_url']}")


def main(argv, get=gh, sleep=time.sleep):
    parser = argparse.ArgumentParser()
    parser.add_argument("--pr", type=int, required=True)
    parser.add_argument("--commit", required=True, help="the pull request's own head, not the merge commit")
    parser.add_argument("--from", dest="head_repo", required=True, help="the repository that its branch is in")
    args = parser.parse_args(argv)
    repo = os.environ["GITHUB_REPOSITORY"]
    if args.head_repo != repo:
        print("::error title=CodeQL::A pull request from a fork isn't scanned, so it is copied to a branch here; see this job's log")
        print("\n" + COPY.format(pr=args.pr, commit=args.commit, repo=repo))
        return 1
    ref = f"refs/pull/{args.pr}/head"  # where the default setup keeps its results
    try:
        wait_for_results(get, repo, ref, args.commit, LANGUAGES, sleep)
        reports = new_reports(patiently(get, sleep), repo, ref)
        for alert in reports:
            show(alert)
    except (Unclear, ValueError, KeyError, TypeError) as err:
        what = err if isinstance(err, Unclear) else f"an unexpected answer: {err!r}"
        print(f"::error title=CodeQL::{escape(f'It is not known whether there are new reports: {what}')}")
        return 1
    if not reports:
        print(f"CodeQL: no new report ({', '.join(LANGUAGES)}).")
        return 0
    print(f"\n{len(reports)} new CodeQL {'report' if len(reports) == 1 else 'reports'}.\n\n{HELP}")
    return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
