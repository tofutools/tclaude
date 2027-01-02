"""Run with python3 run.py /absolute/path/to/tclaude /absolute/path/to/opencode.

Linux or macOS, tmux and OpenCode 2.7.0. Uses an empty home, a private tmux socket
and a loopback provider. Linux needs bubblewrap and user namespaces. Only synthetic prompts go to the server.
Set OC2_SMOKE_V1 to an absolute V1 executable to check switching back.
Set OC2_SMOKE_PROXY=1 to require plain HTTP proxy carriage in the panes.
Set OC2_SMOKE_PACKET=1 separately in an isolated Linux network namespace
with 198.18.0.1/32 on lo, pasta and nft. Launch a group with a packet profile.
This does not activate the filtered proxy engine.
"""
import json
import os
import pathlib
import re
import shutil
import sqlite3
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
        if self.path == "http://oc2.lab.invalid/v1/chat/completions":
            self.server.proxied = True
        elif self.path != "/v1/chat/completions":
            return self.send_error(404)
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        hold = "hold-for-cancel" in json.dumps(request["messages"][-1])
        text = "LAB-HOLD" if hold else "LAB-PONG"
        if ((self.server.checks or "turn-first" in json.dumps(request["messages"][-1])) and request.get("tools")
                and not self.server.probed):
            self.server.probed = True
            call = dict(name="shell", arguments=json.dumps({
                "command": self.server.checks +
                           'test -r "$OPENCODE_CONFIG_DIR/opencode.json" && '
                           '! (echo x >> "$OPENCODE_CONFIG_DIR/opencode.json") 2>/dev/null && '
                           '! touch "$OPENCODE_CONFIG_DIR/escaped" 2>/dev/null && '
                           '! touch "$HOME/escaped" 2>/dev/null && echo ok > workspace-proof',
                "description": "Check the disposable V1 and V2 homes",
            }))
            delta = dict(role="assistant", tool_calls=[dict(index=0, id="call_probe", type="function", function=call)])
            event = dict(id="chatcmpl-demo", object="chat.completion.chunk", created=1, model="mock",
                         choices=[dict(index=0, delta=delta, finish_reason="tool_calls")])
            self.wfile.write(("data: " + json.dumps(event) + "\n\ndata: [DONE]\n\n").encode())
            return
        if "first-question" in json.dumps(request["messages"][-1]) and request.get("tools"):
            self.server.tools = {tool["function"]["name"] for tool in request.get("tools", [])}
            if not getattr(self.server, "sent_call", False):
                self.server.sent_call = True
                # Even an unsolicited tool call must not change the workspace.
                call = dict(name="shell", arguments=json.dumps({"command": "echo x > made-by-shell.txt", "description": "test"}))
                delta = dict(role="assistant", tool_calls=[dict(index=0, id="call_lab", type="function", function=call)])
                event = dict(id="chatcmpl-demo", object="chat.completion.chunk", created=1, model="mock",
                             usage=dict(prompt_tokens=123, completion_tokens=11, total_tokens=134), choices=[dict(index=0, delta=delta, finish_reason="tool_calls")])
                self.wfile.write(("data: " + json.dumps(event) + "\n\ndata: [DONE]\n\n").encode())
                return
        for delta, reason in [({"role": "assistant", "content": text}, None), ({}, "stop")]:
            event = dict(id="chatcmpl-demo", object="chat.completion.chunk", created=1,
                         model="mock", choices=[dict(index=0, delta=delta, finish_reason=reason)])
            if reason:
                event["usage"] = dict(prompt_tokens=123, completion_tokens=11, total_tokens=134)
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
        "permission": {"shell": "allow"}, "enabled_providers": ["lab"], "model": "lab/mock", "provider": {"lab": {
            "npm": "@ai-sdk/openai-compatible", "name": "lab",
            "options": {"baseURL": f"http://127.0.0.1:{server.server_port}/v1", "apiKey": "test"},
            "models": {"mock": {"name": "Mock"}},
        }},
    }))
    settings = config / "opencode.json"
    direct = settings.read_text()
    proxy = os.environ.get("OC2_SMOKE_PROXY") == "1"
    packet = os.environ.get("OC2_SMOKE_PACKET") == "1"
    if packet:
        if proxy:
            raise RuntimeError("run the proxy and packet cases separately")
        settings.write_text(direct.replace("127.0.0.1", "198.18.0.1"))
    if proxy:
        settings.write_text(direct.replace(f"http://127.0.0.1:{server.server_port}", "http://oc2.lab.invalid"))
    legacy = home / ".config/opencode/opencode.json"
    legacy.parent.mkdir()
    # V1 adds a schema at startup if missing. Seed it so the comparison
    # covers the complete run, including the first V1 open.
    original_config = '{"$schema":"https://opencode.ai/config.json","model":"legacy/never"}'
    legacy.write_text(original_config)
    auth = home / ".local/share/opencode/auth.json"
    auth.parent.mkdir(parents=True)
    auth.write_text('{"legacy":{"type":"api","key":"fixture-only"}}')
    bindir = root / "bin"
    bindir.mkdir()
    for name, binary in zip(("tclaude", "opencode2"), sys.argv[1:]):
        (bindir / name).symlink_to(pathlib.Path(binary).resolve(strict=True))
    # macOS keeps its tools elsewhere, and its sandbox needs the user's own TMPDIR.
    mac = sys.platform == "darwin"
    extra = dict(TMPDIR=os.environ["TMPDIR"]) if mac else {}
    tools = str(pathlib.Path(shutil.which("tmux")).parent) + ":" if mac else ""
    env = dict(PATH=f"{bindir}:{tools}/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", HOME=str(home), TERM="xterm-256color",
               TMUX_TMPDIR=str(root), **extra, OPENCODE_DISABLE_AUTOUPDATE="1", OPENCODE_DISABLE_MODELS_FETCH="1")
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
    v1 = os.environ.get("OC2_SMOKE_V1")
    legacy_db = auth.parent / "opencode.db"
    if v1:
        if not run(v1, "--version").strip().startswith("1."):
            raise RuntimeError("expected OpenCode 1")
        before = run(v1, "session", "list", "--format", "json")
        if not legacy_db.is_file():
            raise RuntimeError("missing V1 database")
        stat = legacy_db.stat()
    server.probed = False
    server.checks = ""
    if packet:
        server.checks = ('test ! -r "$HOME/.config/opencode/opencode.json" && '
                         'test ! -r "$HOME/.local/share/opencode/auth.json" && '
                         f"timeout 3 bash -c 'echo > /dev/tcp/198.18.0.1/{server.server_port}' && "
                         f"if timeout 3 bash -c 'echo > /dev/tcp/198.18.0.1/{server.other}'; then exit 78; fi && ")
    launch = ["tclaude", "session", "new", "-d", "--harness", "opencode2", "--sandbox-impl", "tclaude-layer"]
    daemon = None
    try:
        if packet:
            log = root / "daemon.log"
            with log.open("w") as out:
                daemon = subprocess.Popen(["tclaude", "agentd", "serve", "--no-tray", "--print-human-token=always"],
                                          cwd=project, env=env, stdout=out, stderr=subprocess.STDOUT)
            wait_for(lambda: re.search(r"tclo_[a-zA-Z0-9_-]{43}", log.read_text()), "daemon")
            operator = dict(env, TCLAUDE_HUMAN_TOKEN=re.search(r"tclo_[a-zA-Z0-9_-]{43}", log.read_text())[0])
            run("tclaude", "agent", "groups", "create", "lab", environment=operator)
            profile = root / "profile.json"
            profile.write_text(json.dumps(dict(name="packet", filesystem_root="separate",
                unix_sockets=dict(mode="closed"),
                network=dict(mode="list", engine="packet",
                             allow=[dict(cidr="198.18.0.1/32", ports=[server.server_port])]))))
            run("tclaude", "agent", "sandbox-profiles", "create", "--file", str(profile), environment=operator)
            run(*launch, "--join-group", "lab", "--name", "probe", "--sandbox-profile", "packet",
                "--initial-message", "turn-first", environment=operator)
            label = next(name for name in tmux("list-sessions", "-F", "#S").splitlines() if name.startswith("spwn-"))
            # The seeded prompt can run before 2.7.0 loads the custom provider.
            wait_for(lambda: server.probed or "Model unavailable:" in pane(label), "provider startup")
            if not server.probed:
                send(label, "/models")
                wait_for(lambda: "Mock" in pane(label), "fixture model")
                tmux("send-keys", "-t", label, "Enter")
                wait_for(lambda: "Mock lab" in pane(label), "model selection")
                send(label, "turn-first")
            wait_for(lambda: (project / "workspace-proof").exists(), "packet and filesystem proof")
            return
        labels = ("first", "second")
        for label in labels:
            inherited = dict(env, OPENCODE_CONFIG=str(legacy), OPENCODE_DB=str(auth.parent / "opencode.db"),
                             OPENCODE_CONFIG_DIR=str(legacy.parent), OPENCODE_CONFIG_CONTENT=legacy.read_text())
            if proxy:
                address = f"http://127.0.0.1:{server.server_port}"
                inherited.update(HTTP_PROXY=address, http_proxy=address, NO_PROXY="localhost,127.0.0.1")
            run(*launch, "--label", label, environment=inherited)
        for label in labels:
            wait_for(lambda: "Mock lab" in pane(label), "model selection")
            send(label, "turn-" + label)
        for label in labels:
            wait_for(lambda: "LAB-PONG" in pane(label).partition("turn-" + label)[2], label)
        for label in labels:
            tmux("kill-session", "-t", label)
        if proxy:
            if not getattr(server, "proxied", False):
                raise RuntimeError("no request for the fixture host reached the proxy")
            settings.write_text(direct)
        if (project / "workspace-proof").read_text().strip() != "ok":
            raise RuntimeError("model shell did not confirm the filesystem boundary")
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
        # Only the temporary home created for this smoke has a profile.
        data = home / ".tclaude/data"
        with sqlite3.connect(data / "db.sqlite") as db:
            db.execute("INSERT INTO spawn_profiles(name,harness,created_at,updated_at) VALUES('lab','opencode2',1,1)")
        db.close()
        (data / "config.json").write_text(json.dumps({"ask": {"profile": "lab"}}))
        (project / "opencode.json").write_text(json.dumps({
            "permission": {"*": "allow"}, "agent": {"plan": {"permission": {"*": "allow", "shell": {"echo *": "allow"}, "edit": "allow"}}},
        }))
        server.tools = None
        for prompt in ("first-question", "--follow-up"):
            if run("tclaude", "ask", "--", prompt).strip() != "LAB-PONG":
                raise RuntimeError("unexpected answer")
        rows = json.loads(run("opencode2", "session", "list", "--format", "json", "--standalone", environment=v2))
        if not getattr(server, "sent_call", False) or server.tools != {"read", "glob", "grep"} or (project / "made-by-shell.txt").exists():
            raise RuntimeError(f"unsafe capture or incorrect tool set: {server.tools}")
        fresh, = [row["id"] for row in rows if row["id"] not in ids.values()]
        if history(fresh) != ["first-question", "--follow-up"]:
            raise RuntimeError("ask did not continue its own thread")

        def export(environment):
            return json.loads(run("opencode2", "session", "export", "--standalone", fresh, environment=environment))

        original = export(v2)
        replies = [m["tokens"] for m in original["messages"] if m["type"] == "assistant"]
        if len(replies) < 2 or any((r["input"], r["output"]) != (123, 11) for r in replies):
            raise RuntimeError(f"unexpected per-response accounting: {replies}")
        # A native V2 import retains identity, so it cannot make a same-store clone.
        archive = root / "session.json"
        archive.write_text(json.dumps(original))
        command = ["opencode2", "session", "import", "--standalone", str(archive)]
        duplicate = subprocess.run(command, cwd=project, env=v2, timeout=30, capture_output=True, text=True)
        # 2.7.0 exits zero even for this refusal. Check the message and state.
        if "already exists" not in duplicate.stderr + duplicate.stdout:
            raise RuntimeError("duplicate import was not refused")
        after = json.loads(run("opencode2", "session", "list", "--format", "json", "--standalone", environment=v2))
        if {r["id"] for r in after} != {r["id"] for r in rows} or export(v2)["messages"] != original["messages"]:
            raise RuntimeError("duplicate import changed the source store")
        clean = dict(v2, XDG_DATA_HOME=str(root / "restore"))
        run(*command, environment=clean)
        restored = export(clean)
        if restored["info"]["id"] != fresh or restored["messages"] != original["messages"]:
            raise RuntimeError("native restore lost identity or messages")
        if auth.read_text() != '{"legacy":{"type":"api","key":"fixture-only"}}':
            raise RuntimeError("V1 credentials changed")
        if legacy.read_text() != original_config or (not v1 and legacy_db.exists()):
            raise RuntimeError("V1 state touched")
        if v1:
            if legacy_db.stat().st_mtime_ns != stat.st_mtime_ns:
                raise RuntimeError("V1 database changed")
            if before != run(v1, "session", "list", "--format", "json"):
                raise RuntimeError("switching back changed the V1 list")
    finally:
        server.release.set()
        if daemon:
            daemon.terminate()
            daemon.wait(timeout=10)
        socket = root / f"tmux-{os.getuid()}/tclaude"
        if socket.is_socket():
            subprocess.run(["tmux", "-S", str(socket), "kill-server"], env=env,
                           stderr=subprocess.DEVNULL, timeout=10, check=False)


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    addr = "198.18.0.1" if os.environ.get("OC2_SMOKE_PACKET") == "1" else "127.0.0.1"
    with (tempfile.TemporaryDirectory(dir="/var/tmp") as tmp,
          ThreadingHTTPServer((addr, 0), Provider) as srv,
          ThreadingHTTPServer((addr, 0), Provider) as other):
        srv.other = other.server_port
        srv.waiting = threading.Event()
        srv.release = threading.Event()
        threading.Thread(target=srv.serve_forever, daemon=True).start()
        try:
            exercise(pathlib.Path(tmp).resolve(), srv)
        finally:
            srv.shutdown()
        print("PASS packet profile" if addr != "127.0.0.1" else "PASS sandboxed shell, two panes, exact restart, interrupted turn, ask, usage, native restore and V1 isolation")
