"""Tests for codeql-new.py, with a stand-in for GitHub's API."""
import contextlib
import importlib.util
import io
import os
import pathlib
import sys
import unittest

sys.dont_write_bytecode = True
SCRIPT = pathlib.Path(__file__).resolve().parent / "codeql-new.py"
spec = importlib.util.spec_from_file_location("codeql_new", SCRIPT)
cn = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cn)

SHA = "a" * 40


def analysis(language="go", commit=SHA, error=""):
    return {"category": f"/language:{language}", "commit_sha": commit, "error": error}


def every(commit=SHA, **more):
    return [analysis(lang, commit, more.get(lang.split("-")[0], "")) for lang in cn.LANGUAGES]


def alert(number, language="go", path="pkg/a.go", line=7, text="This path depends on a user-provided value."):
    return {"number": number, "html_url": f"https://github.com/o/r/security/code-scanning/{number}",
            "rule": {"id": "go/path-injection", "description": "Uncontrolled data used in path expression",
                     "severity": "error", "security_severity_level": "high"},
            "most_recent_instance": {"category": f"/language:{language}", "message": {"text": text},
                                     "location": {"path": path, "start_line": line}}}


class GitHub:
    """It answers with analyses[0], then analyses[1] and so on, and repeats the last."""

    def __init__(self, analyses, pr=(), main=()):
        self.analyses, self.pr, self.main, self.slept, self.asked = list(analyses), list(pr), list(main), 0, []

    def get(self, path):
        self.asked.append(path)
        if "/analyses?" in path:
            answer = self.analyses.pop(0) if len(self.analyses) > 1 else self.analyses[0]
        else:
            answer = self.main if "ref=refs/heads/main&" in path else self.pr
        if isinstance(answer, Exception):
            raise answer
        return answer

    def sleep(self, seconds):
        self.slept += seconds


class NewReports(unittest.TestCase):
    def setUp(self):
        old = os.environ.get("GITHUB_REPOSITORY")
        os.environ["GITHUB_REPOSITORY"] = "o/r"
        self.addCleanup(lambda: os.environ.pop("GITHUB_REPOSITORY") if old is None
                        else os.environ.update(GITHUB_REPOSITORY=old))

    def run_it(self, github, head_repo="o/r"):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            rc = cn.main(["--pr", "5", "--commit", SHA, "--from", head_repo], github.get, github.sleep)
        return rc, out.getvalue()

    def test_nothing_new_is_green(self):
        github = GitHub([every()], pr=[alert(3)], main=[alert(3)])
        rc, out = self.run_it(github)
        self.assertEqual(rc, 0, out)
        self.assertEqual(github.slept, 0)
        for path in github.asked:
            self.assertTrue("ref=refs/pull/5/head&" in path or "ref=refs/heads/main&" in path, path)
        self.assertTrue(all("state=open" in p for p in github.asked if "/alerts?" in p), "a dismissed one isn't open")

    def test_a_new_report_is_red_and_says_where(self):
        text = "This path depends on a user-provided value.\nThis path depends on a user-provided value."
        rc, out = self.run_it(GitHub([every()], pr=[alert(3), alert(4, path="pkg/b,c.go", line=9, text=text)], main=[alert(3)]))
        self.assertEqual(rc, 1)
        self.assertIn("::error file=pkg/b%2Cc.go,line=9,title=CodeQL%3A go/path-injection (high)::Uncontrolled data", out)
        self.assertIn("\npkg/b,c.go:9\n", out)
        self.assertIn("code-scanning/4\n", out)
        self.assertNotIn("code-scanning/3\n", out)
        self.assertIn("1 new CodeQL report.", out)
        self.assertIn("What to do:", out)
        self.assertEqual(out.count("  This path depends"), 1, "each sentence once")

    def test_a_fork_is_red_at_once_and_says_how_to_copy_it(self):
        github = GitHub([every()])
        rc, out = self.run_it(github, "somebody/r")
        self.assertEqual(rc, 1)
        self.assertEqual((github.asked, github.slept), ([], 0))
        self.assertIn(f"git push origin {SHA}:refs/heads/outside-5\n", out)
        self.assertIn("gh pr create -R o/r --head outside-5\n", out)
        self.assertLess(out.index("Read all of it first"), out.index("git push"))
        self.assertEqual(self.run_it(GitHub([every()]), "")[0], 1, "a deleted fork has no name")

    def test_text_cannot_give_the_runner_a_command(self):
        rc, out = self.run_it(GitHub([every()], pr=[alert(4, text="x\n::add-mask::y\r::stop-commands::z\nand ##[add-mask]w")]))
        self.assertEqual(rc, 1)
        for line in out.splitlines():
            # The runner looks after leading spaces, and for ##[ anywhere.
            self.assertFalse(line.lstrip().startswith("::") and not line.startswith("::error "), line)
            self.assertTrue("##[" not in line or line.startswith("::error "), line)

    def test_it_waits_for_every_language_at_this_commit(self):
        github = GitHub([cn.Unclear("404: no analysis found"), every("b" * 40), every()[:3], every()])
        rc, out = self.run_it(github)
        self.assertEqual(rc, 0, out)
        self.assertEqual(github.slept, 3 * cn.EVERY)

    def test_a_missing_result_is_red(self):
        github = GitHub([every()[:3]])
        rc, out = self.run_it(github)
        self.assertEqual(rc, 1)
        self.assertIn("no result for python", out)
        self.assertEqual(github.slept, cn.WAIT)

    def test_every_doubt_is_red(self):
        broken = alert(4)
        del broken["most_recent_instance"]
        silent = GitHub([every()])
        silent.pr = cn.Unclear("no answer")
        for name, github in (
                ("GitHub is silent", GitHub([cn.Unclear("HTTP 502")])),
                ("silent about the reports", silent),
                ("a result that GitHub couldn't read", GitHub([every(go="too large")])),
                ("a report that is none", GitHub([every()], pr=[broken]))):
            rc, out = self.run_it(github)
            self.assertEqual(rc, 1, name)
            self.assertIn("::error title=CodeQL::It is not known", out, name)

    def test_one_request_that_fails_is_tried_again(self):
        github = GitHub([every()], pr=[alert(4)])
        fails, real = ["once", "twice"], github.get

        def get(path):
            if "/alerts?" in path and fails:
                raise cn.Unclear(fails.pop())
            return real(path)
        github.get = get
        rc, out = self.run_it(github)
        self.assertEqual(rc, 1)
        self.assertIn("1 new CodeQL report.", out)

    def test_the_newest_result_of_a_commit_counts(self):
        rc, _ = self.run_it(GitHub([every() + every(go="first try")]))
        self.assertEqual(rc, 0)


if __name__ == "__main__":
    unittest.main()
