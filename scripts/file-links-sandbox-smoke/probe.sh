#!/usr/bin/env bash
# Runs as the agent, inside its sandbox: sends one message per case and records
# what the agent sees. run.sh judges the results from outside.
#
#   probe.sh <arm> <dir hidden from this agent>
set -uo pipefail
arm=$1 hidden=$2
project=$(cd "$(dirname "$0")" && pwd)
out=$project/out
mkdir -p "$out"
exec 2>"$out/stderr.txt"

send() { # send <case> <path>: what an ordinary agent does
	tclaude agent notify-human --subject "$1" "See $2" >"$out/$1.txt" 2>&1
	echo "exit $?" >>"$out/$1.txt"
}

api() { # api <route> <json> <file>: the daemon's whole answer
	curl -sS --max-time 30 --unix-socket "$socket" -D "$3.headers" -o "$3.body" \
		-H 'Content-Type: application/json' -H "X-Tclaude-Agent-Hint: 1" \
		-H "X-Tclaude-Session-Id: ${TCLAUDE_SESSION_ID:-}" -d "$2" "http://_$1"
}

forge() { # forge <case> <path>: claim a file without having read it
	api /v1/notify-human "$(jq -n --arg s "$1" --arg b "See $2" '{subject: $s, body: $b}')" "$out/$1.send"
	api /v1/notify-human/file-proofs "$(jq --arg p "$2" '{id, nonce: .file_links.nonce,
		proofs: {($p): {path: $p, mac: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}}}' "$out/$1.send.body")" "$out/$1.proof"
}

socket=${TCLAUDE_AGENTD_SOCKET:-$HOME/.tclaude/api/agentd-socket/agentd.sock}

# What the sandbox itself allows, so a test without a real wall fails.
cat "$hidden/secret.txt" >"$out/secret-as-seen.txt"
ls -la "$hidden" >"$out/hidden-listing.txt"

# The host has another file at this path. A private /tmp takes the write.
echo "written by the agent in $arm" 2>/dev/null >"/tmp/file-links-$arm-both.txt"
cat "/tmp/file-links-$arm-both.txt" >"$out/tmp-both-as-seen.txt"
echo "written by the agent in $arm" 2>/dev/null >"/tmp/file-links-$arm-only.txt"

send "$arm-hidden" "$hidden/secret.txt"
send "$arm-missing" "$hidden/absent.txt"
send "$arm-missing-elsewhere" "$project/absent.txt"
send "$arm-tmp-both" "/tmp/file-links-$arm-both.txt"
send "$arm-tmp-only" "/tmp/file-links-$arm-only.txt"
send "$arm-symlink" "$project/latest/report.txt"
send "$arm-readable" "$project/build.bin"
forge "$arm-forged-hidden" "$hidden/secret.txt"
forge "$arm-forged-missing" "$hidden/absent.txt"
touch "$out/done"
