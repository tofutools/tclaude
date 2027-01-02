#!/usr/bin/env bash
# Repository-owned driver for the real Darwin Seatbelt smokes.
#
# CI delegates the complete named-test sequence here so adding another smoke is
# a reviewed repository change, not another workflow edit. Every command is
# followed by an exact top-level PASS check: a skip, rename, build-tag mismatch,
# or zero-test success is a hard failure rather than absent evidence.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$repo_root"

: "${RUNNER_TEMP:?RUNNER_TEMP must name the CI artifact directory}"
if [[ -z "${GITHUB_STEP_SUMMARY:-}" ]]; then
  GITHUB_STEP_SUMMARY="$RUNNER_TEMP/seatbelt-smoke-summary.md"
  : > "$GITHUB_STEP_SUMMARY"
  trap '[[ ! -s "$GITHUB_STEP_SUMMARY" ]] || cat "$GITHUB_STEP_SUMMARY" >&2' EXIT
fi

smoke_log="$RUNNER_TEMP/tclaude-layer-darwin-smoke.log"
set +e
go test ./pkg/claude/session -run '^TestTclaudeLayerDarwinSmoke$' -count=1 -v -timeout=120s |
  tee "$smoke_log"
pipeline_status=("${PIPESTATUS[@]}")
set -e
if [[ "${pipeline_status[0]}" -ne 0 || "${pipeline_status[1]}" -ne 0 ]] ||
  ! grep -q '^--- PASS: TestTclaudeLayerDarwinSmoke ' "$smoke_log"; then
  {
    echo "### Sandbox v2 Seatbelt smoke did not complete"
    echo
    echo "The test command exited successfully without reporting that the named real smoke passed."
    echo "The test name, build constraints, or smoke gate likely changed; see the test log."
  } >> "$GITHUB_STEP_SUMMARY"
  echo "::error::TestTclaudeLayerDarwinSmoke did not report an explicit pass"
  exit 1
fi

proxy_floor_log="$RUNNER_TEMP/seatbelt-proxy-floor-smoke.log"
set +e
go test ./pkg/claude/session -run '^TestSeatbeltProxyFloorSmoke$' -count=1 -v -timeout=120s |
  tee "$proxy_floor_log"
pipeline_status=("${PIPESTATUS[@]}")
set -e
if [[ "${pipeline_status[0]}" -ne 0 || "${pipeline_status[1]}" -ne 0 ]] ||
  ! grep -q '^--- PASS: TestSeatbeltProxyFloorSmoke ' "$proxy_floor_log"; then
  {
    echo "### Seatbelt proxy-floor smoke did not complete"
    echo
    echo "The real Darwin proxy-floor smoke did not report an explicit pass."
    echo "A skip, missing/renamed test, build-tag mismatch, or zero-test success is a hard failure."
  } >> "$GITHUB_STEP_SUMMARY"
  echo "::error::TestSeatbeltProxyFloorSmoke did not report an explicit pass"
  exit 1
fi

cooperation_log="$RUNNER_TEMP/pinned-proxy-harness-cooperation-darwin.log"
set +e
go test ./pkg/claude/session -run '^TestPinnedProxyHarnessCooperationDarwin$' -count=1 -v -timeout=960s |
  tee "$cooperation_log"
