#!/usr/bin/env bash
# One backup of this machine's agents and groups, by hand, into an encrypted
# restic repository. Reads only; the daemon and the agents may keep running.
#
#   scripts/backup/backup-now.sh /path/to/repository
#
# restic asks for the repository's password (or set RESTIC_PASSWORD_FILE).
# Without that password the backup cannot be read: keep it off this machine.
#
# Login files of the harnesses are left out: log in again on a new machine.
set -euo pipefail
umask 077

repo=${1:?usage: backup-now.sh <restic repository>}
for tool in restic sqlite3; do
  command -v "$tool" >/dev/null || { echo "$tool is not installed" >&2; exit 1; }
done
cd "$HOME"
[ -f .tclaude/data/db.sqlite ] || { echo "no tclaude database in $HOME" >&2; exit 1; }

if [ -z "${RESTIC_PASSWORD:-}${RESTIC_PASSWORD_FILE:-}${RESTIC_PASSWORD_COMMAND:-}" ]; then
  read -rsp "Backup password: " RESTIC_PASSWORD; echo
  export RESTIC_PASSWORD
fi
export RESTIC_REPOSITORY=$repo
if [[ $repo != *:* && ! -e $repo/config ]]; then
  if [ -t 0 ]; then
    read -rsp "New repository. Same password again: " again; echo
    [ "$again" = "${RESTIC_PASSWORD:-$again}" ] || { echo "the passwords differ" >&2; exit 1; }
  fi
  restic init
fi

# A live SQLite file must not be copied as it is. VACUUM INTO writes one
# consistent copy, which travels at a fixed path beside the live one.
stage=.tclaude/data/backup-stage
rm -rf "$stage"
mkdir -p "$stage"
trap 'rm -rf "$HOME/$stage"' EXIT
sqlite3 -readonly .tclaude/data/db.sqlite "VACUUM INTO '$stage/db.sqlite'"
[ "$(sqlite3 -readonly "$stage/db.sqlite" 'pragma quick_check')" = ok ] ||
  { echo "the database copy failed its check" >&2; exit 1; }

paths=()
for p in .tclaude .claude/projects .claude/file-history .claude/skills .claude/agents \
  .claude/commands .claude/hooks .claude/rules .claude/plans .claude/output-styles \
  .claude/settings.json .claude/CLAUDE.md .claude/history.jsonl \
  .codex/sessions .codex/session_index.jsonl .codex/history.jsonl .codex/config.toml \
  .codex/AGENTS.md .codex/hooks.json .codex/rules .codex/skills .codex/prompts \
  .copilot .gemini .pi .local/share/opencode; do
  [ -e "$p" ] && paths+=("$p")
done

restic backup --tag tclaude-fleet \
  --exclude="$HOME/.tclaude/data/db.sqlite*" \
  --exclude="$HOME/.tclaude/data/updates" \
  --exclude="$HOME/.tclaude/data/profiles" \
  --exclude="$HOME/.tclaude/data/knowledge" \
  --exclude="$HOME/.tclaude/data/human-message-files/.incoming" \
  --exclude="$HOME/.tclaude/data/output.log*" \
  --exclude="$HOME/.tclaude/data/pane-input-locks" \
  --exclude='*.sock' \
  --exclude="$HOME/.local/share/opencode/auth.json" \
  --exclude="$HOME/.gemini/oauth_creds.json" \
  --exclude="$HOME/.pi/**/auth.json" \
  "${paths[@]}"
