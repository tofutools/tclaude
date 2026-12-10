#!/usr/bin/env bash
# Shared plumbing: logging, GitHub step-summary output, and hard failure.
#
# Everything here degrades to plain stdout when GITHUB_STEP_SUMMARY is unset,
# so the entrypoint behaves identically when a human runs it outside CI.

smoke::log() { printf '\n=== %s\n' "$*"; }

# smoke::summary writes an operator-facing block. CI renders it on the job
# page, which is the only place a failure explains itself to someone who was
# not watching the log scroll past.
smoke::summary() {
  if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
    cat >> "$GITHUB_STEP_SUMMARY"
  else
    cat
  fi
}

# smoke::error emits a CI annotation and the same text on stderr.
smoke::error() {
  printf '::error::%s\n' "$*"
  printf 'ERROR: %s\n' "$*" >&2
}

# smoke::warn emits a CI warning annotation and the same text on stderr.
smoke::warn() {
  printf '::warning::%s\n' "$*"
  printf 'WARNING: %s\n' "$*" >&2
}

# smoke::sha256_file FILE — portable SHA-256 for Linux and macOS hosts.
smoke::sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    smoke::error "neither sha256sum nor shasum is available"
    return 1
  fi
}

# smoke::download_extract_tar_xz URL SHA256 DEST — fetch a pinned source
# archive with curl's bounded transport retries, verify its exact bytes, and
# extract its single top-level directory into DEST. The archive path avoids the
# passt Git server's consistently truncated smart-HTTP response on hosted
# runners while retaining reproducible source identity through SHA-256.
#
# When SMOKE_ARCHIVE_CACHE names a directory (CI restores it with
# actions/cache), the archive is kept there as SHA256.tar.xz and reused
# instead of downloaded, so an upstream outage only matters on a cache miss.
# A cached copy is held to the same checksum as a download: one that does not
# match is discarded and fetched again, never extracted.
smoke::download_extract_tar_xz() {
  local url="$1"
  local want_sha="$2"
  local destination="$3"
  local archive="${destination}.tar.xz"
  local cache="${SMOKE_ARCHIVE_CACHE:-}"
  local cached=""
  local staging

  if [[ -z "$url" || -z "$want_sha" || -z "$destination" || -e "$destination" ]]; then
    smoke::error "downloading a pinned archive requires URL, SHA-256, and a nonexistent destination: ${destination:-<empty>}"
    return 1
  fi
  if [[ -n "$cache" ]]; then
    cached="$cache/$want_sha.tar.xz"
  fi
  local got_sha=""
  if [[ -n "$cached" && -f "$cached" ]] && cp -- "$cached" "$archive"; then
    got_sha="$(smoke::sha256_file "$archive")" || return 1
    if [[ "$got_sha" == "$want_sha" ]]; then
      smoke::log "Using cached archive $cached"
    else
      smoke::warn "discarding cached archive $cached: checksum $got_sha, wanted $want_sha"
      rm -f -- "$cached" "$archive"
      got_sha=""
    fi
  fi
  if [[ -z "$got_sha" ]]; then
    curl --fail --silent --show-error --location \
      --connect-timeout 15 --max-time 120 \
      --retry 3 --retry-all-errors --retry-delay 2 \
      --output "$archive" "$url" || return 1
    got_sha="$(smoke::sha256_file "$archive")" || return 1
    if [[ "$got_sha" != "$want_sha" ]]; then
      smoke::error "archive checksum mismatch: got $got_sha, wanted $want_sha"
      return 1
    fi
    # Best effort: a cache that cannot be written only costs the next run a
    # download.
    if [[ -n "$cached" ]]; then
      mkdir -p -- "$cache" && cp -- "$archive" "$cached.partial" &&
        mv -- "$cached.partial" "$cached" ||
        smoke::warn "could not store $archive in $cache"
    fi
  fi
  staging="$(mktemp -d "${destination}.extracting.XXXXXX")" || return 1
  tar -xJf "$archive" --strip-components=1 -C "$staging" || return 1
  printf '%s\n' "$want_sha" > "$staging/.tclaude-archive-sha256" || return 1
  mv -- "$staging" "$destination"
}

