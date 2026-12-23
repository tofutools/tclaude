#!/usr/bin/env bash
# File links in notify-human messages, end to end with real sandboxes: an
# isolated agentd, and agents that send messages naming files on disk.
#
#   layer    a shell agent in tclaude's own sandbox (tclaude-layer)
#   builtin  Claude Code in its built-in sandbox (harness-builtin), driven by a
#            scripted model on this machine
#
# For each: a readable file becomes a link that downloads, also through a
# symlink in the project. A file hidden from the agent stays plain, and neither
# the CLI nor the daemon tells it apart from a missing one. A file in a private
# /tmp stays plain.
#
# It needs bwrap, tmux, jq, curl, python3, and for Claude Code socat, rg and
# claude on PATH. Anything missing is a failure: there is no skip path. Run it
# from a plain terminal or CI, not from inside an agent: agentd treats a caller
# with a harness ancestor as that agent.
#
#   scripts/file-links-sandbox-smoke/run.sh [workdir outside /tmp]
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
ROOT=${1:-$(mktemp -d "$HOME/tclaude-file-links.XXXXXX")}
mkdir -p "$ROOT/bin" "$ROOT/node/tmux"
ROOT=$(cd "$ROOT" && pwd -P)
NODE=$ROOT/node
HIDDEN=$NODE/hidden
PORT=18497 MOCK_PORT=18498
JAR=$ROOT/cookies

log() { printf '\n== %s\n' "$*"; }
die() { echo "::error::$*" >&2; exit 1; }

for tool in bwrap tmux jq curl python3 socat rg claude; do
	command -v "$tool" >/dev/null || die "$tool is not installed"
done

node() {
	env -i PATH="$ROOT/bin:$PATH" TERM=xterm-256color LANG=C.UTF-8 SHELL=/bin/bash \
		USER="$(id -un)" LOGNAME="$(id -un)" HOME="$NODE" TMUX_TMPDIR="$NODE/tmux" \
		XDG_CONFIG_HOME="$NODE/.config" XDG_CACHE_HOME="$NODE/.cache" \
		XDG_DATA_HOME="$NODE/.local/share" XDG_STATE_HOME="$NODE/.local/state" \
		ANTHROPIC_BASE_URL="http://127.0.0.1:$MOCK_PORT" ANTHROPIC_API_KEY=sk-ant-smoke-mock-key-0000000000 \
		CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 DISABLE_AUTOUPDATER=1 "$@"
}