pipeline_status=("${PIPESTATUS[@]}")
set -e
if [[ "${pipeline_status[0]}" -ne 0 || "${pipeline_status[1]}" -ne 0 ]] ||
  ! grep -qE '^[[:space:]]+--- PASS: TestPinnedProxyHarnessCooperationDarwin/gemini ' "$cooperation_log" ||
  ! grep -qE '^[[:space:]]+--- PASS: TestPinnedProxyHarnessCooperationDarwin/pi ' "$cooperation_log" ||
  ! grep -qE '^[[:space:]]+--- PASS: TestPinnedProxyHarnessCooperationDarwin/copilot ' "$cooperation_log" ||
  ! grep -qE '^[[:space:]]+--- PASS: TestPinnedProxyHarnessCooperationDarwin/shell ' "$cooperation_log" ||
  ! grep -qE '^[[:space:]]+--- PASS: TestPinnedProxyHarnessCooperationDarwin/pi-resume ' "$cooperation_log" ||
  ! grep -q '^--- PASS: TestPinnedProxyHarnessCooperationDarwin ' "$cooperation_log"; then
  {
    echo "### Pinned Darwin proxy-harness cooperation smoke did not complete"
    echo
    echo "The real shipped Darwin launcher did not report an explicit pass for the pinned CLIs including pi fresh and resume."
    echo "A skip, missing/renamed test, build-tag mismatch, or zero-test success is a hard failure."
  } >> "$GITHUB_STEP_SUMMARY"
  echo "::error::TestPinnedProxyHarnessCooperationDarwin did not report an explicit pass"
  exit 1
fi

failure_control_log="$RUNNER_TEMP/pinned-proxy-harness-cooperation-darwin-failure-control.log"
set +e
go test ./pkg/claude/session -run '^TestPinnedProxyHarnessCooperationDarwinFailureControl$' -count=1 -v -timeout=30s |
  tee "$failure_control_log"
pipeline_status=("${PIPESTATUS[@]}")
set -e
if [[ "${pipeline_status[0]}" -ne 0 || "${pipeline_status[1]}" -ne 0 ]] ||
  ! grep -q '^--- PASS: TestPinnedProxyHarnessCooperationDarwinFailureControl ' "$failure_control_log"; then
  echo "::error::TestPinnedProxyHarnessCooperationDarwinFailureControl did not report an explicit pass"
  exit 1
fi

opencode_cooperation_log="$RUNNER_TEMP/opencode-proxy-cooperation-darwin.log"
set +e
go test ./pkg/claude/agentd -run '^TestOpenCodeProxyCooperationDarwin$' -count=1 -v -timeout=180s |
  tee "$opencode_cooperation_log"
pipeline_status=("${PIPESTATUS[@]}")
set -e
if [[ "${pipeline_status[0]}" -ne 0 || "${pipeline_status[1]}" -ne 0 ]] ||
  ! grep -q '^--- PASS: TestOpenCodeProxyCooperationDarwin ' "$opencode_cooperation_log"; then
  {
    echo "### OpenCode Darwin proxy cooperation smoke did not complete"
    echo
    echo "The pinned managed OpenCode server did not report model-origin HTTP CONNECT through the production launcher."
    echo "A skip, missing/renamed test, build-tag mismatch, or zero-test success is a hard failure."
  } >> "$GITHUB_STEP_SUMMARY"
  echo "::error::TestOpenCodeProxyCooperationDarwin did not report an explicit pass"
  exit 1
fi

opencode_failure_control_log="$RUNNER_TEMP/opencode-proxy-cooperation-darwin-failure-control.log"
set +e
go test ./pkg/claude/agentd -run '^TestOpenCodeProxyCooperationDarwinFailureControl$' -count=1 -v -timeout=60s |
  tee "$opencode_failure_control_log"
pipeline_status=("${PIPESTATUS[@]}")
set -e
if [[ "${pipeline_status[0]}" -ne 0 || "${pipeline_status[1]}" -ne 0 ]] ||
  ! grep -q '^--- PASS: TestOpenCodeProxyCooperationDarwinFailureControl ' "$opencode_failure_control_log"; then
  echo "::error::TestOpenCodeProxyCooperationDarwinFailureControl did not report an explicit pass"
  exit 1
fi

printf '%s\n' \
  "Seatbelt smoke evidence complete:" \
  "--- PASS: TestTclaudeLayerDarwinSmoke" \
  "--- PASS: TestSeatbeltProxyFloorSmoke" \
  "--- PASS: TestPinnedProxyHarnessCooperationDarwin" \
  "--- PASS: TestPinnedProxyHarnessCooperationDarwinFailureControl" \
  "--- PASS: TestOpenCodeProxyCooperationDarwin" \
  "--- PASS: TestOpenCodeProxyCooperationDarwinFailureControl"
