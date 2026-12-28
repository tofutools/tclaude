#!/usr/bin/env python3
"""try-inlining.py <out.tsv> <race|plain> [./package ...]: the daemon's tests with and without inlining in
agentd, in turn on one machine (with, without, without, with). agentd is compiled anew each time, the rest
comes from the build cache. For a comparison, not for keeping."""
import json, os, resource, shutil, subprocess, sys, tempfile, time
from pathlib import Path

out, race, dirs = sys.argv[1], sys.argv[2] == "race", sys.argv[3:]
source = Path("pkg/claude/agentd/background.go")
before = source.read_text()
cpu = lambda: sum(resource.getrusage(resource.RUSAGE_CHILDREN)[:2])
rows, bad = [], 0
flags = ["-race"] if race else []
for turn, gc in enumerate(["warm", "", "-l", "-l", ""]):
    source.write_text(before + f"\nfunc tryInlining{turn}() int {{ return {time.time_ns()} }}\n\nvar _ = tryInlining{turn}\n")
    logs = Path(tempfile.mkdtemp())
    arm = "without" if gc == "-l" else "with"
    packages = dirs or ["./pkg/claude/agentd", "./pkg/claude/daemon/flowtest/chat"]
    if gc == "warm":  # fills the cache, not counted
        subprocess.run(["go", "test", "-c", "-o", f"{logs}/", *flags, *packages], check=True)
        shutil.rmtree(logs)
        continue
    env = dict(os.environ, TCLAUDE_AGENTD_TEST_LOG_DIR=str(logs), TCLAUDE_AGENTD_TEST_GCFLAGS=gc)
    c, t = cpu(), time.time()
    status = subprocess.run([sys.executable, "scripts/ci/agentd-tests.py", *flags, "-timeout=25m", *packages], env=env).returncode
    wall, used = time.time() - t, cpu() - c
    first = min(p.stat().st_mtime for p in logs.glob("*.names"))  # written when the binaries are built and listed
    bad |= status
    rows.append(("RUN", turn, arm, f"{wall:.1f}", f"{first - t:.1f}", f"{used:.1f}", status))
    print("RUN", turn, arm, f"all {wall:.1f}s build {first - t:.1f}s cpu {used:.1f}s status {status}", flush=True)
    for log in logs.glob("*.json"):
        for line in log.read_text(errors="replace").splitlines():
            try:
                e = json.loads(line)
            except ValueError:
                continue
            if isinstance(e, dict) and e.get("Action") in ("pass", "fail", "skip") and e.get("Test") and "/" not in e["Test"]:
                rows.append(("TEST", turn, arm, e["Package"].rsplit("/", 1)[1] + "." + e["Test"], e.get("Elapsed", 0), e["Action"], ""))
    shutil.rmtree(logs)
source.write_text(before)
Path(out).write_text("".join("\t".join(map(str, r)) + "\n" for r in rows))
sys.exit(0 if not bad else 1)
