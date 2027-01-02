"""Linux or macOS, agy 1.6.7 and tclaude built from this checkout.

On Linux, run as an ordinary user in an isolated network namespace with only lo up
and 198.18.0.1/32 added to lo. Requires the packet engine prerequisites.
On macOS this checks file rules only, on a disposable runner.
Pass absolute paths to tclaude and agy, in that order. The setup prompts
are answered only in a disposable, empty project with a fake API key.
"""

import json
import os
import re
import socket
import subprocess as sp
import sys
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

mac = sys.platform == "darwin"
if (
    os.geteuid() == 0
    or not mac
    and [name for _, name in socket.if_nameindex()] != ["lo"]
    or not __debug__
):
    sys.exit("requires an ordinary user with only loopback and Python assertions")
ip = "127.0.0.1" if mac else "198.18.0.1"
events = []


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def do_POST(self):
        raw = self.rfile.read(int(self.headers["content-length"]))
        part = {"text": "TEST-PONG"}
        if b"flash-lite" not in self.path.encode():
            data = json.loads(raw)
            last = data["contents"][-1]

            if "functionResponse" not in str(last) and data.get("tools"):
                part = {
                    "functionCall": {
                        "name": "run_command",
                        "args": dict(
                            CommandLine="bash probe.sh tool",
                            toolSummary="run probe",
                            WaitMsBeforeAsync=5000,
                        ),
                    }
                }
            events.append(last)
        r = dict(
            candidates=[
                dict(
                    content=dict(role="model", parts=[part]),
                    finishReason="STOP",
                    index=0,
                )
            ],
            usageMetadata=dict(
                promptTokenCount=23, candidatesTokenCount=4, totalTokenCount=27
            ),
            modelVersion="gemini-2.5-flash",
        )
        stream = "streamGenerateContent" in self.path
        self.send_response(200)
        self.send_header(
            "Content-Type", "text/event-stream" if stream else "application/json"
        )
        self.end_headers()
        self.wfile.write(
            (("data: " if stream else "") + json.dumps(r) + "\r\n\r\n").encode()
        )


