#!/usr/bin/env python3
"""Write down what tclaude shows the outside: one sorted list per kind, without
the names of the code's files or packages. Run it before and after a change that
only moves code; the same lists mean that nothing got lost and nothing came along.

    scripts/surface.py /tmp/before --program ./tclaude --routes
    ... move the code, build again ...
    scripts/surface.py /tmp/after --program ./tclaude --routes
    diff -r /tmp/before /tmp/after

--program asks the built tclaude for every command and its help. --routes asks
the daemon's routers for every route; it compiles agentd's tests. Without them
the script reads the code only, and takes a second.

It says nothing about what a function does: that stays with the tests.
"""

import argparse
import concurrent.futures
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
        "routes-in-code": find(r"\.Handle(?:Func)?\(\s*(\"[^\"]+\")", code),
        "permissions": find(r"\bPerm[A-Z]\w*\s*=\s*\"([a-z][\w.*-]+)\"", code),
        "audit-verbs": find(r"\b[Vv]erb:\s*\"([^\"]+)\"", code),
        "settings": find(r"json:\"([^\",]+)", config),
        "environment": set(find(r"\bTCLAUDE_[A-Z0-9_]+", code)),
        "embedded": " ".join(find(r"^\s*//go:embed (.*)$", code)).split(),
        "schema": "\n".join(tracked("*/schema.sql").values()).splitlines(),
    }


def ask_program(program):
    """Every command, found through --help, under a HOME of its own."""
    program = os.path.abspath(program)
    helps, level = {}, [()]
    with tempfile.TemporaryDirectory() as home, concurrent.futures.ThreadPoolExecutor(8) as pool:
        env = {k: v for k, v in os.environ.items() if not k.startswith(("TCLAUDE_", "XDG_"))} | {"HOME": home, "COLUMNS": "200"}

        def show(command):
            done = subprocess.run([program, *command, "--help"], env=env, cwd=home, stdin=subprocess.DEVNULL,
                                  capture_output=True, text=True, timeout=120)
            if done.returncode:
                raise SystemExit(f"tclaude {' '.join(command)} --help failed: {done.stderr}")
            return command, done.stdout.replace(home, "~")

        while level:
            below = []
            for command, text in pool.map(show, level):
                helps[" ".join(("tclaude", *command))] = text
                listed = re.search(r"^Available Commands:\n((?:  .*\n)+)", text, re.M)
                names = [line.split()[0] for line in listed[1].splitlines()] if listed else []
                below += [(*command, n) for n in names if n not in ("help", "completion")]
            level = below
    return {"commands": list(helps), "help": [f"{c}: {line}" for c, text in helps.items() for line in text.splitlines()]}


def ask_routers():
    with tempfile.TemporaryDirectory() as folder:
        file = pathlib.Path(folder, "routes")
        subprocess.run(["go", "test", "./pkg/claude/agentd", "-run", "^TestWriteRoutes$", "-count=1"], check=True,
                       env=os.environ | {"TCLAUDE_WRITE_ROUTES": str(file)})
        return {"routes": file.read_text().splitlines()}


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("folder", type=pathlib.Path, help="where the lists go")
    parser.add_argument("--program", help="the built tclaude, for its commands and their help")
    parser.add_argument("--routes", action="store_true", help="ask the daemon's routers too")
    args = parser.parse_args()
    folder = args.folder.absolute()
    os.chdir(subprocess.run(["git", "rev-parse", "--show-toplevel"], check=True, capture_output=True, text=True).stdout.strip())
    lists = read_code()
    if args.program:
        lists |= ask_program(args.program)
    if args.routes:
        lists |= ask_routers()
    folder.mkdir(parents=True, exist_ok=True)
    for name, lines in lists.items():
        (folder / f"{name}.txt").write_text("".join(f"{line}\n" for line in sorted(lines)))
        print(f"{len(lines):6} {name}")


if __name__ == "__main__":
    main()
