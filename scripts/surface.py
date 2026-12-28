#!/usr/bin/env python3
"""COMPILES: this builds the test programs of pkg/claude and agentd and runs one
test of each, so run it where you may compile; --code-only compiles nothing.

Write down what tclaude shows the outside: one sorted list per kind, without
the names of the code's files or packages. Run it before and after a change that
only moves code; the same lists mean that nothing got lost and nothing came along.

    scripts/surface.py /tmp/before
    ... move the code ...
    scripts/surface.py /tmp/after
    diff -r /tmp/before /tmp/after

Routes and commands come from the program itself, which is what compiles;
--code-only leaves them out and takes a second.

It says nothing about what a function does: that stays with the tests.
"""

import argparse
import os
import pathlib
import re
import subprocess
import tempfile


def tracked(*patterns):
    names = subprocess.run(["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", *patterns],
                           check=True, capture_output=True, text=True).stdout.split("\0")
    return {n: pathlib.Path(n).read_text(errors="replace") for n in sorted(set(names)) if n and os.path.isfile(n)}


def find(pattern, texts):
    return [m for text in texts for m in re.findall(pattern, text, re.M)]


def read_code():
    go = tracked("*.go")
    tests = [s for f, s in go.items() if f.endswith("_test.go")]
    code = [s for f, s in go.items() if not f.endswith("_test.go")]
    page = tracked("*.test.mjs", "*.spec.mjs").values()
    config = [s for f, s in go.items() if "/common/config/" in f and not f.endswith("_test.go")]
    return {
        "tests": find(r"^func ((?:Test|Benchmark|Fuzz|Example)\w*)\(", tests),
        "page-tests": find(r"^\s*(?:test|it)\((['\"`].*)", page),
        "routes-in-code": find(r"\.Handle(?:Func)?\(\s*([^,\n]+),", code),
        "permissions": find(r"\bPerm[A-Z]\w*\s*=\s*\"([a-z][\w.*-]+)\"", code),
        "audit-verbs": find(r"(?:\b[Vv]erb:\s*|\bAuditVerb\w+\s*=\s*|\brecord\w*Audit\w*\(\s*)\"([^\"]+)\"", code),
        "settings": find(r"json:\"([^\",]+)", config),
        "environment": set(find(r"\bTCLAUDE_[A-Z0-9_]+", code)),
        "embedded": " ".join(find(r"^\s*//go:embed (.*)$", code)).split(),
        "schema": "\n".join(tracked("*/schema.sql").values()).splitlines(),
    }


def ask_go():
    """What only the program itself knows: tests write down its commands and its routers' routes."""
    with tempfile.TemporaryDirectory() as folder:
        routes, commands = pathlib.Path(folder, "routes"), pathlib.Path(folder, "commands")
        subprocess.run(["go", "test", "./pkg/claude", "./pkg/claude/agentd", "-run", "^TestWrite(Routes|Commands)$", "-count=1"], check=True,
                       env=os.environ | {"TCLAUDE_WRITE_ROUTES": str(routes), "TCLAUDE_WRITE_COMMANDS": str(commands)})
        return {"routes": routes.read_text().splitlines(), "commands": commands.read_text().splitlines()}


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("folder", type=pathlib.Path, help="where the lists go")
    parser.add_argument("--code-only", action="store_true", help="compile nothing: leave out routes and commands")
    args = parser.parse_args()
    folder = args.folder.absolute()
    os.chdir(subprocess.run(["git", "rev-parse", "--show-toplevel"], check=True, capture_output=True, text=True).stdout.strip())
    lists = read_code()
    if not args.code_only:
        lists |= ask_go()
    folder.mkdir(parents=True, exist_ok=True)
    for name, lines in lists.items():
        (folder / f"{name}.txt").write_text("".join(f"{line}\n" for line in sorted(lines)))
        print(f"{len(lines):6} {name}")


if __name__ == "__main__":
    main()