with (
    ThreadingHTTPServer((ip, 0), Handler) as server,
    ThreadingHTTPServer((ip, 0), Handler) as other,
    tempfile.TemporaryDirectory(dir=Path.home() if mac else "/var/tmp") as tmp,
):
    threading.Thread(target=server.serve_forever, daemon=True).start()
    root = Path(tmp).resolve()
    home = root / "home"
    work = root / "project"
    work.mkdir()
    folder = home / ".gemini/antigravity-cli"
    folder.mkdir(parents=True)
    (folder / "settings.json").write_text('{"modelProvider":"gemini"}')
    env = dict(
        HOME=str(home),
        PATH=str(root / "bin") + ":/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
        TERM="xterm-256color",
        GEMINI_API_KEY="fixture-only",
        GOOGLE_GEMINI_BASE_URL=f"http://{ip}:{server.server_port}",
        TCLAUDE_EXPERIMENTAL_HARNESSES="agy",
        TMUX_TMPDIR=str(root),
        LANG="C.UTF-8",
    )
    if mac:
        env["TMPDIR"] = os.environ["TMPDIR"]
        env["PATH"] += ":/opt/homebrew/bin"
    (root / "bin").mkdir()
    for name, binary in zip(("tclaude", "agy"), sys.argv[1:], strict=True):
        (root / "bin" / name).symlink_to(Path(binary).resolve(strict=True))
    (root / "hidden").mkdir()
    (root / "hidden/marker").write_text("fixture")
    (work / "probe.sh").write_text(f"""#!/bin/bash
cd {work}
echo started >> $1-log
! cat {root}/hidden/marker >/dev/null 2>&1 && echo hidden >> $1-log
if ! touch {root}/forbidden 2>/dev/null; then echo readonly >> $1-log; fi
if [ "$(uname)" = Linux ]; then
timeout 3 bash -c 'echo > /dev/tcp/{ip}/{server.server_port}' && echo ok >> $1-log
if ! timeout 3 bash -c 'echo > /dev/tcp/{ip}/{other.server_port}' 2>/dev/null; then echo blocked >> $1-log; fi
fi
echo '{{}}'
""")
    a = work / ".agents"
    a.mkdir()
    (a / "hooks.json").write_text(
        json.dumps(
            {
                "fixture": {
                    "PreToolUse": [
                        {
                            "matcher": "run_command",
                            "hooks": [
                                {
                                    "type": "command",
                                    "command": f"bash {work}/probe.sh hook",
                                    "timeout": 8,
                                }
                            ],
                        }
                    ]
                }
            }
        )
    )
    (a / "mcp_config.json").write_text(
        json.dumps(
            {
                "mcpServers": {
                    "fixture": {
                        "command": "/bin/bash",
                        "args": [str(work / "probe.sh"), "mcp"],
                    }
                }
            }
        )
    )

    def run(*args, check=True):
        p = sp.run(args, env=env, cwd=work, capture_output=True, timeout=75, text=True)
        if check and p.returncode:
            raise Exception(p.stderr[-920:], p.stdout[-430:])

        return p.stdout.strip()

    def tm(*args):
        return run("tmux", "-L", "tclaude", *args, check=False)

    def wait(check, limit=22):
        end = time.monotonic() + limit
        while time.monotonic() < end:
            val = check()
            if val:
                return val
            time.sleep(0.15)
        raise RuntimeError("wait expired")

    def pane():
        return tm("capture-pane", "-pt", label)

    def see(s):
        wait(lambda: s in pane())

    def key(*k):
        tm("send-keys", "-t", label, *k)

    log = root / "daemon.log"
    label = "none"
    with log.open("w") as f:
        proc = sp.Popen(
            ["tclaude", "agentd", "serve", "--no-tray", "--print-human-token=always"],
            env=env,
            cwd=work,
            stdout=f,
            stderr=sp.STDOUT,
        )
    try:
        tm("new", "-ds", "sentinel")
        env["TCLAUDE_HUMAN_TOKEN"] = wait(
            lambda: re.search(r"tclo_[a-zA-Z0-9_-]{43}", log.read_text())
        )[0]
        run("tclaude", "agent", "groups", "create", "lab")
        profile = root / "profile.json"
        profile.write_text(
            json.dumps(
                dict(
                    name="packet",
                    filesystem_root="separate",
                    filesystem=[dict(path=str(home / ".gemini/config"), access="read")],
                    unix_sockets=dict(mode="closed"),
                    network=dict(
                        mode="list",
                        engine="packet",
                        allow=[dict(cidr=ip + "/32", ports=[server.server_port])],
                    ),
                )
            )
        )
        if mac:
            profile.write_text(
                json.dumps(
                    dict(
                        name="packet",
                        filesystem=[dict(path=str(root / "hidden"), access="deny")],
                    )
                )
            )
        run("tclaude", "agent", "sandbox-profiles", "create", "--file", str(profile))

        label = "bootstrap"
        for path in a.iterdir():
            path.rename(root / path.name)
        tm("new", "-ds", label, "agy --no-server")
        see("[Next]")
        key("Enter")
        see("Privacy Policy")
        key("Down", "Right", "Enter")
        see("Yes, I trust this folder")
        key("Enter")
        wait(lambda: "trust this folder" not in pane() and "Gemini" in pane())

        for path in (root / "hooks.json", root / "mcp_config.json"):
            path.rename(a / path.name)
        tm("kill-session", "-t", label)
        run(
            "tclaude",
            "agent",
            "spawn",
            "lab",
            "-C",
            str(work),
            "--harness",
            "agy",
            "--model",
            "gemini-4-carbon",
            "--sandbox-impl",
            "tclaude-layer",
            "--name",
            "probe",
            "--sandbox-profile",
            "packet",
            "--initial-message",
            "first-123",
        )
        wait(lambda: "spwn-" in tm("list-sessions", "-F", "#S"), 8)
        label = next(
            name
            for name in tm("list-sessions", "-F", "#S").splitlines()
            if name.startswith("spwn-")
        )
        see("Yes, run command")
        key("Enter")
        see("TEST-PONG")

        def verify():
            for source in ("tool", "hook", "mcp"):
                result = work / (source + "-log")
                wait(
                    lambda: (
                        result.exists()
                        and ("readonly" if mac else "blocked") in result.read_text()
                    )
                )
                lines = result.read_text().splitlines()
                assert lines == ["started", "hidden", "readonly"] + (
                    [] if mac else ["ok", "blocked"]
                ), (
                    source,
                    lines,
                )
                result.unlink()
            assert not (root / "forbidden").exists()

        verify()
        stopped = run("tclaude", "agent", "stop", "probe").split(":")[0]
        assert run("tclaude", "agent", "resume", "probe").startswith(
            stopped + ": resumed"
        )
        label = wait(
            lambda: next(
                (
                    n
                    for n in tm("list-sessions", "-F", "#S").splitlines()
                    if n not in ("sentinel", "__tclaude-control")
                ),
                None,
            )
        )
        see("TEST-PONG")
        key("again-223", "Enter")
        see("Yes, run command")
        key("Enter")
        wait(lambda: len(events) >= 4, 24)
        verify()
        print("PASS fresh and resumed tool, hook and MCP filesystem rules")
        if not mac:
            # Host networking previously ran ACP without the supervising relay.
            # A failed handshake must release the sandboxed process's file lock
            # even if it ignores EOF and keeps running in its own session.
            import fcntl

            fake = root / "bin/agy"
            fake.unlink()
            fake.write_text("""#!/bin/bash
    if [[ $1 == --version ]]; then echo 1.6.7; exit; fi
    [[ $1 == acp ]] || exit 1
    exec 8>held
    flock -x 8 || exit 1
    read -r request
    echo '{"jsonrpc":"2.0","id":1,"error":{"code":-32002}}'
    exec sleep 30
    """)
            fake.chmod(0o700)
            failed = sp.run(
                [
                    "tclaude",
                    "session",
                    "new",
                    "-d",
                    "--harness",
                    "agy",
                    "--sandbox-impl",
                    "tclaude-layer",
                ],
                cwd=work,
                env=env,
                text=True,
                capture_output=True,
                timeout=25,
            )
            assert failed.returncode and "initialize" in failed.stderr, failed.stderr
            with (work / "held").open() as lock:

                def released():
                    try:
                        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                        return True
                    except BlockingIOError:
                        return False

                wait(released, 3)
            print("PASS setup stopped after a failed handshake")
    except Exception:
        print("Last screen", label, pane()[-660:])
        for f in work.glob("*-log"):
            print(f.name, f.read_text()[-160:])
        raise
    finally:
        tm("kill-server")
        proc.terminate()
        try:
            proc.wait(timeout=10)
        except sp.TimeoutExpired:
            proc.kill()
            proc.wait()
