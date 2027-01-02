"""Hosted macOS smoke. Run with tclaude, tmux and the three pinned CLIs on PATH.

Each shim runs a network probe in the actual agent's sandbox before handing
control to the CLI. The model transport has its own test in the Go suite.
"""

import json
import os
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import sys
import tempfile

from run import wait_for

PROBE = r"""
case "$1" in
    --version|version|--help|serve|session) ;;
    *)
        phase=pane
        if [ "$1" = acp ]; then phase=setup; fi
        # Any HTTP status proves transport. A public API may rate-limit a shared runner.
        get() {
            if curl -sS -m 15 -o /dev/null "$@" 2>/dev/null; then
                echo yes
            else
                echo no
            fi
        }
        echo "$(get https://example.com/) $(get https://api.github.com/) $(get --noproxy '*' https://example.com/) ${HTTPS_PROXY:+set}" > "$phase.tmp"
        mv "$phase.tmp" "$phase.result"
        ;;
esac
"""


def check(root, name, filtered):
    home, bindir, work = root / "home", root / "bin", root / "work"
    for folder in (home, bindir, work, root / "readonly"):
        folder.mkdir()
    cli = Path(shutil.which(name)).absolute()
    wrapper = bindir / name
    wrapper.write_text("#!/bin/sh\n" + PROBE + f'exec {shlex.quote(str(cli))} "$@"\n')
    wrapper.chmod(0o700)
    tc = Path(shutil.which("tclaude")).resolve()
    (bindir / "tclaude").symlink_to(tc)
    tmux_dir = Path(shutil.which("tmux")).parent
    env = dict(
        HOME=str(home),
        TERM="xterm-256color",
        LANG="en_US.UTF-8",
        SHELL="/bin/bash",
        TMUX_TMPDIR=str(root),
        TMPDIR=os.environ["TMPDIR"],
        PATH=f"{bindir}:{tmux_dir}:/usr/bin:/bin:/usr/sbin:/sbin",
        TCLAUDE_EXPERIMENTAL_HARNESSES="agy",
        GEMINI_API_KEY="fixture-only",
        GOOGLE_GEMINI_BASE_URL="https://agy-model.invalid",
        MISTRAL_API_KEY="fixture-only",
        OPENCODE_DISABLE_AUTOUPDATE="1",
        OPENCODE_DISABLE_MODELS_FETCH="1",
    )
    if name == "agy":
        folder = home / ".gemini/antigravity-cli"
        folder.mkdir(parents=True)
        (folder / "settings.json").write_text('{"modelProvider":"gemini"}')
    if name == "vibe":
        folder = home / ".vibe"
        folder.mkdir()
        (folder / "config.toml").write_text("""active_model="smoke"
[[providers]]
name="smoke"
api_base="https://vibe-model.invalid/v1"
api_key_env_var="MISTRAL_API_KEY"
[[models]]
name="smoke"
alias="smoke"
provider="smoke"
""")

    def run(*args):
        p = subprocess.run(
            ["tclaude", "agent", *args],
            cwd=work,
            env=env,
            capture_output=True,
            text=True,
            timeout=60,
        )
        if p.returncode:
            raise RuntimeError(p.stdout[-600:] + p.stderr[-600:])

    log = root / "daemon.log"
    with log.open("w") as out:
        daemon = subprocess.Popen(
            ["tclaude", "agentd", "serve", "--no-tray", "--print-human-token=always"],
            cwd=work,
            env=env,
            stdout=out,
            stderr=subprocess.STDOUT,
        )
    try:
        token = wait_for(
            lambda: re.search(r"tclo_[a-zA-Z0-9_-]{43}", log.read_text()), "daemon"
        )
        env["TCLAUDE_HUMAN_TOKEN"] = token[0]
        run("groups", "create", "lab")
        policy = dict(
            name="probe",
            filesystem=[dict(path=str(root / "readonly"), access="read")],
        )
        if filtered:
            policy["network"] = dict(
                mode="list",
                allow=[
                    dict(host=h, ports=[443])
                    for h in ("example.com", "vibe-model.invalid", "agy-model.invalid")
                ],
            )
        file = root / "config.json"
        file.write_text(json.dumps(policy))
        run("sandbox-profiles", "create", "--file", str(file))

        def spawn():
            run(
                "spawn",
                "lab",
                "-C",
                str(work),
                "--harness",
                name,
                "--sandbox-impl",
                "tclaude-layer",
                "--sandbox-profile",
                "probe",
                "--name",
                "test",
            )

        if name == "agy" and filtered:
            try:
                spawn()
            except RuntimeError as err:
                if "random listener port" not in str(err):
                    raise
                if list(work.glob("*.result")):
                    raise RuntimeError("Antigravity started before refusal") from err
                print("PASS agy refuses unsafe listener")
                return
            raise RuntimeError("Antigravity should refuse a Mac proxy launch")
        spawn()
        for phase in ["setup", "pane"] if name == "agy" else ["pane"]:
            result = work / (phase + ".result")
            wait_for(result.exists, name + " " + phase, 55)
            got = result.read_text().strip()
            expected = "yes no no set" if filtered else "yes yes yes"
            if got != expected:
                raise RuntimeError(f"{name} {phase} expected {expected}, got {got}")
            print("PASS", name, phase, "list" if filtered else "files only")
    finally:
        subprocess.run(
            ["tmux", "-L", "tclaude", "kill-server"],
            env=env,
            cwd=work,
            capture_output=True,
            timeout=10,
        )
        daemon.terminate()
        daemon.wait(timeout=12)


if __name__ == "__main__":
    if sys.platform != "darwin" or os.getenv("RUNNER_ENVIRONMENT") != "github-hosted":
        sys.exit("Requires a disposable hosted Mac")
    errors = []
    for name in ("vibe", "opencode2", "agy"):
        for filtered in (True, False):
            with tempfile.TemporaryDirectory(dir="/var/tmp") as tmp:
                try:
                    check(Path(tmp).resolve(), name, filtered)
                except Exception as e:
                    errors.append(f"{name} list={filtered}: {e}")
                    print(errors[-1])
    if errors:
        sys.exit(1)