# smoke::apt_source_is_microsoft_only FILE — classify an active deb822 source
# file without changing it. Source files are world-readable on supported
# Ubuntu images, so this deliberately stays plain awk: the shared self-test can
# exercise the exact classifier without sudo or a live apt tree.
smoke::apt_source_is_microsoft_only() {
  local source_file="$1"
  awk '
    /^[[:space:]]*#/ { next }
    /^[[:space:]]*URIs:[[:space:]]*/ {
      found = 1
      line = $0
      sub(/^[^:]*:[[:space:]]*/, "", line)
      count = split(line, uri, /[[:space:]]+/)
      for (i = 1; i <= count; i++) {
        if (uri[i] == "") {
          continue
        } else if (uri[i] ~ /^#/) {
          break
        } else if (tolower(uri[i]) ~ /packages[.]microsoft[.]com/) {
          microsoft = 1
        } else {
          mixed = 1
        }
      }
    }
    END { exit !(found && microsoft && !mixed) }
  ' "$source_file"
}

# smoke::apt_mirror_list_without_unreachable_azure FILE — copy a GitHub
# runner mirror list to stdout while omitting only the exact Ubuntu archive
# endpoint the image supplies as its priority-1 mirror. This is the FALLBACK
# path of smoke::apt_update, used only after an update through the runner's
# own mirror list has failed: the mirror method falls back per index object,
# so one unreachable mirror can consume a transport timeout for every
# Packages/Translation/Components object instead of failing over once.
#
# Keep this transformation separate from the privileged file replacement so
# the shared self-test can prove its matching boundary without touching apt.
smoke::apt_mirror_list_without_unreachable_azure() {
  local mirror_file="$1"
  awk '
    $1 == "http://azure.archive.ubuntu.com/ubuntu/" { next }
    { print }
  ' "$mirror_file"
}

# smoke::run_bounded_apt_update [DEADLINE] — keep an unreachable runner
# mirror from occupying a smoke job until GitHub's six-hour ceiling. apt's
# transport timeout bounds an individual dead connection; the outer timeout
# (DEADLINE, default 180s) also covers mirror-method stalls where apt keeps
# retrying or waiting without returning.
#
# Kept as a separate function so the shared self-test can prove the exact
# command without touching the host's apt state.
smoke::run_bounded_apt_update() {
  local deadline="${1:-180s}"
  sudo -n timeout --kill-after=10s "$deadline" \
    apt-get \
    -o Acquire::Retries=2 \
    -o Acquire::http::Timeout=15 \
    -o Acquire::https::Timeout=15 \
    update --quiet
}

