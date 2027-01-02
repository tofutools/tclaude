"""Run with python3 run.py /absolute/path/to/tclaude, on macOS with tmux.

Starts agents through a daemon, as a user does, each with another sandbox
profile, and looks at what their network lets through:

  list     a list of hosts, no engine chosen: only these hosts, only through the proxy
  files    only a rule for files: the network is as without a sandbox
  closed   closed network: nothing
  packet   a list with the packet engine, which macOS lacks: no start

Uses an empty home and the plain shell, so no model and no account.
"""
import json
import os
import pathlib
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time

ALLOWED, OTHER = "https://example.com/", "https://api.github.com/"
HOSTS = [dict(host="example.com", ports=[443])]
CASES = {
    # allowed host, other host, allowed host without the proxy, proxy settings
    "list": (dict(network=dict(mode="list", allow=HOSTS)), "yes no no set"),
    "files": (dict(filesystem=[]), "yes yes yes none"),
    "closed": (dict(network=dict(mode="closed")), "no no no none"),
    "packet": (dict(network=dict(mode="list", engine="packet", allow=HOSTS)), None),
}
PROBE = f"""
get() {{ if curl -sS -m 15 -o /dev/null "$@" 2>>errors; then echo yes; else echo no; fi; }}
echo "$(get {ALLOWED}) $(get {OTHER}) $(get --noproxy '*' {ALLOWED}) ${{HTTPS_PROXY:+set}}" > result.tmp
sed 's/ $/ none/' result.tmp > result
"""


def wait_for(check, what, seconds=60):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        value = check()
        if value:
            return value
        time.sleep(0.1)
    raise RuntimeError("timeout waiting for " + what)


def main(tclaude, root):
    home, bindir = root / "home", root / "bin"
    home.mkdir()
    bindir.mkdir()
    (bindir / "tclaude").symlink_to(pathlib.Path(tclaude).resolve(strict=True))
    tmux_dir = pathlib.Path(shutil.which("tmux")).parent
    env = dict(HOME=str(home), TERM="xterm-256color", LANG="en_US.UTF-8", SHELL="/bin/bash",
               TMUX_TMPDIR=str(root), TMPDIR=os.environ["TMPDIR"],
               PATH=f"{bindir}:{tmux_dir}:/usr/bin:/bin:/usr/sbin:/sbin")

    def run(*args, check=True):
        done = subprocess.run(args, env=env, cwd=root, text=True, capture_output=True, timeout=60)
        if check and done.returncode:
            raise RuntimeError(f"{args[:4]}: {done.stdout[-800:]} {done.stderr[-800:]}")
        return done

    def tmux(*args):
        return run("tmux", "-L", "tclaude", *args, check=False).stdout

    def sessions():
        return {s for s in tmux("list-sessions", "-F", "#S").split() if s.startswith("spwn-")}

    log = root / "daemon.log"
    with log.open("w") as out:
        daemon = subprocess.Popen(["tclaude", "agentd", "serve", "--no-tray", "--print-human-token=always"],
                                  env=env, cwd=root, stdout=out, stderr=subprocess.STDOUT)
    failed = []
    try:
        token = wait_for(lambda: re.search(r"tclo_[a-zA-Z0-9_-]{43}", log.read_text()), "the daemon")
        env["TCLAUDE_HUMAN_TOKEN"] = token[0]
        run("tclaude", "agent", "groups", "create", "lab")
        for name, (profile, expected) in CASES.items():
            work = root / name
            work.mkdir()
            (work / "probe.sh").write_text(PROBE)
            file = root / (name + ".json")
            file.write_text(json.dumps(dict(profile, name=name)))
            run("tclaude", "agent", "sandbox-profiles", "create", "--file", str(file))
            before = sessions()
            started = run("tclaude", "agent", "spawn", "lab", "-C", str(work), "--harness", "shell",
                          "--sandbox-impl", "tclaude-layer", "--sandbox-profile", name, "--name", name, check=False)
            if expected is None:
                got = None if started.returncode and "engine" in started.stdout + started.stderr else "it started"
            elif started.returncode:
                got = "no start: " + (started.stdout + started.stderr)[-600:]
            else:
                pane = wait_for(lambda: sessions() - before, name).pop()
                # What is typed before the shell's prompt is there can get lost.
                wait_for(lambda: tmux("capture-pane", "-p", "-t", pane).rstrip().endswith("$"),
                         name + "'s prompt")
                tmux("send-keys", "-t", pane, "bash probe.sh", "Enter")
                result = work / "result"
                try:
                    wait_for(result.exists, name + "'s result", 75)
                    time.sleep(0.2)
                    got = result.read_text().strip()
                except RuntimeError as error:
                    got = f"{error}; its screen: {tmux('capture-pane', '-p', '-t', pane)[-600:]}"
            ok = got == expected
            print(f"{name}: {'ok' if ok else f'expected {expected!r}, got {got!r}'}", flush=True)
            if not ok:
                failed.append(name)
    finally:
        tmux("kill-server")
        daemon.terminate()
        daemon.wait(timeout=10)
    if failed:
        sys.exit("FAILED: " + ", ".join(failed))
    print("PASS a list of hosts applies, and nothing else touches the network")


if __name__ == "__main__":
    if len(sys.argv) != 2 or sys.platform != "darwin":
        sys.exit(__doc__)
    # So that its tmux server and daemon are stopped then too.
    signal.signal(signal.SIGHUP, lambda *_: sys.exit(1))
    with tempfile.TemporaryDirectory(dir="/var/tmp") as folder:
        main(sys.argv[1], pathlib.Path(folder).resolve())
