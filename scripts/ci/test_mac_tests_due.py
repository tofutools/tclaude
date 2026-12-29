"""Tests for mac-tests-due.py: when a release runs the two macOS test jobs."""
import datetime
import importlib.util
import os
import pathlib
import re
import subprocess
import sys
import tempfile
import unittest

HERE = pathlib.Path(__file__).resolve().parent
SCRIPT = HERE / "mac-tests-due.py"
RELEASE = HERE.parent.parent / ".github" / "workflows" / "release.yml"

sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("mac_tests_due", SCRIPT)
due = importlib.util.module_from_spec(spec)
spec.loader.exec_module(due)

NOW = datetime.datetime(2026, 1, 2, 12, tzinfo=datetime.timezone.utc)


def ago(hours):
    return (NOW - datetime.timedelta(hours=hours)).isoformat().replace("+00:00", "Z")


def run(hours, *ends, status="completed", conclusion="success", names=due.JOBS):
    """A run that long ago; ends are the two jobs' conclusions, 'unstarted' for no runner."""
    jobs = [{"name": name, "conclusion": "cancelled" if end == "unstarted" else end, "started_at": ago(hours),
             "steps": [] if end in ("unstarted", "skipped") else [{}]} for name, end in zip(names, ends)]
    return {"created_at": ago(hours), "status": status, "conclusion": conclusion, "head_sha": f"sha{hours}",
            "html_url": f"run{hours}", "jobs": [{"name": "Lint", "conclusion": "success", "started_at": ago(hours), "steps": [{}]}, *jobs]}


GREEN = ("success", "success")
SKIPPED = ("skipped", "skipped")


class Decide(unittest.TestCase):
    def decide(self, *runs, changed=()):
        self.asked = []

        def since(sha):
            self.asked.append(sha)
            return list(changed)
        return due.decide(NOW, iter(runs), lambda one: one["jobs"], since)

    def test_not_again_within_twelve_hours(self):
        self.assertFalse(self.decide(run(1, *GREEN))[0])
        self.assertFalse(self.decide(run(1, *SKIPPED), run(2, *SKIPPED), run(11, *GREEN))[0])

    def test_again_after_twelve_hours(self):
        self.assertTrue(self.decide(run(12, *GREEN))[0])
        self.assertTrue(self.decide(run(1, *SKIPPED), run(13, *GREEN))[0])

    def test_a_change_about_macos_since_the_last_green_run(self):
        ran, why = self.decide(run(1, *SKIPPED), run(3, *GREEN), changed=["a_darwin.go", "b_darwin.go"])
        self.assertTrue(ran)
        self.assertIn("a_darwin.go and 1 more", why)
        self.assertEqual(self.asked, ["sha3"], "compared with the green run, not with the skipped one")

    def test_after_a_red_run_whatever_the_time(self):
        for ends in (("failure", "success"), ("success", "failure"), ("cancelled", "success"), ("failure", "unstarted")):
            with self.subTest(ends):
                self.assertTrue(self.decide(run(1, *ends, conclusion="failure"), run(2, *GREEN))[0])

    def test_a_green_run_ends_a_red_one(self):
        self.assertFalse(self.decide(run(1, *GREEN), run(2, "failure", "success", conclusion="failure"))[0])

    def test_a_release_that_failed_elsewhere_still_had_them_green(self):
        self.assertFalse(self.decide(run(1, *GREEN, conclusion="failure"))[0])

    def test_jobs_that_never_got_a_runner_say_nothing(self):
        self.assertFalse(self.decide(run(1, "unstarted", "unstarted", conclusion="cancelled"), run(2, *GREEN))[0])

    def test_a_run_that_was_replaced_or_goes_on_says_nothing(self):
        self.assertFalse(self.decide(run(1, status="queued", conclusion=None), run(1, conclusion="cancelled"), run(2, *GREEN))[0])

    def test_only_the_runs_of_the_last_twelve_hours_are_asked_for(self):
        runs = [run(1, *SKIPPED), run(13, *SKIPPED), run(14, *SKIPPED)]
        asked = []
        due.decide(NOW, iter(runs), lambda one: asked.append(one["head_sha"]) or one["jobs"], lambda sha: [])
        self.assertEqual(asked, ["sha1"])

    def test_other_names_are_a_doubt(self):
        with self.assertRaises(due.Doubt):
            self.decide(run(1, *GREEN, names=("mac one", "mac two")))


