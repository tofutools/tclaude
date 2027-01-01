#!/usr/bin/env bash
# Prepare a runner that keeps its files between jobs (the self-hosted Mac).
#
# - Prints the load, the free space and the size of each folder CI fills there,
#   so that the next one that grows is seen early.
# - Go's build cache gets a folder of its own beside the runner's temp folder.
#   The account's default one is shared with another project, whose own runner
#   on the same machine may be building at this moment. Go only drops entries
#   unused for 5 days: with many test builds a day it grew to 153 GB and
#   filled the disk.
# - In both, entries not used for a day are removed. If CI's own is still over
#   CACHE_LIMIT_GB, those not used for 3 hours go too.
# - What stopped builds and tests left in the account's temp folder is removed
#   after 3 days; see clear_temp_folder.py. It runs only when the action asks.
# - With less than MIN_FREE_GB free the job stops here with one clear line,
#   not somewhere in the middle with a strange failure.
#
# A caller that set GOCACHE already (the release build's smoke) keeps it.
#
# Removing by age is safe while another build runs; see trim_go_cache.py. What a
# build is using is at most as old as that build plus an hour, and CI's jobs here
# take minutes. For the same reason nothing here ever empties a whole cache.
set -euo pipefail

cache_limit_gb=${CACHE_LIMIT_GB:-15}
min_free_gb=${MIN_FREE_GB:-10}
sizes_seconds=${SIZES_SECONDS:-5}

work=$(cd "${RUNNER_TEMP:?}/.." && pwd -P)
cache="$work/_tclaude-go-build-cache"
# The account's default build cache on macOS.
shared_cache="$HOME/Library/Caches/go-build"

free_gb() { df -Pk "$work" | awk 'NR == 2 {print int($4 / 1048576)}'; }

size_mb() { { du -sk "$1" 2>/dev/null || true; } | awk 'END {print int($1 / 1024)}'; }

# remove_unused <cache> <hours>: remove the entries no build has used for that long.
remove_unused() { python3 "$(dirname "$0")/trim_go_cache.py" "$1" "$2"; }

# print_sizes <folder>...: counted at the same time, and for a limited time. A
# folder too big to count by then ("?") is worth a look by itself.
print_sizes() {
  local sizes folder i=0 pid pids=() deadline=$((SECONDS + sizes_seconds)) mb
  sizes=$(mktemp -d "$RUNNER_TEMP/sizes.XXXXXX")
  for folder in "$@"; do
    i=$((i + 1))
    [ -d "$folder" ] || continue
    # du fails when a file goes away or may not be read; its total still counts.
    { du -sk "$folder" 2>/dev/null || true; } > "$sizes/$i" &
    pids+=($!)
  done
  for pid in ${pids[@]+"${pids[@]}"}; do
    while kill -0 "$pid" 2>/dev/null && [ "$SECONDS" -lt "$deadline" ]; do sleep 0.1; done
    pkill -P "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  done
  i=0
  for folder in "$@"; do
    i=$((i + 1))
    [ -e "$sizes/$i" ] || continue
    mb=$(awk 'END {if (NR) print int($1 / 1024)}' "$sizes/$i")
    printf '%10s MB  %s\n' "${mb:-?}" "$folder"
  done
  rm -rf "$sizes"
}

# The load too: another project's runner works beside this one.
uptime
echo "Free space: $(free_gb) GB"
# The runner's own temp folder may be a disk of its own, in memory and far smaller.
df -Pk "$RUNNER_TEMP" | awk 'NR == 2 {print "Free in the runner'"'"'s temp folder: " int($4 / 1024) " MB"}'
print_sizes "$work" "$work/_tool" "$HOME/go/pkg/mod" "$cache" "$shared_cache"
echo "The account's temp folder:"
python3 "$(dirname "$0")/temp_folder_summary.py" "${TMPDIR:-/tmp}" "$sizes_seconds" || true
if [ -n "${TMPDIR:-}" ]; then
  echo "Of these, what stopped builds and tests left there more than 3 days ago:"
  python3 "$(dirname "$0")/clear_temp_folder.py" "$TMPDIR" 20 || true
fi

for dir in "$cache" "$shared_cache"; do
  if [ -d "$dir" ]; then remove_unused "$dir" 24; fi
done
echo "Go build caches without what was not used for 24 hours:"
print_sizes "$cache" "$shared_cache"
if [ -d "$cache" ]; then
  used_mb=$(size_mb "$cache")
  if [ "$used_mb" -gt $((cache_limit_gb * 1024)) ] || [ "$(free_gb)" -lt "$min_free_gb" ]; then
    echo "CI's Go build cache is $used_mb MB (limit $cache_limit_gb GB): removing what was not used for 3 hours"
    remove_unused "$cache" 3
    echo "CI's Go build cache is now $(size_mb "$cache") MB"
  fi
fi

free=$(free_gb)
echo "Free space now: $free GB"
if [ "$free" -lt "$min_free_gb" ]; then
  echo "::error::Only $free GB free on the runner (a job needs $min_free_gb GB). Make room on its disk, then rerun."
  exit 1
fi

if [ -z "${GOCACHE:-}" ]; then
  mkdir -p "$cache"
  echo "GOCACHE=$cache" >> "${GITHUB_ENV:?}"
fi
