"""Run with python3 run.py /absolute/path/to/tclaude /absolute/path/to/opencode.

Linux, tmux and OpenCode 2.7.0. Uses an empty home, a private tmux socket
and a loopback provider. Only synthetic prompts go to the server.
"""
import json
import os
import pathlib
import subprocess
import sys
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class Provider(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        if self.path != "/v1/chat/completions":
            return self.send_error(404)
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        hold = "hold-for-cancel" in json.dumps(request["messages"][-1])
        text = "LAB-HOLD" if hold else "LAB-PONG"
        for delta, reason in [({"role": "assistant", "content": text}, None), ({}, "stop")]:
            event = dict(id="chatcmpl-demo", object="chat.completion.chunk", created=1,
                         model="mock", choices=[dict(index=0, delta=delta, finish_reason=reason)])
            self.wfile.write(("data: " + json.dumps(event) + "\n\n").encode())
            if hold:
                self.wfile.flush()
                self.server.waiting.set()
                self.server.release.wait(45)
                return
        self.wfile.write(b"data: [DONE]\n\n")


def wait_for(predicate, description):
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        if predicate():
            return
        time.sleep(0.1)
    raise RuntimeError("timeout waiting for " + description)


def exercise(root, server):
    home = root / "home"
    project = root / "project"
    project.mkdir()
    config = home / ".config/tclaude-opencode2/opencode"
    config.mkdir(parents=True)
    (config / "opencode.json").write_text(json.dumps({
        "enabled_providers": ["lab"], "model": "lab/mock", "provider": {"lab": {
            "npm": "@ai-sdk/openai-compatible", "name": "lab",
            "options": {"baseURL": f"http://127.0.0.1:{server.server_port}/v1", "apiKey": "test"},
            "models": {"mock": {"name": "Mock"}},
        }},
    }))
    legacy = home / ".config/opencode/opencode.json"
    legacy.parent.mkdir()
    legacy.write_text('{"model":"legacy/never"}')
    bindir = root / "bin"
    bindir.mkdir()
    for name, binary in zip(("tclaude", "opencode2"), sys.argv[1:]):
        (bindir / name).symlink_to(pathlib.Path(binary).resolve(strict=True))
    env = dict(PATH=f"{bindir}:/usr/local/bin:/usr/bin:/bin", HOME=str(home), TERM="xterm-256color",
               TMUX_TMPDIR=str(root), OPENCODE_DISABLE_AUTOUPDATE="1", OPENCODE_DISABLE_MODELS_FETCH="1")
    v2 = dict(env, OPENCODE_CONFIG_DIR=str(config), XDG_DATA_HOME=str(home / ".local/share/tclaude-opencode2"),
              XDG_STATE_HOME=str(home / ".local/state/tclaude-opencode2"))

    def run(*args, environment=env, check=True):
        return subprocess.run(args, cwd=project, env=environment, timeout=30, check=check,
                              stdout=subprocess.PIPE, text=True).stdout

    def tmux(*args, **kwargs):
        return run("tmux", "-L", "tclaude", *args, **kwargs)

    def pane(name):
        return tmux("capture-pane", "-p", "-t", name)

    def send(name, text):
        tmux("send-keys", "-t", name, "-l", text)
        tmux("send-keys", "-t", name, "Enter")

    def history(identity):
        session = json.loads(run("opencode2", "session", "export", "--standalone", identity, environment=v2))
        if session["info"]["id"] != identity:
            raise RuntimeError("unexpected conversation")
        return [m["text"] for m in session["messages"] if m["type"] == "user"]

    if run("opencode2", "--version").strip() != "opencode v2.7.0":
        raise RuntimeError("use OpenCode 2.7.0")
    launch = ["tclaude", "session", "new", "-d", "--harness", "opencode2", "--sandbox-impl", "off"]
    try:
        labels = ("first", "second")
        for label in labels:
            run(*launch, "--label", label)
        for label in labels:
            wait_for(lambda: "Mock lab" in pane(label), "model selection")
            send(label, "turn-" + label)
        for label in labels:
            wait_for(lambda: "LAB-PONG" in pane(label), label)
        for label in labels:
            tmux("kill-session", "-t", label)
        rows = json.loads(run("opencode2", "session", "list", "--format", "json", "--standalone", environment=v2))
        ids = {tuple(history(row["id"])): row["id"] for row in rows}
        if len(rows) != 2 or set(ids) != {("turn-first",), ("turn-second",)}:
            raise RuntimeError("mixed or missing first turns")
        target = ids[("turn-first",)]
        run(*launch, "--resume", target)
        label = tmux("list-sessions", "-F", "#S").strip()
        wait_for(lambda: "turn-first" in pane(label) and "Mock lab" in pane(label), "restored session")
        send(label, "hold-for-cancel")
        if not server.waiting.wait(20):
            raise RuntimeError("model did not receive turn")
        wait_for(lambda: "LAB-HOLD" in pane(label), "stream")
        tmux("send-keys", "-t", label, "Escape")
        wait_for(lambda: "again to interrupt" in pane(label).lower(), "armed interrupt")
        tmux("send-keys", "-t", label, "Escape")
        wait_for(lambda: "interrupted" in pane(label).lower(), "interrupted turn")
        server.release.set()
        send(label, "after-cancel")
        wait_for(lambda: "LAB-PONG" in pane(label).partition("after-cancel")[2], "reply after cancellation")
        tmux("kill-session", "-t", label)
        if history(target) != ["turn-first", "hold-for-cancel", "after-cancel"]:
            raise RuntimeError("wrong transcript after resume")
        if history(ids[("turn-second",)]) != ["turn-second"]:
            raise RuntimeError("unrelated transcript changed")
        if legacy.read_text() != '{"model":"legacy/never"}' or (home / ".local/share/opencode/opencode.db").exists():
            raise RuntimeError("V1 state touched")
    finally:
        server.release.set()
        socket = root / f"tmux-{os.getuid()}/tclaude"
        if socket.is_socket():
            subprocess.run(["tmux", "-S", str(socket), "kill-server"], env=env,
                           stderr=subprocess.DEVNULL, timeout=10, check=False)


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    with tempfile.TemporaryDirectory(dir="/tmp") as tmp, ThreadingHTTPServer(("127.0.0.1", 0), Provider) as srv:
        srv.waiting = threading.Event()
        srv.release = threading.Event()
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        try:
            exercise(pathlib.Path(tmp), srv)
        finally:
            srv.shutdown()
        print("PASS two panes, exact restart, interrupted turn and V1 isolation")
