import os
from pathlib import Path
import subprocess
import tempfile
import time
import unittest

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
        self.own = self.home / "Library/Caches/go-build/own"
        self.own.write_text("somebody's own build")
        self.cache = self.work / "_tclaude-go-build-cache"

    def run_script(self, **env):
        github_env = self.temp / "github-env"
        github_env.write_text("")
        result = subprocess.run(
            ["bash", str(SCRIPT)], capture_output=True, text=True,
            env={"PATH": os.environ["PATH"], "HOME": str(self.home), "TMPDIR": str(self.root / "tmp"),
                 "RUNNER_TEMP": str(self.temp), "GITHUB_ENV": str(github_env), "MIN_FREE_GB": "0", **env})
        self.assertTrue(self.own.exists(), "the account's own build cache is never touched")
        return result, github_env.read_text()

    def fill_cache(self, hours, mb=0):
        self.cache.mkdir()
        (self.cache / "tclaude-started").write_text(str(int(time.time() - hours * 3600)))
        entry = self.cache / "entry"
        entry.write_bytes(os.urandom(mb * 1024 * 1024 + 1))
        return entry

    def test_a_new_cache_beside_the_runners_temp_folder(self):
        result, env = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(env, f"GOCACHE={self.cache}\n")
        self.assertAlmostEqual(int((self.cache / "tclaude-started").read_text()), time.time(), delta=60)
        self.assertIn("Free space:", result.stdout)
        self.assertIn(str(self.work), result.stdout)

    def test_a_young_small_cache_stays_and_keeps_its_age(self):
        entry = self.fill_cache(hours=23)
        before = (self.cache / "tclaude-started").read_text()
        result, _ = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(entry.exists())
        self.assertEqual((self.cache / "tclaude-started").read_text(), before)

    def test_an_old_cache_is_emptied(self):
        entry = self.fill_cache(hours=25)
        result, env = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(entry.exists())
        self.assertIn("over 24 hours old", result.stdout)
        self.assertEqual(env, f"GOCACHE={self.cache}\n")
        self.assertEqual([p.name for p in self.work.iterdir() if "old" in p.name], [])

    def test_a_cache_without_a_known_age_is_emptied(self):
        entry = self.fill_cache(hours=1)
        (self.cache / "tclaude-started").write_text("")
        self.run_script()
        self.assertFalse(entry.exists())

    def test_a_cache_over_the_limit_is_emptied(self):
        entry = self.fill_cache(hours=1, mb=3)
        result, _ = self.run_script(CACHE_LIMIT_GB="0")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(entry.exists())
        self.assertIn("over 0 GB", result.stdout)

    def test_too_little_space_stops_the_job_with_one_line(self):
        entry = self.fill_cache(hours=1)
        result, env = self.run_script(MIN_FREE_GB="999999")
        self.assertEqual(result.returncode, 1)
        self.assertFalse(entry.exists(), "our own cache goes first")
        self.assertRegex(result.stdout, r"::error::Only \d+ GB free on the runner")
        self.assertEqual(env, "")

    def test_a_callers_own_cache_is_kept(self):
        _, env = self.run_script(GOCACHE="/somewhere/else")
        self.assertEqual(env, "")
        self.assertFalse(self.cache.exists())


if __name__ == "__main__":
    unittest.main()
