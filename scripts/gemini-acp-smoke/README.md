# Gemini ACP compatibility probe

Run both commands before adopting a Gemini CLI version for an ACP driver.
Use the unpacked npm package for `@google/gemini-cli` and Node 26 on Linux.

```sh
python3 scripts/gemini-acp-smoke/run.py /path/to/package/bundle/gemini.js
python3 scripts/gemini-acp-smoke/run.py /path/to/package/bundle/gemini.js --crash
```

The probe runs the real CLI with a temporary home, an empty project, a dummy
key and a loopback model. It sends overlapping turns to two sessions in the
same folder, checks their text and token counts, refuses a write and cancels
a pending turn. It checks the saved transcripts and opens each ID in a new
process. The second command kills the first process after cancellation.

Both commands passed on 0.74.1. On 0.62.0, the prompt responses omitted usage
and the fresh process rejected a saved ID even though the transcript had
the matching header and answer. A nonzero exit is intentional on such a CLI.
This manual probe leaves tclaude's terminal driver unchanged.
