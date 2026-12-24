#!/usr/bin/env bash
# size: medium: runs the real gate script (bash and awk subprocesses) over workflows fed on stdin
# The teeth of scripts/check-release-order.sh, run by `make harness-check`.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)"
GATE="$ROOT/scripts/check-release-order.sh"

fail() { echo "check_release_order_test: FAIL — $*" >&2; exit 1; }

# workflow <macos-notifier job body> <goreleaser job body> — the release.yml
# shape, with the workflow-level write grant the real file carries.
workflow() {
  printf 'on:\n  push:\n    tags: ["v*.*.*"]\npermissions:\n  contents: write # releases\njobs:\n'
  printf '  macos-notifier:\n    runs-on: macos-15\n%b' "$1"
  printf '  goreleaser:\n    runs-on: ubuntu-latest\n%b' "$2"
}

READ_ONLY='    permissions:\n      contents: read\n'

# green <label> <builder body> <publisher body>
green() {
  local out
  out="$(workflow "$2" "$3" | bash "$GATE" /dev/stdin 2>&1)" || fail "$1: wanted green, got: $out"
}

# red <label> <needle> <builder body> <publisher body>
red() {
  local out
  if out="$(workflow "$3" "$4" | bash "$GATE" /dev/stdin 2>&1)"; then
    fail "$1: stayed green"
  fi
  case "$out" in
    *"$2"*) ;;
    *) fail "$1: the red does not name '$2': $out" ;;
  esac
}

green "publisher needs the builder" "$READ_ONLY" '    needs: macos-notifier\n'
green "needs as a flow list" "$READ_ONLY" '    needs: [macos-notifier]\n'
green "needs as a block list, through a second job" "$READ_ONLY" \
  '    needs:\n      - test\n  test:\n    needs:\n      - macos-notifier\n'

# The old order: the builder waits for the publisher.
red "old order" "\`goreleaser\` can write the Release and does not need" \
  '    needs: goreleaser\n' '    runs-on: ubuntu-latest\n'
red "a second writer beside the gated one" "\`extra\` can write the Release and does not need" \
  "$READ_ONLY" '    needs: macos-notifier\n  extra:\n    runs-on: ubuntu-latest\n'
red "publisher that runs after a failure" "runs it after a failed" \
  "$READ_ONLY" '    needs: macos-notifier\n    if: ${{ !cancelled() }}\n'
red "builder that may fail quietly" "continue-on-error" \
  "$READ_ONLY"'    continue-on-error: true\n' '    needs: macos-notifier\n'
red "builder with a write grant" "give it job-level" '' '    needs: macos-notifier\n'

if out="$(printf 'jobs:\n  goreleaser:\n    runs-on: ubuntu-latest\n' | bash "$GATE" /dev/stdin 2>&1)"; then
  fail "no builder job: stayed green"
fi

# The workflow as committed passes, and workflow-lint reaches the gate.
out="$(bash "$GATE" 2>&1)" || fail "release.yml does not pass: $out"
grep -q 'bash scripts/check-release-order.sh' "$ROOT/Makefile" \
  || fail "the Makefile does not run the gate"

echo "check_release_order_test: ok — the old order and its bypasses are refused; release.yml passes"
