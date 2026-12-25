#!/usr/bin/env bash
# Prepare a runner that keeps its files between jobs (the self-hosted Mac).
#
# - Prints the free space and the size of each folder CI fills there, so that
#   the next one that grows is seen early.
# - Go's build cache gets a folder of its own beside the runner's temp folder.
#   The account's default one (~/Library/Caches/go-build) may also hold
#   somebody's own builds, and Go only drops entries unused for days: with many
#   test builds a day it grew to 153 GB and filled the disk.
# - That folder is emptied when it is CACHE_MAX_AGE_HOURS old or over
#   CACHE_LIMIT_GB. No jobs, no growth, so the start of a job is often enough.
# - With less than MIN_FREE_GB free the job stops here with one clear line,
#   not somewhere in the middle with a strange failure.
#
# A caller that set GOCACHE already (the release build's smoke) keeps it.
set -euo pipefail

cache_limit_gb=${CACHE_LIMIT_GB:-15}
cache_max_age_hours=${CACHE_MAX_AGE_HOURS:-24}
min_free_gb=${MIN_FREE_GB:-10}
sizes_seconds=${SIZES_SECONDS:-20}

work=$(cd "${RUNNER_TEMP:?}/.." && pwd -P)
cache="$work/_tclaude-go-build-cache"
# When the cache was started, in seconds since 1970.
started="$cache/tclaude-started"

free_gb() { df -Pk "$work" | awk 'NR == 2 {print int($4 / 1048576)}'; }

# Moved aside first, so a job that starts meanwhile never sees half a cache.
empty_cache() {
  echo "Emptying the Go build cache: $1. This job compiles everything again."
  local old
  old=$(mktemp -d "$work/_tclaude-go-build-old.XXXXXX")
  mv "$cache" "$old/"
  rm -rf "$old"
}

# What an earlier job was stopped in the middle of deleting.
find "$work" -mindepth 1 -maxdepth 1 -type d -name '_tclaude-go-build-old.*' -mmin +60 -exec rm -rf {} +

echo "Free space: $(free_gb) GB"

# Counted at the same time, and for a limited time: a folder too big to count
# by then is worth a look by itself.
sizes=$(mktemp -d "$RUNNER_TEMP/sizes.XXXXXX")
folders=("$work" "$work/_tool" "$cache" "${TMPDIR:-/tmp}" "$HOME/go/pkg/mod" "$HOME/Library/Caches")
pids=()
for i in "${!folders[@]}"; do
  [ -d "${folders[$i]}" ] || continue
  # du fails when a file goes away or may not be read; its total still counts.
  { du -sk "${folders[$i]}" 2>/dev/null || true; } > "$sizes/$i" &
  pids+=($!)
done
deadline=$((SECONDS + sizes_seconds))
for pid in ${pids[@]+"${pids[@]}"}; do
  while kill -0 "$pid" 2>/dev/null && [ "$SECONDS" -lt "$deadline" ]; do sleep 0.1; done
  pkill -P "$pid" 2>/dev/null || true
  wait "$pid" 2>/dev/null || true
done
used_mb=
for i in "${!folders[@]}"; do
  [ -e "$sizes/$i" ] || continue
  mb=$(awk 'END {if (NR) print int($1 / 1024)}' "$sizes/$i")
  printf '%10s MB  %s\n' "${mb:-?}" "${folders[$i]}"
  if [ "${folders[$i]}" = "$cache" ]; then used_mb=$mb; fi
done
rm -rf "$sizes"

if [ -d "$cache" ]; then
  since=$(cat "$started" 2>/dev/null || true)
  case "$since" in '' | *[!0-9]*) since=0 ;; esac
  if [ "$(date +%s)" -ge $((since + cache_max_age_hours * 3600)) ]; then
    empty_cache "it is over $cache_max_age_hours hours old"
  elif [ -z "$used_mb" ]; then
    empty_cache "its size could not be counted within $sizes_seconds seconds"
  elif [ "$used_mb" -gt $((cache_limit_gb * 1024)) ]; then
    empty_cache "it is over $cache_limit_gb GB"
  elif [ "$(free_gb)" -lt "$min_free_gb" ]; then
    empty_cache "the disk is nearly full"
  fi
fi

free=$(free_gb)
if [ "$free" -lt "$min_free_gb" ]; then
  echo "::error::Only $free GB free on the runner (a job needs $min_free_gb GB). Make room on its disk, then rerun."
  exit 1
fi

if [ -z "${GOCACHE:-}" ]; then
  mkdir -p "$cache"
  [ -s "$started" ] || date +%s > "$started"
  echo "GOCACHE=$cache" >> "${GITHUB_ENV:?}"
fi