PIDS=()
cleanup() {
	local status=$? s
	if ((status != 0)); then
		log "daemon log (tail)"
		grep -v 'applying migration' "$ROOT/agentd.log" | tail -n 60 2>/dev/null || true
		for s in $(node tmux -L tclaude list-sessions -F '#{session_name}' 2>/dev/null); do
			log "pane $s"
			node tmux -L tclaude capture-pane -p -t "$s" 2>/dev/null | grep -v '^$' || true
		done
		for s in "$NODE"/project-*/out/*.txt; do [[ -f $s ]] && { log "$s"; cat "$s"; }; done
	fi
	for s in "${PIDS[@]}"; do kill "$s" 2>/dev/null || true; done
	node tmux -L tclaude kill-server 2>/dev/null || true
	wait 2>/dev/null || true
}
trap cleanup EXIT

wait_for() { # wait_for <seconds> <desc> <cmd...>
	local deadline=$((SECONDS + $1)) desc=$2
	shift 2
	while ((SECONDS < deadline)); do
		if "$@" >/dev/null 2>&1; then return 0; fi
		sleep 0.2
	done
	die "timed out waiting for: $desc"
}

log "building tclaude"
(cd "$REPO" && go build -o "$ROOT/bin/tclaude" .)

mkdir -p "$HIDDEN" "$NODE/.claude"
echo "the operator's secret" >"$HIDDEN/secret.txt"
for arm in layer builtin; do
	project=$NODE/project-$arm
	mkdir -p "$project/runs/1"
	cp "$HERE/probe.sh" "$project/"
	head -c 5000000 /dev/urandom >"$project/build.bin" # past the size that is read whole
	echo "report of $arm" >"$project/runs/1/report.txt"
	ln -s runs/1 "$project/latest"
	echo "the host's own file" >"/tmp/file-links-$arm-both.txt"
	rm -f "/tmp/file-links-$arm-only.txt"
done
# Claude Code's onboarding, key approval and folder trust, answered beforehand.
jq -n --arg p "$NODE/project-builtin" '{hasCompletedOnboarding: true, theme: "dark",
	customApiKeyResponses: {approved: ["-mock-key-0000000000"], rejected: []},
	projects: {($p): {hasTrustDialogAccepted: true}}}' | tee "$NODE/.claude.json" >"$NODE/.claude/.claude.json"

log "starting the model stand-in and an isolated agentd"
python3 "$HERE/mockmodel.py" "$MOCK_PORT" "bash $NODE/project-builtin/probe.sh builtin $HIDDEN" >"$ROOT/model.log" 2>&1 &
PIDS+=($!)
(cd "$NODE" && node tclaude agentd serve --no-tray --persist-operator-token --no-print-human-token \
	--dashboard-port "$PORT" >"$ROOT/agentd.log" 2>&1) &
PIDS+=($!)
wait_for 60 "the operator token" test -s "$NODE/.tclaude/data/operator_token"
wait_for 60 "the agentd socket" test -S "$NODE/.tclaude/api/agentd-socket/agentd.sock"
cd "$NODE"
node tclaude agent permissions grant default human.notify
node tclaude agent groups create smoke

# The operator's browser.
URL=$(node tclaude agent dashboard --print | grep -o 'http[^ ]*' | head -1)
curl -sSL -c "$JAR" -b "$JAR" -o /dev/null "$URL"
BASE=http://127.0.0.1:$PORT
get() { curl -sSf -H "Origin: $BASE" -b "$JAR" "$@"; }
messages() { get "$BASE/api/mailbox?id=human&page_size=100"; }
messages >/dev/null || die "the dashboard login failed"

log "layer: a shell agent in tclaude's sandbox"
node tclaude agent spawn smoke --name layer --harness shell --sandbox-impl tclaude-layer \
	-C "$NODE/project-layer" --sandbox-deny "$HIDDEN"
pane=$(node tmux -L tclaude list-sessions -F '#{session_name}' | head -1)
[[ -n $pane ]] || die "the shell agent has no pane"
node tmux -L tclaude send-keys -t "$pane" "bash $NODE/project-layer/probe.sh layer $HIDDEN" Enter
wait_for 90 "the shell agent's probe" test -e "$NODE/project-layer/out/done"

log "builtin: Claude Code in its own sandbox"
node tclaude agent spawn smoke --name builtin --harness claude --sandbox-impl harness-builtin --sandbox on \
	--ask-for-approval acceptEdits -C "$NODE/project-builtin" --sandbox-deny "$HIDDEN" \
	--initial-message "Run the probe."
wait_for 120 "Claude Code's probe" test -e "$NODE/project-builtin/out/done"

link() { # link <case>: the message's first file link, or nothing
	messages | jq -e --arg s "$1" '[.messages[] | select(.subject == $s)] | if length == 1 then .[0].file_links[0] // empty
		else error("no single message \($s)") end'
}
expect_link() { # expect_link <case> <file>
	wait_for 30 "a link in $1" link "$1"
	local row
	row=$(link "$1")
	get -o "$ROOT/download" "$BASE$(jq -r .url <<<"$row")"
	cmp "$ROOT/download" "$2" || die "$1: the download differs from the file"
	[[ $(curl -sS -H "Origin: $BASE" -o /dev/null -w '%{http_code}' "$BASE$(jq -r .url <<<"$row")") != 200 ]] ||
		die "$1: downloaded without the operator's login"
	echo "ok   $1: a link, and the download is the file"
}
expect_plain() {
	[[ $(messages | jq --arg s "$1" '[.messages[] | select(.subject == $s)] | length') == 1 ]] || die "$1: no message"
	if link "$1" >/dev/null 2>&1; then die "$1: became a link"; fi
	echo "ok   $1: plain text"
}
# expect_same <what> <file> <file>: apart from the values each message makes new.
# The two names are equally long, so Content-Length must match too.
expect_same() {
	diff <(scrub "$2") <(scrub "$3") || die "$1 differ"
	echo "ok   $1 are the same"
}
scrub() {
	sed -E -e 's/(secret|absent)\.txt/FILE/g' -e "s#$NODE/(hidden|project-[a-z]+)/#DIR/#g" -e '/^Date:/Id' \
		-e 's/"nonce":"[^"]*"/"nonce":"N"/' -e 's/"id":[0-9]+/"id":0/' -e 's/#[0-9]+/#0/g' "$1"
}

for arm in layer builtin; do
	log "$arm: results"
	project=$NODE/project-$arm out=$NODE/project-$arm/out
	expect_link "$arm-readable" "$project/build.bin"
	expect_link "$arm-symlink" "$project/runs/1/report.txt"
	[[ ! -s $out/secret-as-seen.txt ]] || die "$arm: the sandbox does not hide the secret, so this proves nothing"
	for case in hidden missing missing-elsewhere forged-hidden forged-missing; do expect_plain "$arm-$case"; done
	expect_same "$arm: the CLI's output for a hidden and a missing file" "$out/$arm-hidden.txt" "$out/$arm-missing.txt"
	expect_same "$arm: the CLI's output for a hidden file and one missing elsewhere" "$out/$arm-hidden.txt" "$out/$arm-missing-elsewhere.txt"
	for part in send.headers send.body proof.headers proof.body; do
		expect_same "$arm: the daemon's $part for a hidden and a missing file" \
			"$out/$arm-forged-hidden.$part" "$out/$arm-forged-missing.$part"
	done
	grep -q '"received":true' "$out/$arm-forged-hidden.proof.body" || die "$arm: the forged proof was not received"
	if cmp -s "$out/tmp-both-as-seen.txt" "/tmp/file-links-$arm-both.txt"; then
		[[ $arm != layer ]] || die "layer: /tmp is not private"
		echo "note $arm: shares the host's /tmp, so its files there are the operator's too"
		expect_link "$arm-tmp-both" "/tmp/file-links-$arm-both.txt"
	else
		expect_plain "$arm-tmp-both"
		expect_plain "$arm-tmp-only"
	fi
	log "$arm: what the agent saw"
	head -n 20 "$out/$arm-readable.txt" "$out/$arm-hidden.txt" "$out/$arm-forged-hidden.proof.body" "$out/hidden-listing.txt" "$out/stderr.txt"
done
log "passed"
