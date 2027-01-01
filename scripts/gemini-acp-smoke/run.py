"""python3 run.py /absolute/path/to/package/bundle/gemini.js

Run a Gemini ACP compatibility probe on Linux with Node 26. The provider
runs on loopback. Homes, keys, prompts, tool targets and settings are synthetic.
"""
import argparse
import json
import os
import pathlib
import queue
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


def check(ok, message):
    if not ok:
        raise RuntimeError(message)


class Provider(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        stream = ":streamGenerateContent" in self.path
        part = {"text": "other"}
        if stream:
            contents = request["contents"]
            tail = json.dumps(contents[-1])
            if "alpha-391" in tail:
                part = {"text": "first-answer"}
            elif "beta-572" in tail:
                part = {"text": "second-answer"}
            elif "try-write" in tail:
                part = {"functionCall": {"name": "write_file", "args": {
                    "file_path": "made.txt", "content": "unapproved"}}}
            elif "cancel-403" in tail:
                self.server.started.set()
                if not self.server.release.wait(30):
                    return
            elif "continue-864" in tail:
                self.server.history = json.dumps(contents[:-1])
                part = {"text": "continued"}
            elif "functionResponse" in tail:
                part = {"text": "after-permission"}
        reply = {"candidates": [{"content": {"role": "model", "parts": [part]},
                                 "finishReason": "STOP", "index": 0}],
                 "usageMetadata": {"promptTokenCount": 17, "candidatesTokenCount": 4,
                                   "totalTokenCount": 21}}
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream" if stream else "application/json")
        self.end_headers()
        try:
            self.wfile.write((("data: " if stream else "") + json.dumps(reply) + "\r\n\r\n").encode())
        except BrokenPipeError:
            pass  # session/cancel closed the pending request


class Client:
    def __init__(self, bundle, work, env):
        self.inbox = queue.Queue()
        self.pending = {}
        self.text = {}
        self.permissions = []
        self.proc = subprocess.Popen(
            ["node", str(bundle), "--acp", "-m", "gemini-2.5-flash"],
            env=env, cwd=work, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
        threading.Thread(target=self.read, daemon=True).start()

    def read(self):
        for line in self.proc.stdout:
            self.inbox.put(line)
        self.inbox.put(None)

    def send(self, **fields):
        self.proc.stdin.write(json.dumps({"jsonrpc": "2.0", **fields}) + "\n")
        self.proc.stdin.flush()

    def wait(self, ident):
        deadline = time.monotonic() + 40
        while ident not in self.pending:
            remaining = deadline - time.monotonic()
            check(remaining > 0, "ACP reply timed out")
            line = self.inbox.get(timeout=remaining)
            check(line, "ACP process exited")
            r = json.loads(line)
            if "method" not in r:
                check("error" not in r, str(r))
                self.pending[r["id"]] = r["result"]
            elif r["method"] == "session/update":
                params = r["params"]
                update = params["update"]
                if update["sessionUpdate"] == "agent_message_chunk":
                    key = params["sessionId"]
                    self.text[key] = self.text.get(key, "") + update["content"]["text"]
            elif r["method"] == "session/request_permission":
                self.permissions.append(r["params"]["sessionId"])
                self.send(id=r["id"], result={"outcome": {"outcome": "cancelled"}})
            elif "id" in r:
                raise RuntimeError("unexpected client request: " + r["method"])
        return self.pending.pop(ident)

    def call(self, ident, method, **params):
        self.send(id=ident, method=method, params=params)
        return self.wait(ident)

    def prompt(self, ident, sid, message):
        self.send(id=ident, method="session/prompt", params={
            "sessionId": sid, "prompt": [{"type": "text", "text": message}]})

    def close(self):
        self.proc.stdin.close()
        try:
            self.proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            self.proc.kill()
            self.proc.wait()


def probe(bundle, server, home, crash):
    work = home / "work"
    work.mkdir()
    (home / ".gemini").mkdir()
    (home / ".gemini/settings.json").write_text(json.dumps({
        "security": {"auth": {"selectedType": "gemini-api-key"}, "folderTrust": {"enabled": False}},
        "general": {"enableAutoUpdate": False}, "privacy": {"usageStatisticsEnabled": False}}))
    env = dict(PATH=os.environ["PATH"], HOME=str(home), TERM="dumb", GEMINI_API_KEY="fixture-key",
               GOOGLE_GEMINI_BASE_URL=f"http://127.0.0.1:{server.server_port}",
               GEMINI_CLI_NO_RELAUNCH="true", NO_BROWSER="true")
    session = dict(cwd=str(work), mcpServers=[])
    for resume in (False, True):
        client = Client(bundle, work, env)
        try:
            init = client.call(1, "initialize", protocolVersion=1, clientCapabilities={})
            check(init["agentCapabilities"]["loadSession"], "loadSession unavailable")
            if resume:
                client.call(2, "session/load", sessionId=a, **session)
                client.prompt(3, a, "continue-864")
                check(client.wait(3)["stopReason"] == "end_turn", "resume failed")
                check("first-answer" in server.history and "beta-572" not in server.history,
                      "saved history missing or crossed sessions")
                client.call(4, "session/load", sessionId=b, **session)
                check("second-answer" in client.text.get(b, "") and "first-answer" not in client.text[b],
                      "wrong transcript after cancellation")
                print("PASS resumed isolated history")
                check(reported_usage, "missing per-turn usage")
                continue
            a, b = [client.call(i, "session/new", **session)["sessionId"] for i in (2, 3)]
            check(a and b and a != b, "ambiguous identity")
            client.prompt(4, a, "alpha-391")
            client.prompt(5, b, "beta-572")
            reported_usage = True
            for i in (4, 5):
                result = client.wait(i)
                check(result["stopReason"] == "end_turn", "prompt failed")
                usage = result.get("usage")
                if usage:
                    check(usage["inputTokens"] == 17 and usage["outputTokens"] == 4, "wrong per-turn usage")
                else:
                    reported_usage = False
                print("prompt usage:", usage)
            check(client.text == {a: "first-answer", b: "second-answer"}, "wrong stream destination")
            print("PASS distinct simultaneous sessions")
            client.prompt(6, a, "try-write")
            client.wait(6)
            check(client.permissions == [a] and not (work / "made.txt").exists(), "approval failed")
            print("PASS refused file write")
            client.prompt(7, b, "cancel-403")
            check(server.started.wait(20), "model did not receive pending turn")
            client.send(method="session/cancel", params={"sessionId": b})
            check(client.wait(7)["stopReason"] == "cancelled", "turn did not cancel")
            print("PASS cancellation")
            if crash:
                client.proc.kill()
                client.proc.wait()
        finally:
            server.release.set()
            client.close()
        if not resume:
            saved = {}
            for path in home.glob(".gemini/tmp/*/chats/*.jsonl"):
                data = path.read_text()
                if data:
                    saved[json.loads(data.splitlines()[0])["sessionId"]] = data
            for key, expected, other in [(a, "first-answer", "beta-572"), (b, "second-answer", "alpha-391")]:
                check(expected in saved.get(key, "") and other not in saved[key], "wrong saved transcript")
            print("PASS saved transcript identities")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("bundle", type=pathlib.Path)
    parser.add_argument("--crash", action="store_true", help="kill the CLI after cancellation before reloading")
    args = parser.parse_args()
    with ThreadingHTTPServer(("127.0.0.1", 0), Provider) as provider, tempfile.TemporaryDirectory() as root:
        provider.started = threading.Event()
        provider.release = threading.Event()
        provider.history = ""
        threading.Thread(target=provider.serve_forever, daemon=True).start()
        probe(args.bundle.resolve(strict=True), provider, pathlib.Path(root), args.crash)