# smoke::apt_mirror_diagnostics — after a failed update, print what each
# runner mirror looks like from this host: DNS answers and a bounded IPv4 and
# IPv6 probe of its InRelease. apt's "Ign:" lines carry no cause, so without
# this a DNS, IPv6 or egress failure is indistinguishable from a dead mirror.
# Never fails; every probe is time-bounded (about 8s each).
smoke::apt_mirror_diagnostics() {
  local mirror_file=/etc/apt/apt-mirrors.txt url host suite family
  local -a urls=()
  suite="$(. /etc/os-release 2>/dev/null && printf '%s' "${VERSION_CODENAME:-}")"
  if [[ -f "$mirror_file" ]]; then
    while read -r url _; do
      [[ "$url" =~ ^https?:// ]] && urls+=("$url")
    done < "$mirror_file"
  fi
  [[ " ${urls[*]} " == *" http://azure.archive.ubuntu.com/ubuntu/ "* ]] ||
    urls+=(http://azure.archive.ubuntu.com/ubuntu/)
  smoke::log "apt mirror diagnostics (suite: ${suite:-unknown})"
  for url in "${urls[@]}"; do
    host="${url#*://}"; host="${host%%/*}"
    echo "--- $url"
    echo "DNS $host:"
    timeout 8s getent ahosts "$host" 2>&1 | awk '{print "  " $1, $2}' | sort -u || true
    for family in 4 6; do
      printf '  curl -%s: ' "$family"
      curl "-$family" -sS -o /dev/null -I -m 8 \
        -w 'http=%{http_code} ip=%{remote_ip} connect=%{time_connect}s total=%{time_total}s\n' \
        "${url%/}/dists/${suite:-noble}/InRelease" 2>&1 || true
    done
  done
}

# smoke::apt_mirror_hosts FILE — print the unique host names of the http(s)
# entries in a GitHub runner mirror list, in list order.
smoke::apt_mirror_hosts() {
  awk '
    $1 ~ /^https?:\/\// {
      host = $1
      sub(/^https?:\/\//, "", host)
      sub(/\/.*/, "", host)
      if (host != "" && !seen[host]++) print host
    }
  ' "$1"
}

# smoke::doh_resolve_ipv4 HOST — resolve HOST's first IPv4 address through
# DNS-over-HTTPS (Cloudflare, then Google), addressed by IP so the lookup does
# not itself depend on the runner's resolver. Prints nothing on failure.
smoke::doh_resolve_ipv4() {
  local host="$1" ip endpoint
  for endpoint in \
    "https://1.1.1.1/dns-query?name=$host&type=A" \
    "https://8.8.8.8/resolve?name=$host&type=A"; do
    ip="$(curl -fsS -m 8 -H 'accept: application/dns-json' "$endpoint" 2>/dev/null |
      jq -r '[.Answer[]? | select(.type == 1) | .data][0] // empty' 2>/dev/null)"
    if [[ "$ip" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]]; then
      printf '%s\n' "$ip"
      return 0
    fi
  done
  return 1
}

# smoke::apt_pin_unresolvable_mirror_hosts — DNS preflight for the runner's
# Ubuntu mirrors. GitHub runners have intermittently been unable to resolve
# *.ubuntu.com at all while every other host resolved; apt then only prints
# "Ign:" per index after each lookup times out. For each mirror host the
# runner's resolver cannot answer within 8s, pin an address obtained over
# DNS-over-HTTPS into /etc/hosts. Mirror order is unchanged (Azure stays
# first), and apt still verifies the archive signatures, so a pinned address
# cannot inject packages. Never fails: an unpinnable host is left to apt.
smoke::apt_pin_unresolvable_mirror_hosts() {
  local mirror_file=/etc/apt/apt-mirrors.txt host ip
  [[ -f "$mirror_file" ]] || return 0
  while IFS= read -r host; do
    if timeout 8s getent ahostsv4 "$host" > /dev/null 2>&1; then
      continue
    fi
    if ! ip="$(smoke::doh_resolve_ipv4 "$host")"; then
      printf '::warning title=apt mirror DNS::%s does not resolve on this runner and DNS-over-HTTPS could not resolve it either\n' "$host"
      continue
    fi
    printf '::warning title=apt mirror DNS::%s does not resolve on this runner; pinning %s from DNS-over-HTTPS in /etc/hosts\n' "$host" "$ip"
    if ! printf '%s %s # tclaude smoke DoH pin\n' "$ip" "$host" | sudo tee -a /etc/hosts > /dev/null; then
      smoke::log "could not pin $host in /etc/hosts; leaving it to apt"
    fi
  done < <(smoke::apt_mirror_hosts "$mirror_file")
}

# smoke::apt_disable_azure_mirror — the fallback half of smoke::apt_update:
# rewrite GitHub's generated /etc/apt/apt-mirrors.txt without its priority-1
# azure.archive.ubuntu.com entry so a retry goes straight to the remaining
# fallbacks (archive.ubuntu.com, security.ubuntu.com). Returns 1 when there is
# nothing to drop or no fallback would remain, so the caller can stop instead
# of repeating an identical update.
smoke::apt_disable_azure_mirror() {
  local backup_dir="$1"
  local mirror_file=/etc/apt/apt-mirrors.txt
  local mirror_backup="$backup_dir/apt-mirrors.txt.original"
  local filtered_mirror_file="$backup_dir/apt-mirrors.txt.filtered"

  if [[ ! -f "$mirror_file" ]]; then
    smoke::log "No GitHub runner apt mirror list at $mirror_file; no Azure-mirror fallback available"
    return 1
  fi
  if [[ ! -d "$backup_dir" ]] && ! mkdir -p "$backup_dir"; then
    smoke::error "could not create apt-source diagnostics directory: $backup_dir"
    return 1
  fi
  if ! smoke::apt_mirror_list_without_unreachable_azure "$mirror_file" > "$filtered_mirror_file"; then
    smoke::error "could not inspect GitHub runner apt mirror list: $mirror_file"
    return 1
  fi
  if cmp -s "$mirror_file" "$filtered_mirror_file"; then
    smoke::log "GitHub runner apt mirror list has no Azure entry to drop; no fallback available"
    return 1
  fi
  if ! grep -Eq '^[[:space:]]*https?://' "$filtered_mirror_file"; then
    smoke::error "refusing to remove the Azure apt mirror because no fallback mirror remains in: $mirror_file"
    return 1
  fi
  if [[ -e "$mirror_backup" ]]; then
    smoke::error "apt mirror-list diagnostics path already exists: $mirror_backup"
    return 1
  fi
  smoke::log "Disabling GitHub runner apt mirror after failed update: http://azure.archive.ubuntu.com/ubuntu/"
  if ! sudo cp -- "$mirror_file" "$mirror_backup"; then
    smoke::error "could not save GitHub runner apt mirror list before editing: $mirror_file"
    return 1
  fi
  if ! sudo cp -- "$filtered_mirror_file" "$mirror_file"; then
    smoke::error "could not disable GitHub runner apt mirror: $mirror_file"
    return 1
  fi
}

# smoke::apt_update — update Ubuntu's package indexes without letting an
# unrelated third-party source take the host prerequisite down. GitHub-hosted
# Ubuntu images may carry Microsoft sources for preinstalled tools; those
# sources are not needed by any smoke here and have returned 403/unsigned
# failures independently of the Ubuntu archive.
#
# This is deliberately source-specific, not an apt error workaround. Active
# Microsoft `deb` lines are commented in place, while Microsoft-only deb822
# `.sources` files are moved out of apt's source-parts directory. A deb822 file
# mixing Microsoft and another vendor is left unchanged with a warning rather
# than disabling the other vendor too. The original files are copied/moved into
# RUNNER_TEMP for diagnostics; isolation is limited to GitHub Actions because
# that runner is ephemeral and no restore is needed.
#
# Under GitHub Actions the update runs at most twice. Attempt 1 uses the
# runner's mirror list as GitHub configured it (azure.archive.ubuntu.com
# first), because that is the intended, normally fastest path; archive.ubuntu.com
# has itself been unreachable from runners. Only if attempt 1 fails or times
# out is the Azure entry dropped (smoke::apt_disable_azure_mirror) and the
# update retried once against the remaining fallbacks. Deadlines are 120s +
# 180s so the whole step stays bounded at about five minutes.
# Before attempt 1, any mirror host the runner cannot resolve is pinned from
# DNS-over-HTTPS (smoke::apt_pin_unresolvable_mirror_hosts).
#
# smoke::apt_update [PACKAGE...] — the update above, then, when packages are
# named, smoke::apt_require_candidates: an update that "succeeds" is not proof
# the indexes hold anything. A runner image that booted with no active Ubuntu
# source updates in milliseconds, fetches nothing and exits 0, and the install
# that follows only says "Unable to locate package". The check turns that into
# one error naming the missing packages and the apt sources actually in force.
smoke::apt_update() {
  smoke::apt_update_indexes || return 1
  (( $# == 0 )) && return 0
  smoke::apt_require_candidates "$@"
}

smoke::apt_update_indexes() {
  local source_file source_name backup_file awk_status grep_status
  local disabled_count=0 mixed_count=0
  local backup_dir="${RUNNER_TEMP:-${TMPDIR:-/tmp}}/tclaude-disabled-apt-sources"
  local microsoft_list_re='^[[:space:]]*deb(-src)?[[:space:]].*packages[.]microsoft[.]com([/:[:space:]]|$)'
  local microsoft_uri_re='^[[:space:]]*URIs:[[:space:]].*packages[.]microsoft[.]com([/:[:space:]]|$)'
  local -a source_files=()

  if [[ -z "${GITHUB_ACTIONS:-}" ]]; then
    smoke::log "Not running under GitHub Actions; skipping Microsoft apt-source isolation"
    if ! smoke::run_bounded_apt_update; then
      smoke::error "apt-get update failed outside GitHub Actions"
      return 1
    fi
    return 0
  fi

  if [[ -f /etc/apt/sources.list ]]; then
    source_files+=(/etc/apt/sources.list)
  fi
  if [[ -d /etc/apt/sources.list.d ]]; then
    while IFS= read -r -d '' source_file; do
      source_files+=("$source_file")
    done < <(
      find /etc/apt/sources.list.d -maxdepth 1 \
        \( -type f -o -type l \) \
        \( -name '*.list' -o -name '*.sources' \) -print0
    )
  fi

  for source_file in "${source_files[@]}"; do
    if [[ "$source_file" == *.sources ]]; then
      # A .sources file is a deb822 document: moving one that also contains an
      # Ubuntu/vendor URI would disable an unrelated source along with
      # Microsoft. Only move a file whose active URI tokens are all Microsoft;
      # mixed files are warned about and left visible to apt.
      if smoke::apt_source_is_microsoft_only "$source_file"; then
        :
      else
        awk_status=$?
        if (( awk_status > 1 )); then
          smoke::error "could not inspect apt source file: $source_file"
          return 1
        fi
        if sudo grep -Eiq "$microsoft_uri_re" "$source_file"; then
          printf '::warning title=Mixed Microsoft apt source::leaving mixed source file unchanged: %s (contains Microsoft and non-Microsoft URIs)\n' \
            "$source_file"
          smoke::log "Leaving mixed Microsoft apt source unchanged: $source_file; apt-get update remains fatal if it cannot use this source"
          mixed_count=$((mixed_count + 1))
        else
          grep_status=$?
          if (( grep_status > 1 )); then
            smoke::error "could not inspect apt source file: $source_file"
            return 1
          fi
        fi
        continue
      fi
    else
      if sudo grep -Eiq "$microsoft_list_re" "$source_file"; then
        :
      else
        grep_status=$?
        if (( grep_status > 1 )); then
          smoke::error "could not inspect apt source file: $source_file"
          return 1
        fi
        continue
      fi
    fi

    if [[ ! -d "$backup_dir" ]] && ! mkdir -p "$backup_dir"; then
      smoke::error "could not create apt-source diagnostics directory: $backup_dir"
      return 1
    fi
    source_name="$(basename "$source_file")"
    backup_file="$backup_dir/${disabled_count}-${source_name}"
    if [[ -e "$backup_file" ]]; then
      smoke::error "apt-source diagnostics path already exists: $backup_file"
      return 1
    fi

    smoke::log "Disabling unrelated Microsoft apt source: $source_file"
    if [[ "$source_file" == *.sources ]]; then
      sudo grep -Ein "$microsoft_uri_re" "$source_file" || true
      if ! sudo mv -- "$source_file" "$backup_file"; then
        smoke::error "could not disable Microsoft apt source: $source_file"
        return 1
      fi
    else
      sudo grep -Ein "$microsoft_list_re" "$source_file" || true
      if ! sudo cp -- "$source_file" "$backup_file"; then
        smoke::error "could not save apt source before editing: $source_file"
        return 1
      fi
      if ! sudo sed -E -i \
        '/^[[:space:]]*deb(-src)?[[:space:]].*packages[.]microsoft[.]com([\/:[:space:]]|$)/I s|^|# tclaude disabled unrelated Microsoft source: |' \
        "$source_file"; then
        smoke::error "could not disable Microsoft apt source entries in: $source_file"
        return 1
      fi
    fi
    disabled_count=$((disabled_count + 1))
  done

  if (( disabled_count == 0 && mixed_count == 0 )); then
    smoke::log "No packages.microsoft.com apt sources detected; configured sources remain unchanged"
  elif (( disabled_count == 0 )); then
    smoke::log "No Microsoft apt sources were disabled; $mixed_count mixed source file(s) remain visible to apt"
  else
    smoke::log "Disabled $disabled_count unrelated Microsoft apt source file(s); Ubuntu source and package failures remain fatal"
  fi
  smoke::apt_pin_unresolvable_mirror_hosts

  # First attempt: the runner's mirror list exactly as GitHub configured it,
  # with its Azure mirror first. A shorter deadline leaves room for one
  # fallback attempt inside a ~5-minute total budget.
  smoke::log "Updating apt indexes for host prerequisites (attempt 1/2: runner mirror list as configured, 120s deadline)"
  if smoke::run_bounded_apt_update 120s; then
    smoke::log "apt-get update succeeded on attempt 1/2 (runner mirror list as configured)"
    return 0
  fi
  smoke::apt_mirror_diagnostics
  if ! smoke::apt_disable_azure_mirror "$backup_dir"; then
    smoke::error "apt-get update failed or exceeded its 120-second deadline after Microsoft-source isolation, and no Azure-mirror fallback applies; inspect the apt output above for the failing configured source"
    return 1
  fi
  printf '::warning title=apt update fallback::apt-get update through the runner mirror list failed or timed out; retrying without the Azure mirror\n'
  smoke::log "Updating apt indexes for host prerequisites (attempt 2/2: Azure mirror dropped, 180s deadline)"
  if ! smoke::run_bounded_apt_update 180s; then
    smoke::apt_mirror_diagnostics
    smoke::error "apt-get update failed on both attempts (runner mirror list as configured, then without the Azure mirror); inspect the apt output above for the failing configured source"
    return 1
  fi
  smoke::log "apt-get update succeeded on attempt 2/2 (Azure mirror dropped)"
}

# smoke::apt_packages_without_candidate POLICY_FILE PACKAGE... — print, one per
# line, each named package that `apt-cache policy` output (POLICY_FILE) gives no
# install candidate: no block at all (apt knows no such package) or
# "Candidate: (none)". Pure text, so the shared self-test proves it without apt.
smoke::apt_packages_without_candidate() {
  local policy_file="$1"
  shift
  awk -v wanted="$*" '
    BEGIN { n = split(wanted, list, " "); for (i = 1; i <= n; i++) want[list[i]] = 1 }
    /^[^[:space:]].*:$/ { name = $0; sub(/:$/, "", name); sub(/:[^:]*$/, "", name); next }
    /^[[:space:]]+Candidate:[[:space:]]/ {
      if (name in want && $2 != "(none)") ok[name] = 1
    }
    END { for (i = 1; i <= n; i++) if (!(list[i] in ok)) print list[i] }
  ' "$policy_file"
}

# smoke::apt_require_candidates PACKAGE... — fail, loudly and without retrying,
# unless apt has an install candidate for every named package; on failure print
# what apt is actually configured with (smoke::apt_source_diagnostics).
smoke::apt_require_candidates() {
  local policy missing
  policy="$(mktemp)" || { smoke::error "could not create a temporary file for apt-cache policy"; return 1; }
  # C locale: apt translates the "Candidate:" label the parser reads.
  LC_ALL=C apt-cache policy -- "$@" > "$policy" 2>/dev/null || true
  missing="$(smoke::apt_packages_without_candidate "$policy" "$@")"
  rm -f -- "$policy"
  if [[ -z "$missing" ]]; then
    smoke::log "apt indexes hold an install candidate for: $*"
    return 0
  fi
  smoke::apt_source_diagnostics
  smoke::error "apt-get update reported success, but apt has no install candidate for: ${missing//$'\n'/ }. The package indexes do not hold these packages; see the apt sources and index targets printed above (no index targets means this runner image booted with no active Ubuntu apt source)."
  return 1
}

# smoke::apt_source_diagnostics — print the apt sources in force: each active
# source file's non-comment lines, the runner mirror list, and the index
# targets apt would fetch. Read-only.
smoke::apt_source_diagnostics() {
  local source_file targets
  smoke::log "apt source diagnostics"
  for source_file in /etc/apt/sources.list /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources; do
    [[ -f "$source_file" ]] || continue
    printf -- '--- %s\n' "$source_file"
    grep -Ev '^[[:space:]]*(#|$)' "$source_file" || printf '(no active lines)\n'
  done
  if [[ -f /etc/apt/apt-mirrors.txt ]]; then
    printf -- '--- /etc/apt/apt-mirrors.txt\n'
    cat /etc/apt/apt-mirrors.txt
  else
    printf -- '--- /etc/apt/apt-mirrors.txt: absent\n'
  fi
  targets="$(apt-get indextargets --format '$(SITE) $(RELEASE) $(TARGET_OF)' 2>/dev/null | sort -u || true)"
  if [[ -z "$targets" ]]; then
    printf -- '--- apt index targets: NONE (apt has no active package source)\n'
  else
    printf -- '--- apt index targets (site release kind):\n%s\n' "$targets"
  fi
}

# smoke::require_command fails early and by name. A smoke that dies because a
# tool is absent must not be mistakable for a boundary that refused something.
smoke::require_command() {
  local missing=0 tool
  for tool in "$@"; do
    if ! command -v "$tool" >/dev/null 2>&1; then
      smoke::error "required command not found: $tool"
      missing=1
    fi
  done
  return "$missing"
}

# smoke::kill_listener PID... — stop a fixture listener started as
# `sudo ... socat ... &`. Needs `pkill` (procps), which the shards assert in
# their prerequisite list rather than discovering here.
#
# `$!` there is the PID of the SUDO WRAPPER. Whether that is also the listener
# depends on how sudo was built and invoked: when it needs no pty and no I/O
# log it may exec the command in place, but when it forks, killing the wrapper
# leaves the real socat holding the bind. The next flow then fails on an
# address:port that is still answering from the previous one — a failure that
# reads like a policy result and is not one.
#
# One level of children is what the callers need, and that rests on an
# assumption worth naming: the intermediates in front of socat exec in place
# rather than fork. `sudo` may fork (which is the whole defect), while
# `ip netns exec` execs — iproute2 forks only in batch mode. A forking
# intermediate would silently reinstate the original bug.
#
# So the wrapper's children are signalled and then the wrapper, and every step
# tolerates an already-dead process: cleanup runs on the failure path where
# some of this never started. One level of children is enough for the bind —
# a `socat ...,fork` per-connection child is a grandchild and holds no
# listening socket.
smoke::kill_listener() {
  local pid
  for pid in "$@"; do
    [[ -n "${pid:-}" ]] || continue
    sudo pkill -TERM -P "$pid" 2>/dev/null || true
    sudo kill -TERM "$pid" 2>/dev/null || true
  done
}

# smoke::trap_cleanup FUNC — install FUNC as the cleanup for EXIT *and* for
# INT/TERM.
#
# What EXIT alone actually costs is worth stating precisely, because the
# obvious answer is wrong: bash DOES run an EXIT trap when a fatal signal kills
# the shell, so the teardown itself is not lost. What is lost is the FAILURE. A
# script interrupted with SIGINT and no INT trap exits 0, and smoke::run_flows
# judges a flow by PIPESTATUS[0] — so a cancelled or Ctrl-C'd flow scores as a
# pass on the status axis, and only the evidence check stands between that and
# a green run. These handlers re-raise as an exit status, so an interrupted
# flow FAILS.
#
# GitHub sends SIGINT first when a job is cancelled, which is exactly the
# signal whose default leaves the status at 0.
#
# FUNC is attempted at most once per shell: the signal handlers exit, which
# fires the EXIT trap as well, and a fixture teardown running twice would
# report spurious errors from the second pass. "Attempted", not "completed" — a
# teardown interrupted partway by a second signal is not retried.
smoke::trap_cleanup() {
  local fn="$1"
  # The name is interpolated into three trap strings, so it is checked before
  # it is installed: this refuses anything that is not already a function,
  # which both keeps the interpolation structurally safe and surfaces a typo'd
  # cleanup name HERE rather than as "command not found" during teardown.
  if ! declare -F "$fn" >/dev/null; then
    smoke::error "smoke::trap_cleanup: $fn is not a function"
    return 1
  fi
  # shellcheck disable=SC2064  # fn must expand now: the trap outlives this call.
  trap "smoke::run_cleanup_once $fn" EXIT
  # shellcheck disable=SC2064
  trap "smoke::run_cleanup_once $fn; exit 130" INT
  # shellcheck disable=SC2064
  trap "smoke::run_cleanup_once $fn; exit 143" TERM
}

smoke::run_cleanup_once() {
  [[ -z "${SMOKE_CLEANUP_RAN:-}" ]] || return 0
  SMOKE_CLEANUP_RAN=1
  "$1"
}
