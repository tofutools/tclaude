import os
from pathlib import Path
import re
import subprocess
import tempfile
import time
import unittest
from unittest import mock

import temp_folder_summary
import trim_go_cache

SCRIPT = Path(__file__).with_name("self-hosted-runner.sh")


class SelfHostedRunnerTests(unittest.TestCase):
    def setUp(self):
        root = tempfile.TemporaryDirectory()
        self.addCleanup(root.cleanup)
        self.root = Path(root.name).resolve()
        self.work = self.root / "_work"
        self.temp = self.work / "_temp"
        self.home = self.root / "home"
        for folder in (self.temp, self.home / "Library/Caches/go-build", self.root / "tmp"):
            folder.mkdir(parents=True)
        self.shared = self.home / "Library/Caches/go-build"
        self.cache = self.work / "_tclaude-go-build-cache"

    def run_script(self, **env):
        github_env = self.temp / "github-env"
        github_env.write_text("")
        result = subprocess.run(
            ["bash", str(SCRIPT)], capture_output=True, text=True,
            env={"PATH": os.environ["PATH"], "HOME": str(self.home), "TMPDIR": str(self.root / "tmp"),
                 "RUNNER_TEMP": str(self.temp), "GITHUB_ENV": str(github_env), "MIN_FREE_GB": "0", **env})
        return result, github_env.read_text()

    def entry(self, cache, name, hours, folder="ab", mb=0, program=False):
        """One file of a Go build cache, last used that many hours ago."""
        path = cache / folder / name
        path.parent.mkdir(parents=True, exist_ok=True)
        if program:
            path.mkdir()
            (path / "tool").write_text("a program")
        else:
            path.write_bytes(os.urandom(mb * 1024 * 1024 + 1))
        used = time.time() - hours * 3600
        os.utime(path, (used, used))
        return path

    def test_a_cache_beside_the_runners_temp_folder(self):
        self.entry(self.shared, "1-d", 26, mb=3)
        self.entry(self.shared, "2-d", 1, mb=1)
        result, env = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(env, f"GOCACHE={self.cache}\n")
        self.assertTrue(self.cache.is_dir())
        self.assertIn("Free space:", result.stdout)
        self.assertRegex(result.stdout, r"Free in the runner's temp folder: \d+ MB")
        sizes = re.findall(rf"(\d+) MB  {re.escape(str(self.shared))}$", result.stdout, re.M)
        self.assertEqual(sizes, ["4", "1"], "the shared cache before and after: " + result.stdout)

    def test_only_entries_unused_for_a_day_go_in_both_caches(self):
        for cache in (self.cache, self.shared):
            with self.subTest(cache=cache.name):
                old = [self.entry(cache, "1-a", 26), self.entry(cache, "1-d", 26), self.entry(cache, "2-d", 26, program=True)]
                kept = [self.entry(cache, "3-a", 23), self.entry(cache, "3-d", 23), self.entry(cache, "4-d", 23, program=True),
                        self.entry(cache, "README", 99), self.entry(cache, "5-d", 99, folder="other"), self.entry(cache, "trim.txt", 99, folder=".")]
                result, _ = self.run_script()
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual([p for p in old if p.exists()], [])
                self.assertEqual([p for p in kept if not p.exists()], [])

    def test_an_entry_a_build_takes_during_the_removal_stays(self):
        entries = [self.entry(self.shared, f"{n}-d", 26) for n in range(4)]
        remove = os.unlink

        def remove_while_a_build_starts(path):
            remove(path)
            for other in entries:
                if other.exists():
                    os.utime(other)

        with mock.patch.object(trim_go_cache.os, "unlink", remove_while_a_build_starts):
            trim_go_cache.trim(str(self.shared), 24)
        self.assertEqual(sum(p.exists() for p in entries), 3, "only the one removed before the build started")

    def test_the_temp_folder_is_counted_without_names_that_are_not_ours(self):
        temp = self.root / "tmp"
        for name in ("tclaude-agentd-1", "tclaude-agentd-2", "TestSomethingSecret12", "somebodys-private-project"):
            (temp / name).mkdir()
        (temp / "tclaude-agentd-1" / "file").write_bytes(os.urandom(3 * 1024 * 1024))
        os.utime(temp / "tclaude-agentd-2", (time.time() - 50 * 3600 - 60,) * 2)
        result, _ = self.run_script()
        self.assertIn("4 entries at the top level", result.stdout)
        self.assertRegex(result.stdout, r"tclaude-\*: 2, 3 MB, the oldest 50 hours old")
        self.assertIn("Test*: 1,", result.stdout)
        self.assertIn("other: 1\n", result.stdout)
        self.assertNotIn("ecret", result.stdout + result.stderr)
        self.assertNotIn("somebody", result.stdout + result.stderr)

    def test_no_error_about_the_temp_folder_reaches_the_log(self):
        result = subprocess.run(
            ["python3", str(SCRIPT.with_name("temp_folder_summary.py")), str(self.root / "somebodys-folder"), "5"],
            capture_output=True, text=True)
        self.assertEqual((result.returncode, result.stdout, result.stderr), (0, "  could not be counted\n", ""))
        gone = self.root / "Test-a-file"
        gone.write_text("x")
        with mock.patch.object(temp_folder_summary.os, "lstat", side_effect=FileNotFoundError(str(gone))):
            self.assertEqual(temp_folder_summary.size(str(gone), time.monotonic() + 60), 0)

    def test_counting_the_temp_folder_stops_at_the_deadline(self):
        # An empty folder has nothing in it to stop at.
        self.assertIsNone(temp_folder_summary.size(str(self.root / "tmp"), time.monotonic() - 1))

    def test_over_the_limit_only_cis_own_cache_loses_more(self):
        old, new = self.entry(self.cache, "1-d", 5, mb=3), self.entry(self.cache, "2-d", 2)
        shared = self.entry(self.shared, "1-d", 5, mb=3)
        result, _ = self.run_script(CACHE_LIMIT_GB="0")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual((old.exists(), new.exists(), shared.exists()), (False, True, True))

    def test_too_little_space_stops_the_job_with_one_line(self):
        old = self.entry(self.cache, "1-d", 5)
        result, env = self.run_script(MIN_FREE_GB="999999")
        self.assertEqual(result.returncode, 1)
        self.assertFalse(old.exists(), "our own cache goes first")
        self.assertRegex(result.stdout, r"::error::Only \d+ GB free on the runner")
        self.assertEqual(env, "")

    def test_go_marks_what_a_build_uses_and_rebuilds_what_is_gone(self):
        """What the removal by age relies on, with the real go command."""
        source = self.root / "source"
        source.mkdir()
        (source / "go.mod").write_text("module example\n\ngo 1.21\n")
        (source / "a.go").write_text("package example\n\nfunc One() int { return 1 }\n")
        env = {**os.environ, "GOCACHE": str(self.cache), "GOFLAGS": "", "GOWORK": "off", "GOTOOLCHAIN": "local"}

        def build():
            subprocess.run(["go", "build", "-x", "."], cwd=source, env=env, check=True, capture_output=True)

        def entries():
            return [p for p in self.cache.glob("[0-9a-f][0-9a-f]/*-[ad]")]

        build()
        two_days_ago = time.time() - 48 * 3600
        unused = self.entry(self.cache, "0-d", 48)
        for path in entries():
            os.utime(path, (two_days_ago, two_days_ago))
        build()
        used = [p for p in entries() if p.stat().st_mtime > time.time() - 3600]
        self.assertTrue(used, "a build sets the time of the entries it uses")
        self.run_script()
        self.assertFalse(unused.exists())
        self.assertEqual([p for p in used if not p.exists()], [])
        build()
        # All output gone, the index still there: Go builds again.
        for path in entries():
            if path.name.endswith("-d"):
                path.unlink()
        build()

    def test_a_callers_own_cache_is_kept(self):
        _, env = self.run_script(GOCACHE="/somewhere/else")
        self.assertEqual(env, "")
        self.assertFalse(self.cache.exists())


if __name__ == "__main__":
    unittest.main()
