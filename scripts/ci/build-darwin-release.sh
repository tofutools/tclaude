#!/bin/bash
# Build the darwin binaries that ship, into ./dist, from nothing an earlier job
# on the same machine could have left behind. The self-hosted Mac is persistent
# and shared with PR jobs, so the build
#
#   - runs in an empty environment with a new HOME: no GOFLAGS, GOPROXY, CC or
#     SDKROOT from the runner, and no `go env -w`, git, curl or goreleaser
#     config of the account;
#   - downloads Go (go.mod's version) and goreleaser and checks their published
#     checksums, instead of using the runner's tool cache;
#   - starts with an empty GOPATH, module cache and build cache.
#
# What remains the machine's own is macOS, /usr/bin and the selected Xcode.
#
# Usage, from the root of a clean checkout:
#   RUNNER_TEMP=<dir> TCLAUDE_RELEASE_VERSION=vX.Y.Z scripts/ci/build-darwin-release.sh
#
# Everything but dist/ goes to $RUNNER_TEMP/release-build, which the workflow
# removes. Its go/ directory serves the smoke that follows as a warm cache.
set -euo pipefail

if [ "${1:-}" != --clean-env ]; then
  : "${RUNNER_TEMP:?}" "${TCLAUDE_RELEASE_VERSION:?}"
  work="$RUNNER_TEMP/release-build"
  mkdir -p "$work/home" "$work/tmp"
  # GOENV=off also ignores a system-wide file. MACOSX_DEPLOYMENT_TARGET is the
  # oldest macOS the binaries run on. Unset, clang targets the build machine's
  # own version, so a newer machine would ship binaries built for a newer macOS
  # than users run. The workflow checks the result.
  exec /usr/bin/env -i \
    PATH="$work/toolchain/go/bin:$work/toolchain:/usr/bin:/bin:/usr/sbin:/sbin" \
    HOME="$work/home" TMPDIR="$work/tmp" \
    GOENV=off GOTOOLCHAIN=local GOWORK=off \
    GOPATH="$work/go" GOMODCACHE="$work/go/pkg/mod" GOCACHE="$work/go/build-cache" \
    GIT_CONFIG_NOSYSTEM=1 \
    MACOSX_DEPLOYMENT_TARGET=26.0 \
    TCLAUDE_RELEASE_VERSION="$TCLAUDE_RELEASE_VERSION" TCLAUDE_INSTALL_METHOD=release \
    /bin/bash --noprofile --norc "$0" --clean-env "$work/toolchain"
fi
toolchain="$2"

sw_vers
echo "Xcode: $(xcode-select -p), SDK $(xcrun --sdk macosx --show-sdk-version)"
clang --version
sdk="$(xcrun --sdk macosx --show-sdk-version)"
if [ "${sdk%%.*}" -lt "${MACOSX_DEPLOYMENT_TARGET%%.*}" ]; then
  echo "::error::the macOS SDK $sdk is older than the deployment target $MACOSX_DEPLOYMENT_TARGET"
  exit 1
fi

fetch() { curl -fsSL --retry 5 --retry-all-errors --max-time 300 "$@"; }

rm -rf "$toolchain"
mkdir -p "$toolchain"
go_version="$(awk '$1 == "go" {print $2; exit}' go.mod)"
go_archive="go${go_version}.darwin-arm64.tar.gz"
fetch -o "$toolchain/$go_archive" "https://dl.google.com/go/$go_archive"
echo "$(fetch "https://dl.google.com/go/$go_archive.sha256")  $toolchain/$go_archive" | shasum -a 256 -c -

# The latest goreleaser, as the Linux builds use.
releaser_archive=goreleaser_Darwin_arm64.tar.gz
releaser_url=https://github.com/goreleaser/goreleaser/releases/latest/download
fetch -o "$toolchain/$releaser_archive" "$releaser_url/$releaser_archive"
fetch -o "$toolchain/checksums.txt" "$releaser_url/checksums.txt"
(cd "$toolchain" && grep "  $releaser_archive\$" checksums.txt | shasum -a 256 -c -)

tar -xzf "$toolchain/$go_archive" -C "$toolchain"
tar -xzf "$toolchain/$releaser_archive" -C "$toolchain" goreleaser

[ "$(command -v go)" = "$toolchain/go/bin/go" ]
[ "$(command -v goreleaser)" = "$toolchain/goreleaser" ]
go version
goreleaser --version
rm "$toolchain/$go_archive" "$toolchain/$releaser_archive"

# On the self-hosted Mac this folder is on a RAM disk of a few GB, which spares
# its SSD. Linking the three binaries at once filled it ("no space left on
# device"), so they are linked one after the other, and the archives of Go, of
# goreleaser and of the modules go once they are unpacked. The log says how
# much room was left at the least, and what took it.
go mod tidy # as goreleaser does first; it fetches every module
find "$GOMODCACHE/cache/download" -name '*.zip' -delete
free_mb() { df -Pk "$TMPDIR" | awk 'NR == 2 {print int($4 / 1024)}'; }
echo "Free where this builds: $(free_mb) MB"
space="$TMPDIR/../space"
: > "$space"
(
  while sleep 1; do
    free="$(free_mb)"
    used="$({ du -sk "$TMPDIR" 2>/dev/null || true; } | awk 'END {print int($1 / 1024)}')"
    echo "$free $used"
  done >> "$space"
) &
watcher=$!
report_space() {
  kill "$watcher" 2>/dev/null || true
  wait "$watcher" 2>/dev/null || true
  awk 'NR == 1 || $1 < low {low = $1} $2 > high {high = $2}
    END {if (NR) printf "During the build: at least %d MB free, at most %d MB in the temp folder (%d samples)\n", low, high, NR}' "$space" || true
  du -sm "$toolchain" "$GOMODCACHE" "$GOCACHE" 2>/dev/null |
    awk '{n = split($2, part, "/"); print "  " $1 " MB " part[n]}' || true
}
trap report_space EXIT

# go build keeps a copy of every package it compiles in its temp folder until it
# ends, beside the one in the cache. Compiled a few at a time, dependencies
# first, only the cache keeps them, and goreleaser finds them there. The cgo
# settings are those of .goreleaser.yml.
compile_in_stages() {
  CGO_ENABLED="$1" go list -deps -f '{{if ne .Name "main"}}{{.ImportPath}}{{end}}' "${@:2}" |
    grep -v '^vendor/' | CGO_ENABLED="$1" xargs -n 60 go build
}
compile_in_stages 1 . ./cmd/tclaude-agentd
compile_in_stages 0 ./cmd/tclaude-hub
goreleaser build --single-target --snapshot --clean --parallelism 1
