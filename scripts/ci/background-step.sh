#!/usr/bin/env bash
# Runs a command of a CI job beside the job's next steps.
#
#   background-step.sh start <name> <command...>
#   background-step.sh wait <name>
#
# wait prints what the command wrote and ends with its exit status. It fails
# too when the command is gone without one, or was never started.
set -euo pipefail

usage() {
  echo "usage: background-step.sh start <name> <command...> | wait <name>" >&2
  exit 2
}
[ $# -ge 2 ] || usage
operation="$1" name="$2"
shift 2
dir="${RUNNER_TEMP:?}/background-steps/$name"

case "$operation" in
start)
  [ $# -ge 1 ] || usage
  mkdir -p "${dir%/*}"
  mkdir "$dir" # fails for a name that is in use
  # The status is renamed into place, so wait never reads half of it.
  # shellcheck disable=SC2016 # expanded by the inner shell
  nohup setsid bash -c '
    dir="$1"; shift
    status=0; "$@" >"$dir/log" 2>&1 </dev/null || status=$?
    echo "$status" >"$dir/status.new"; mv "$dir/status.new" "$dir/status"
  ' background-step "$dir" "$@" >/dev/null 2>&1 </dev/null &
  echo "$!" >"$dir/pid"
  echo "started in the background: $name"
  ;;
wait)
  if [ ! -f "$dir/pid" ]; then
    echo "::error::background step $name was not started"
    exit 1
  fi
  pid="$(cat "$dir/pid")"
  while [ ! -f "$dir/status" ]; do
    if ! kill -0 "$pid" 2>/dev/null && [ ! -f "$dir/status" ]; then
      cat "$dir/log" 2>/dev/null || true
      echo "::error::background step $name ended without a status"
      exit 1
    fi
    sleep 0.2
  done
  cat "$dir/log"
  exit "$(cat "$dir/status")"
  ;;
*) usage ;;
esac
