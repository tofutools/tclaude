#!/usr/bin/env bash
# One backup of this machine's agents and groups, by hand, into an encrypted
# restic repository. Reads only; the daemon and the agents may keep running.
#
#   scripts/backup/backup-now.sh /path/to/repository [extra folder...]
#
# Extra folders, inside the home folder, go in too: anything that exists
# nowhere else, such as work in no Git repository.
#
# restic asks for the repository's password (or set RESTIC_PASSWORD_FILE).
# Without that password the backup cannot be read: keep it off this machine.
#
# `tclaude backup run --repository ...` does more: it also finds harness folders
# that a variable moved, and `tclaude backup restore` reads only its backups.
#
# Login files of the harnesses are left out: log in again on a new machine.
set -euo pipefail
umask 077

repo=${1:?usage: backup-now.sh <restic repository> [extra folder...]}
shift
HOME=$(realpath "$HOME")
extras=()
for e in "$@"; do
  [ -d "$e" ] || { echo "no such folder: $e" >&2; exit 1; }
  e=$(realpath "$e")
  [[ $e == "$HOME"/* ]] || { echo "extra folders must be inside $HOME: $e" >&2; exit 1; }
  extras+=("${e#"$HOME"/}")
done
[[ $repo == *:* ]] || repo=$(realpath -m "$repo")
for tool in restic sqlite3; do
  command -v "$tool" >/dev/null || { echo "$tool is not installed" >&2; exit 1; }
done
cd "$HOME"
for v in CLAUDE_CONFIG_DIR CODEX_HOME COPILOT_HOME GEMINI_CLI_HOME PI_CODING_AGENT_DIR XDG_DATA_HOME; do
  [ -z "${!v:-}" ] || echo "warning: $v is set; this script only looks in the default places" >&2
done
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
# consistent copy, which travels in the stage under its own path;
# restore-check.sh puts it back.
# Neither the folder nor the tag is the built-in backup's: it may be running,
# and its restore needs a list that only it writes.
stage=.tclaude/data/backup-by-hand
rm -rf "$stage"
trap 'rm -rf "$HOME/$stage"' EXIT
opencode_agents=.local/share/tclaude/opencode-agents
live=(.tclaude/data/db.sqlite)
for f in .codex/state_*.sqlite .codex/goals_*.sqlite .codex/memories_*.sqlite; do
  [ -f "$f" ] && live+=("$f")
done
for root in .copilot .local/share/opencode "$opencode_agents" .tclaude/pi-agent .tclaude/api; do
  [ -d "$root" ] || continue
  while IFS= read -r -d '' f; do
    [ "$(head -c 15 "$f" | tr -d '\0')" = "SQLite format 3" ] && live+=("$f")
  done < <(find "$root" -type f \( -name '*.db' -o -name '*.sqlite' \) -print0)
done
skip=()
for db in "${live[@]}"; do
  mkdir -p "$stage/$(dirname "$db")"
  sqlite3 -readonly -cmd '.timeout 10000' "$db" "VACUUM INTO '$stage/$db'"
  # OpenCode keeps logins in its database. Empty them in the copy, and repack
  # it so that nothing of them stays in unused pages.
  if [[ $db == *opencode*.db ]]; then
    for c in account.access_token account.refresh_token control_account.access_token \
      control_account.refresh_token session_share.secret; do
      t=${c%.*} n=${c#*.}
      [ "$(sqlite3 "$stage/$db" "select count(*) from pragma_table_info('$t') where name='$n'")" = 0 ] ||
        sqlite3 "$stage/$db" "PRAGMA secure_delete=ON; UPDATE \"$t\" SET \"$n\"=''" >/dev/null
    done
    # An emptied credential could keep OpenCode from starting: drop the rows.
    [ "$(sqlite3 "$stage/$db" "select count(*) from sqlite_master where type='table' and name='credential'")" = 0 ] ||
      sqlite3 "$stage/$db" 'PRAGMA secure_delete=ON; DELETE FROM credential' >/dev/null
    sqlite3 "$stage/$db" 'PRAGMA journal_mode=DELETE; VACUUM' >/dev/null
  fi
  [ "$(sqlite3 -readonly "$stage/$db" 'pragma quick_check')" = ok ] ||
    { echo "the copy of $db failed its check" >&2; exit 1; }
  skip+=(--exclude="$HOME/$db" --exclude="$HOME/$db-wal" --exclude="$HOME/$db-shm")
done

paths=()
for p in .tclaude .claude/projects .claude/file-history .claude/skills .claude/agents \
  .claude/commands .claude/hooks .claude/rules .claude/plans .claude/output-styles \
  .claude/settings.json .claude/CLAUDE.md .claude/history.jsonl \
  .codex/sessions .codex/session_index.jsonl .codex/history.jsonl .codex/config.toml \
  .codex/AGENTS.md .codex/hooks.json .codex/rules .codex/skills .codex/prompts \
  .copilot/session-state .copilot/settings.json .copilot/mcp-config.json .copilot/skills \
  .copilot/hooks .copilot/agents .copilot/instructions .copilot/copilot-instructions.md \
  .copilot/command-history-state.json \
  .gemini/tmp .gemini/history .gemini/projects.json .gemini/settings.json .gemini/trustedFolders.json \
  .gemini/GEMINI.md .gemini/memory.md .gemini/commands .gemini/extensions .gemini/skills \
  .gemini/agents .gemini/policies .gemini/hooks \
  .pi .local/share/opencode "$opencode_agents"; do
  [ -e "$p" ] || continue
  # restic would store a link, not what it points to.
  [ ! -L "$p" ] || echo "warning: $p is a link to $(readlink "$p"); only the link is backed up" >&2
  paths+=("$p")
done

# Harness logins, by name, wherever they are: tclaude keeps copies for some
# sandboxed agents. remote-access/auth.json is tclaude's own and stays in.
logins=()
for root in .tclaude/pi-agent .tclaude/api .tclaude/data/pi-walled-agents "$opencode_agents" .copilot .gemini .pi .local/share/opencode .claude .codex; do
  for name in auth.json mcp-auth.json oauth.json oauth_creds.json .credentials.json \
    mcp-oauth-tokens.json mcp-oauth-tokens-v2.json a2a-oauth-tokens.json gemini-credentials.json google_accounts.json; do
    logins+=(--exclude="$HOME/$root/**/$name")
  done
done
# A launch script may hold the daemon's environment, API keys included.
for f in claude-subscription.token '.claude-subscription-*' harness-operations/credential-backups \
  launch-scripts exit-launch spawn-readiness opencode-launch-handshakes one-shot; do
  logins+=(--exclude="$HOME/.tclaude/data/$f")
done

# Clear locks that a killed restic left; one still running here keeps its own.
restic unlock

restic backup --tag tclaude-by-hand \
  --exclude="$HOME/.tclaude/data/db.sqlite*" \
  --exclude="$HOME/.tclaude/data/backup" \
  --exclude="$HOME/.tclaude/data/backup-stage" \
  --exclude="$HOME/.tclaude/data/updates" \
  --exclude="$HOME/.tclaude/data/chat-files-there" \
  --exclude="$HOME/.tclaude/data/profiles" \
  --exclude="$HOME/.tclaude/data/knowledge" \
  --exclude="$HOME/.tclaude/data/human-message-files/.incoming" \
  --exclude="$HOME/.tclaude/data/output.log*" \
  --exclude="$HOME/.tclaude/data/pane-input-locks" \
  --exclude='*.sock' \
  "${skip[@]}" "${logins[@]}" \
  -- "${paths[@]}" "${extras[@]}"
