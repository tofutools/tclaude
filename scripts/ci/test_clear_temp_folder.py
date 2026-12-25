import contextlib
import io
import os
from pathlib import Path
import subprocess
import tempfile
import time
import unittest
from unittest import mock

import clear_temp_folder

SCRIPT = Path(__file__).with_name("clear_temp_folder.py")
DAY = 24 * 3600


class ClearTempFolderTests(unittest.TestCase):
    def setUp(self):
        root = tempfile.TemporaryDirectory()
        self.addCleanup(root.cleanup)
        self.root = Path(root.name).resolve()
        self.temp = self.root / "T"
        self.temp.mkdir()
        # A test cannot set back when a file was put there, only when it was
        # written.
        self.real_changed_at = clear_temp_folder.changed_at
        patch = mock.patch.object(clear_temp_folder, "changed_at", lambda info: info.st_mtime)
        patch.start()
        self.addCleanup(patch.stop)

    def make(self, path, days):
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text("x" * 5000)
        self.age(path, days)
        return path

    def age(self, path, days):
        when = time.time() - days * DAY
        os.utime(path, (when, when), follow_symlinks=False)

    def entry(self, name, days, inside=None):
        """A folder of that age, with a file two folders down."""
        top = self.temp / name
        self.make(top / "a" / "b" / "file", days if inside is None else inside)
        for path in (top / "a" / "b", top / "a", top):
            self.age(path, days)
        return top

    def clear(self, seconds=60):
        return clear_temp_folder.clear(str(self.temp), seconds)

    def test_old_leftovers_go_and_are_counted(self):
        old = [self.entry("tclaude-agentd-1", 4), self.entry("TestSomething12", 4), self.entry("go-build34", 4)]
        self.make(self.temp / "tclaude-peer-download-1", 4)
        removed, failed = self.clear()
        self.assertEqual([p for p in old if p.exists()], [])
        self.assertEqual(({k: v[0] for k, v in removed.items()}, failed), ({"tclaude-": 2, "Test": 1, "go-build": 1}, 0))
        self.assertGreater(removed["Test"][1], 0)

    def test_what_is_younger_than_three_days_stays(self):
        kept = [self.entry("tclaude-1", 2.9), self.entry("Test1", 9, inside=1), self.entry("go-build1", 9, inside=2.9)]
        self.clear()
        self.assertEqual([p for p in kept if not (p / "a/b/file").exists()], [])

    def test_old_files_that_were_put_there_just_now_stay(self):
        """As an unpacked archive, or a copy that keeps the dates."""
        top = self.entry("tclaude-1.2.3", 99)
        with mock.patch.object(clear_temp_folder, "changed_at", self.real_changed_at):
            self.clear()
            self.assertTrue((top / "a/b/file").exists())
            later = time.time() + 4 * DAY
            with mock.patch.object(clear_temp_folder.time, "time", return_value=later):
                self.clear()
        self.assertFalse(top.exists())

    def test_other_names_stay(self):
        kept = [self.entry(name, 99) for name in
                ("somebodys", "test-lower", "my-tclaude-1", "go-tool", "tclaude", "tclaude-managed-1", "tclaude-spawn-attachments", "tclaude-sandbox.x1")]
        kept.append(self.entry("somebodys2/tclaude-1", 99))
        self.clear()
        self.assertEqual([p for p in kept if not (p / "a/b/file").exists()], [])

    def test_symlinks_are_removed_and_never_followed(self):
        outside = self.make(self.root / "outside" / "file", 99)
        outside.chmod(0o444)
        outside.parent.chmod(0o555)
        self.addCleanup(outside.parent.chmod, 0o755)
        link = self.temp / "tclaude-link"
        link.symlink_to(outside.parent)
        self.age(link, 9)
        top = self.entry("Test1", 9)
        for name, target in (("folder", outside.parent), ("file", outside)):
            (top / name).symlink_to(target)
            self.age(top / name, 9)
        self.age(top, 9)
        self.clear()
        self.assertFalse(link.is_symlink() or top.exists())
        self.assertTrue(outside.exists())
        self.assertEqual((outside.stat().st_mode & 0o777, outside.parent.stat().st_mode & 0o777), (0o444, 0o555))

    def test_the_temp_folder_itself_may_be_reached_through_a_link(self):
        old = self.entry("Test1", 9)
        (self.root / "alias").symlink_to(self.temp)
        clear_temp_folder.clear(str(self.root / "alias"), 60)
        self.assertFalse(old.exists())

    def test_read_only_folders_go(self):
        top = self.entry("Test1", 9)
        for path in (top / "a/b/file", top / "a/b", top / "a", top):
            path.chmod(0o444 if path.is_file() else 0o555)
        self.clear()
        self.assertFalse(top.exists())

    @unittest.skipIf(os.getuid() == 0, "root can look at everything")
    def test_what_cannot_be_looked_at_stays(self):
        top = self.entry("Test1", 9)
        (top / "a").chmod(0)
        self.addCleanup((top / "a").chmod, 0o755)
        self.assertEqual(self.clear()[1], 0)
        self.assertTrue(top.exists())
        self.assertEqual((top / "a").stat().st_mode & 0o777, 0)

    def test_nothing_is_begun_after_the_time_is_over(self):
        old = [self.entry(f"Test{n}", 9) for n in range(3)]
        self.clear(seconds=-1)
        self.assertEqual([p for p in old if not (p / "a/b/file").exists()], [])

        removed_at = []

        def one_and_the_time_is_over(entry):
            removed_at.append(entry)
            clock.return_value += 100

        with mock.patch.object(clear_temp_folder.time, "monotonic", return_value=0.0) as clock, \
                mock.patch.object(clear_temp_folder, "remove", one_and_the_time_is_over):
            self.clear(seconds=20)
        self.assertEqual(len(removed_at), 1)

    def test_it_never_fails_and_prints_no_name(self):
        def run(folder, **env):
            result = subprocess.run(["python3", str(SCRIPT), str(folder), "5"], capture_output=True, text=True,
                                    env={"PATH": os.environ["PATH"], **env})
            self.assertEqual((result.returncode, result.stderr), (0, ""))
            return result.stdout

        def run_here(folder):
            out = io.StringIO()
            with mock.patch.object(clear_temp_folder.sys, "argv", ["", str(folder), "5"]), \
                    mock.patch.dict(os.environ, TCLAUDE_CI_CLEAR_TEMP="yes"), contextlib.redirect_stdout(out):
                clear_temp_folder.main()
            return out.getvalue()

        old = self.entry("TestSecretName1", 9)
        self.assertIn("not cleared", run(self.temp))
        self.assertTrue(old.exists(), "only CI's own runner clears")
        self.assertEqual(run(self.root / "SecretFolder", TCLAUDE_CI_CLEAR_TEMP="yes"), "  could not be cleared\n")
        self.assertIn("Test*: removed 0,", run(self.temp, TCLAUDE_CI_CLEAR_TEMP="yes"))
        out = run_here(self.temp)
        self.assertIn("Test*: removed 1,", out)
        self.assertNotIn("Secret", out)
        self.assertFalse(old.exists())

    def test_one_that_cannot_be_removed_does_not_stop_the_rest(self):
        self.entry("Test1", 9)
        self.entry("Test2", 9)
        real, calls = clear_temp_folder.remove, []

        def first_fails(entry):
            calls.append(entry)
            if len(calls) == 1:
                raise PermissionError(entry)
            real(entry)

        out = io.StringIO()
        with mock.patch.object(clear_temp_folder, "remove", first_fails), contextlib.redirect_stdout(out):
            removed, failed = self.clear()
        self.assertEqual((removed["Test"][0], failed, out.getvalue()), (1, 1, ""))


if __name__ == "__main__":
    unittest.main()