class AboutMacOS(unittest.TestCase):
    def test_paths(self):
        for path, want in {
            "pkg/claude/session/focus_darwin.go": True,
            "pkg/claude/session/sandbox_seatbelt_smoke_darwin_test.go": True,
            "pkg/claude/session/sandbox_copilot.go": True,
            "pkg/claude/common/sandboxpolicy/profile.go": True,
            "pkg/claude/common/confine/confine.go": True,
            "scripts/seatbelt-smoke/main.go": True,
            "scripts/ci/build-darwin-release.sh": True,
            "scripts/ci/self-hosted-runner.sh": True,
            ".github/workflows/reusable-macos-release-build.yml": True,
            ".github/workflows/release.yml": False,
            ".github/workflows/ci.yml": False,
            "scripts/ci/mac-tests-due.py": False,
            "scripts/ci/test_mac_tests_due.py": False,
            "pkg/claude/session/sandbox_bwrap_linux.go": False,
            "pkg/claude/session/sandbox_layer_test.go": False,
            "pkg/claude/common/confine/confine_other.go": False,
            "pkg/claude/agentd/dashboard/js/sandbox-view.js": False,
            "pkg/claude/agentd/groups.go": False,
            "docs/macos.md": False,
            "go.mod": False,
        }.items():
            with self.subTest(path):
                self.assertEqual(due.about_macos(path), want)

    def test_build_lines(self):
        for line, want in {
            "darwin": True, "darwin && cgo": True, "linux || darwin": False,
            "!darwin": False, "!linux && !darwin": False, "windows": False,
        }.items():
            with self.subTest(line):
                self.assertEqual(due.about_macos("pkg/a/b.go", lambda path: f"//go:build {line}\n\npackage a\n"), want)


class Script(unittest.TestCase):
    """The whole script in a repository of its own, with a gh that answers or fails."""

    def ask(self, gh, times):
        with tempfile.TemporaryDirectory() as folder:
            root = pathlib.Path(folder)
            (root / "bin").mkdir()
            (root / "bin" / "gh").write_text(f"#!/bin/sh\n{gh}\n")
            (root / "bin" / "gh").chmod(0o755)
            env = {**os.environ, "PATH": f"{root / 'bin'}:{os.environ['PATH']}", "HOME": folder, "GIT_CONFIG_NOSYSTEM": "1",
                   "GITHUB_REPOSITORY": "o/r", "GITHUB_RUN_ID": "7", "GITHUB_STEP_SUMMARY": str(root / "summary")}
            git = ["git", "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"]
            subprocess.run(["git", "init", "-q", folder], check=True, env=env)
            for at in times:
                subprocess.run([*git, "commit", "-q", "--allow-empty", "-m", "c"], cwd=folder, check=True,
                               env={**env, "GIT_COMMITTER_DATE": f"{at} +0000", "GIT_AUTHOR_DATE": f"{at} +0000"})
            got = subprocess.run([sys.executable, str(SCRIPT)], cwd=folder, env=env, capture_output=True, text=True, check=True)
            return got.stdout.strip(), (root / "summary").read_text()

    HALF = 1_767_225_600  # 2026-01-01 00:00 UTC

    def test_a_fault_does_not_run_them_each_time(self):
        for name, gh in {"error": "echo 'HTTP 502' >&2; exit 1", "nonsense": "echo hello", "no runs": "echo '{\"workflow_runs\": []}'"}.items():
            with self.subTest(name):
                out, summary = self.ask(gh, [self.HALF + 60, self.HALF + 120])
                self.assertEqual(out, "due=false")
                self.assertIn("cannot tell", summary)
                self.assertEqual(self.ask(gh, [self.HALF - 60, self.HALF + 60])[0], "due=true")

    def test_a_fault_without_history(self):
        self.assertEqual(self.ask("exit 1", [self.HALF])[0], "due=false")


class Workflow(unittest.TestCase):
    """release.yml does what the script says."""

    def setUp(self):
        self.text = RELEASE.read_text()

    def job(self, name):
        found = re.search(rf"^  {re.escape(name)}:\n((?:    .*\n|\s*\n|  #.*\n)+)", self.text, re.MULTILINE)
        self.assertIsNotNone(found, name)
        return re.sub(r"^\s*#.*\n", "", found.group(1), flags=re.MULTILINE)

    def test_the_two_jobs(self):
        for job, name in zip(("macos-agentd", "macos-rest"), due.JOBS):
            body = self.job(job)
            self.assertIn(f"name: {name}\n", body)
            self.assertIn("needs: [mac-tests-due]", body)
            self.assertIn("needs.mac-tests-due.outputs.due == 'true'", body)

    def test_the_build_is_in_every_release(self):
        self.assertNotIn("mac-tests-due", self.job("macos"))

    def test_publishing_waits_for_everything_and_only_a_skip_as_decided_passes(self):
        body = self.job("release")
        needs = re.findall(r"[\w-]+", re.search(r"needs:\s*\[([^\]]+)\]", body).group(1))
        self.assertIn("mac-tests-due", needs)
        condition = re.search(r"if: >-\n((?:      .*\n)+)", body).group(1)
        for job in needs:
            self.assertIn(f"needs.{job}.result == 'success'", condition, job)
        for job in ("macos-agentd", "macos-rest"):
            self.assertIn(f"(needs.{job}.result == 'success' || (needs.{job}.result == 'skipped' && needs.mac-tests-due.outputs.due == 'false'))", condition)
        self.assertEqual(condition.count("'skipped'"), 2)


if __name__ == "__main__":
    unittest.main()
