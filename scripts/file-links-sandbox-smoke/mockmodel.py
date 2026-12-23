#!/usr/bin/env python3
"""A stand-in for the Anthropic Messages API that makes Claude Code run one
command: the first request that offers a Bash tool gets a call to it, every
other request a short text. Usage: mockmodel.py <port> <command>"""
import json
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT, COMMAND = int(sys.argv[1]), sys.argv[2]
lock, asked = threading.Lock(), False


class Handler(BaseHTTPRequestHandler):
    def answer(self, body, kind="application/json"):
        self.send_response(200)
        self.send_header("content-type", kind)
        self.send_header("content-length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_HEAD(self):
        self.answer(b"")

    def do_GET(self):
        self.answer(b'{"data": [], "has_more": false}')

    def do_POST(self):
        global asked
        request = json.loads(self.rfile.read(int(self.headers.get("content-length") or 0)) or b"{}")
        if "count_tokens" in self.path:
            return self.answer(b'{"input_tokens": 42}')
        if not self.path.startswith("/v1/messages"):
            return self.answer(b"{}")
        has_bash = any(t.get("name") == "Bash" for t in request.get("tools") or [])
        with lock:
            run, asked = has_bash and not asked, asked or has_bash
        if run:
            print("asked for the command", flush=True)
            start = {"type": "tool_use", "id": "toolu_smoke", "name": "Bash", "input": {}}
            delta = {"type": "input_json_delta", "partial_json": json.dumps(
                {"command": COMMAND, "description": "Run the probe", "timeout": 120000})}
            content, stop = [{**start, "input": {"command": COMMAND}}], "tool_use"
        else:
            start, delta = {"type": "text", "text": ""}, {"type": "text_delta", "text": "Done."}
            content, stop = [{"type": "text", "text": "Done."}], "end_turn"
        message = {"id": "msg_smoke", "type": "message", "role": "assistant", "content": [],
                   "model": request.get("model", "mock"), "stop_reason": None, "stop_sequence": None,
                   "usage": {"input_tokens": 10, "output_tokens": 1}}
        if not request.get("stream"):
            return self.answer(json.dumps({**message, "content": content, "stop_reason": stop}).encode())
        events = [
            {"type": "message_start", "message": message},
            {"type": "content_block_start", "index": 0, "content_block": start},
            {"type": "content_block_delta", "index": 0, "delta": delta},
            {"type": "content_block_stop", "index": 0},
            {"type": "message_delta", "delta": {"stop_reason": stop, "stop_sequence": None},
             "usage": {"output_tokens": 12}},
            {"type": "message_stop"},
        ]
        self.answer("".join(f"event: {e['type']}\ndata: {json.dumps(e)}\n\n" for e in events).encode(),
                    "text/event-stream")


ThreadingHTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
