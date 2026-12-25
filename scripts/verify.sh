#!/usr/bin/env bash
# verify.sh — outer boundary for the a2ahub validation graph.
#
# Owns one checkout-scoped accelerator cache, one built CLI artifact and the
# phase telemetry for every validation entrypoint, including harness and live.
# Nested Go commands inherit this environment; none allocates or purges a peer
# cache. GOMODCACHE is deliberately untouched: modules are shared inputs.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
VERIFY_ROOT="$ROOT/.a2a/cache/verify"
MARKER="$VERIFY_ROOT/.a2ahub-verify-cache-v1"
# Pinned tools (`make tools-install`), the main checkout's; prepare_cache_root resolves it.
TOOLS_BIN="$ROOT/.a2a/tools/bin"
# Cap from devkit standards/dev-env.md §1: linter 1 GB. The Go build cache is
# devkit's (~/.devkit/cache/go-build) and scripts/kit/cache-trim.sh bounds it.
MAX_LINT_CACHE_KIB=$((1024 * 1024))
TELEMETRY_LIMIT=2000
# THE HANG LIMIT of one package's test binary (`go test -timeout`). It bounds a
# hang and is not a speed budget: on a loaded host wall time is several times the
# quiet one. Measured 2026-12-24/25 (load 35-195 on 14 cores, one code state):
# the logic tier took 746 s, then was cut at 1200 s with its tests still passing;
# internal/e2e took 265-505 s against Go's 600 s default. The live tier keeps its
# own 210m.
GO_TEST_HANG_LIMIT=60m

# ONE VOCABULARY FOR "I COULD NOT MEASURE THIS", not a second spelling.
#
# This runner referenced `GATE_EXIT_UNMEASURED` with a `:-3` default and never
# had the function that produces it, so the one place it could itself fail to
# measure — a configured lint gate with no linter — said FAIL instead. Every
# other gate in this repository routes through gate-lib, the teeth assert on
# its literal token, and inventing a second wording here is what spec 03 §5
# forbids by name.
#
# Safe to source: the file's own `BASH_SOURCE == $0` guard keeps its teeth from
# running, it defines no name this script already uses, and its only top-level
# effects are zeroing three counters and choosing colours.
# shellcheck source=lib/gate-lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/gate-lib.sh"
# shellcheck source=lib/tree-identity.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/tree-identity.sh"

MODE="${1:-full}"
SCOPED_PACKAGES=()
# Empty by default: Go's test cache answers an unchanged package. A flake probe
# asks for a repeat with A2A_VERIFY_TEST_COUNT=N, which adds -count=N.
SCOPED_TEST_COUNT="${A2A_VERIFY_TEST_COUNT:-}"
if [ "$MODE" = "test" ] || [ "$MODE" = "lint" ]; then
  shift
  SCOPED_PACKAGES=("$@")
fi

now_ms() {
  perl -MTime::HiRes=time -e 'printf "%.0f\n", time() * 1000'
}

fail() {
  echo "verify: FAIL — $*" >&2
  return 1
}

expected_marker() {
  verify_cache_marker "$ROOT"
}

# THE GO BUILD CACHE IS DEVKIT'S, every checkout and worktree shares it.
#
# A cache per worktree multiplied into a measured 129 GB on this host (devkit
# dev-env §1), so GOCACHE is the one mk/kit-go.mk exports,
# ~/.devkit/cache/go-build, bounded by scripts/kit/cache-trim.sh (LR-20, devkit
# R-356). A run outside make defaults to the same path. Go's cache is
# content-addressed, so sharing it cannot change a verdict.
#
# Everything else stays per checkout in VERIFY_ROOT. A shared bin/a2a would let
# one worktree overwrite the binary another's e2e tests run. And the
# golangci-lint cache is NOT safe to share: it replays a package's cached
# issues with the absolute paths of the checkout that first linted it, so the
# path-anchored exclusions in .golangci.project.yml stop matching. Shared, it put 76
# excluded gosec findings from /work into the public projection (2026-10-27).
main_checkout_root() {
  local common
  common="$(git -C "$ROOT" rev-parse --path-format=absolute --git-common-dir 2>/dev/null)" || common=""
  if [ "$(basename "$common")" != ".git" ] || [ ! -d "$common" ]; then
    printf '%s\n' "$ROOT"
    return 0
  fi
  (cd "$(dirname "$common")" && pwd -P)
}

prepare_cache_root() {
  local path canonical existing main
  main="$(main_checkout_root)"
  TOOLS_BIN="$main/.a2a/tools/bin"
  for path in "$ROOT/.a2a" "$ROOT/.a2a/cache" "$VERIFY_ROOT" "$main/.a2a" "$main/.a2a/cache"; do
    if [ -L "$path" ]; then
      fail "$path is a symlink; remove it manually before verification (cache ownership must not escape the checkout)"
      return 1
    fi
  done

  if [ -d "$VERIFY_ROOT" ] && [ ! -f "$MARKER" ]; then
    existing="$(find "$VERIFY_ROOT" -mindepth 1 -maxdepth 1 -print -quit)"
    if [ -n "$existing" ]; then
      fail "$VERIFY_ROOT is non-empty but has no ownership marker; retained untouched for inspection"
      return 1
    fi
  fi

  mkdir -p "$VERIFY_ROOT"
  canonical="$(cd "$VERIFY_ROOT" && pwd -P)"
  if [ "$canonical" != "$VERIFY_ROOT" ]; then
    fail "cache root resolved to $canonical, expected exact project-owned path $VERIFY_ROOT"
    return 1
  fi

  if [ -f "$MARKER" ]; then
    if [ "$(cat "$MARKER")" != "$(expected_marker)" ]; then
      fail "$MARKER does not identify this checkout; retained untouched for inspection"
      return 1
    fi
  else
    expected_marker >"$MARKER"
  fi

  mkdir -p "$VERIFY_ROOT/golangci-lint" "$VERIFY_ROOT/bin"
  configure_go_cache
  export GOLANGCI_LINT_CACHE="$VERIFY_ROOT/golangci-lint"
  export GOWORK=off
  # Verification consumes the already-resolved module graph and never reaches
  # the network. CI downloads modules in an explicit setup step; a fresh local
  # checkout does the same once with `go mod download`.
  export GOPROXY=off
  configure_verify_binary
}

configure_verify_binary() {
  if [ "$MODE" = test ]; then
    # Scoped tests do not run build_cli first. Leaving this variable pointed
    # at a prior full gate lets internal/e2e/TestMain execute stale product
    # code while reporting the current source green. Unset it so TestMain's
    # existing fallback builds exactly the tree being tested.
    unset A2A_VERIFY_BINARY
    return 0
  fi
  export A2A_VERIFY_BINARY="$VERIFY_ROOT/bin/a2a"
}

# THE TOOLCHAIN IS go.mod's, NOT THE HOST'S. CI runs the go.mod version
# (setup-go, go-version-file); a host Go upgraded past it brings a gofmt that
# formats differently, and on 2026-10-27 brew's go1.27 turned the local
# ceiling red on a file CI accepts. GOTOOLCHAIN is Go's own pin; under it
# `go env GOROOT` is the pinned toolchain, which is where check_gofmt takes
# gofmt from. The pinned linter comes first on PATH for the same reason.
pin_go_toolchain() {
  local version
  version="$(sed -n 's/^go \([0-9][0-9.]*\)$/\1/p' "$ROOT/go.mod" 2>/dev/null)"
  [ -n "$version" ] && export GOTOOLCHAIN="go$version"
  export PATH="$TOOLS_BIN:$PATH"
}

configure_go_cache() {
  local expected cache_root
  if [ "${GITHUB_ACTIONS:-}" != "true" ]; then
    pin_go_toolchain
    export GOCACHE="${GOCACHE:-$HOME/.devkit/cache/go-build}"
    echo "verify: $(go env GOVERSION) GOCACHE=$(go env GOCACHE)"
    return 0
  fi
  if [ -z "${GITHUB_WORKSPACE:-}" ]; then
    fail "GITHUB_ACTIONS=true but GITHUB_WORKSPACE is empty"
    return 1
  fi
  # The kit's path, the one mk/kit-go.mk exports on every host and in CI too (devkit R-356):
  # CI restores it with actions/cache, setup-go's own cache is off.
  expected="$HOME/.devkit/cache/go-build"
  if [ "${GOCACHE:-}" != "$expected" ]; then
    fail "GitHub GOCACHE must equal the kit's cache path $expected (got ${GOCACHE:-<empty>})"
    return 1
  fi
  if [ -L "$HOME/.devkit" ] || [ -L "$HOME/.devkit/cache" ] || [ -L "$expected" ]; then
    fail "GitHub cache path may not be a symlink ($expected)"
    return 1
  fi
  mkdir -p "$expected"
  cache_root="$(cd "$expected" && pwd -P)"
  case "$cache_root" in
    "$(cd "$HOME" && pwd -P)"/*) ;;
    *)
      fail "GitHub cache resolved outside HOME: $cache_root"
      return 1
      ;;
  esac
  export GOCACHE="$cache_root"
  echo "verify: GOCACHE=$GOCACHE (the kit's cache, restored by actions/cache for this ephemeral runner)"
}

# THE RECORD GAINS A TREE IDENTITY (release-cost-2026-08 P2). Every reader
# tolerates its absence by construction — internal/lane/telemetry.go unmarshals
# JSON into a struct, so an older line written by an older verify.sh simply
# leaves the field empty, and the ring buffer below still holds thousands of
# them. `""` when the identity could not be computed, which is honest and is
# never equal to a real one, so the guard below cannot fire on it.
append_telemetry() {
  local gate="$1" verdict="$2" duration_ms="$3" sink="${4:-$VERIFY_ROOT/telemetry.jsonl}" at
  at="$(date -u '+%Y-%m-%dT%H:%M:%SZ')"
  printf '{"gate":"%s","verdict":"%s","duration_ms":%s,"mode":"%s","at":"%s","tree":"%s"}\n' \
    "$gate" "$verdict" "$duration_ms" "$MODE" "$at" "${RUN_TREE:-}" >>"$sink"
}

# The optional fourth argument above is the SECOND SINK (release-speed P1 T1):
# stage and spawn rows go to stages.jsonl, never to telemetry.jsonl, because
# ci-parity's telemetry_report counts every "gate" row in telemetry.jsonl as a
# verify.sh phase (the receipt's verify_phases). Same row shape, other file.
stages_sink() { printf '%s\n' "$VERIFY_ROOT/stages.jsonl"; }

# working_tree_delta prints every path this working tree has changed against
# HEAD — staged, unstaged and untracked — one per line.
#
# ONE DEFINITION, TWO QUESTIONS. `lane_files` asks it to decide WHICH GATES a
# diff can reach; `run_tree_identity` asks it to decide WHETHER THIS TREE HAS
# ALREADY BEEN JUDGED. Both need exactly the same set and neither may drift
# from the other, so the porcelain parsing — including the rename case below,
# which cost a real bug to get right — lives here and nowhere else.
#
# `--porcelain=v1 -z` emits a RENAME/COPY as two NUL-terminated tokens:
# "XY <newpath>\0<origpath>\0" — and the ORIGINAL path carries NO "XY "
# prefix. A blanket `sed 's/^...//'` over every token therefore eats three
# characters off it (verified: `git mv original.txt renamed.txt` yielded
# "ginal.txt"), and the deriver then either refuses a path that does not
# exist or, worse, matches a mangled fragment against some unrelated glob.
# Both halves of a rename are real inputs — the old path stops existing and
# the new one starts — so both are reported.
working_tree_delta() {
  git -C "$ROOT" status --porcelain=v1 -z --untracked-files=all |
    while IFS= read -r -d '' record; do
      printf '%s\n' "${record:3}"
      case "${record:0:2}" in
        [RC]*|?[RC])
          IFS= read -r -d '' original || break
          printf '%s\n' "$original"
          ;;
      esac
    done
}

# run_tree_identity — a COMPLETE identity for the tree this run is judging.
#
# HEAD's sha, plus every changed path with the git hash of its CONTENT, plus
# the mode and any explicit LANE_FILES. That is complete rather than
# approximate, and the completeness is the whole point: a tracked file absent
# from `git status` is byte-identical to HEAD by definition, so HEAD plus the
# delta's contents determines the tree exactly.
#
# THIS IS NOT THE CACHE THE EPIC REFUSED, and the difference is not a matter
# of degree. That cache would have keyed on DECLARED inputs — where 63% of
# declarations self-admit reads they cannot name — and then SKIPPED a phase,
# reporting a stored verdict as the current one. A wrong key there is a false
# green. This asks git what the tree is, never a declaration; and it can only
# REFUSE TO DISPATCH, never report a verdict it did not measure. A wrong
# answer here costs one `VERIFY_AGAIN=1`.
run_tree_identity() {
  # `paths` initialised by the assignment below, and the pipeline fed to
  # tree_identity is empty for a clean tree — which is exactly what a ship gate
  # judges, so the identity must be computable for the one tree that matters
  # most. The formula itself lives in scripts/lib/tree-identity.sh, shared with
  # scripts/deliver.sh, so the two cannot drift (fast-loop-2026-10 P1).
  local head paths
  head="$(git -C "$ROOT" rev-parse HEAD 2>/dev/null)" || return 1
  paths="$(working_tree_delta | LC_ALL=C sort -u)" || return 1
  # One line per changed path. A path that is not a readable regular file (a
  # deletion, a directory) is reported by its `absent` line alone —
  # deterministic either way, which is all an identity needs.
  {
    if [ -n "$paths" ]; then
      printf '%s\n' "$paths" |
        while IFS= read -r p; do
          if [ -f "$ROOT/$p" ]; then
            printf '%s %s\n' "$(git -C "$ROOT" hash-object -- "$p" 2>/dev/null || echo unreadable)" "$p"
          else
            printf 'absent %s\n' "$p"
          fi
        done
    fi
  } | tree_identity "$head" "$MODE" "${LANE_FILES:-}"
}

run_phase() {
  local gate="$1" start end rc verdict marker
  shift
  marker="$VERIFY_ROOT/.unmeasured.$$"
  rm -f "$marker"
  # EXPORTED, not a `VAR=v cmd` prefix: several phases are shell FUNCTIONS in
  # this file, and bash keeps a prefix assignment set after a function call
  # rather than restoring it. Explicit export/unset behaves the same way for a
  # function, a `make` child and an external script alike.
  export A2A_UNMEASURED_MARKER="$marker"
  start="$(now_ms)"
  if "$@"; then
    rc=0
  else
    rc=$?
  fi
  end="$(now_ms)"
  unset A2A_UNMEASURED_MARKER
  # THREE VERDICTS, NOT TWO. gate-lib spends exit 3 for "I could not measure
  # this" precisely so it is distinguishable from "I measured it and it is
  # wrong" — and this runner used to record BOTH as `fail`, which erased the
  # distinction at the only place anything reads it back. Every gate_unmeasured
  # inside `make ceiling-check` was being filed as a measured failure.
  #
  # NB the caller still cannot see 3 through `make`: GNU Make turns a recipe's
  # exit 3 into its own exit 2. That is a separate, real defect and it is why
  # the TELEMETRY has to carry the distinction — the exit code cannot.
  verdict=pass
  # THE EXIT CODE IS NOT ENOUGH, AND THIS USED TO BE THE WHOLE TEST.
  #
  # Every REPO_GATES member is dispatched below as `make <gate>`, so make has
  # already turned the gate's exit 3 into its own exit 2 by the time it reaches
  # here — measured 2026-08-23: check-operational-confidence.sh alone exits 3,
  # `make operational-confidence-check` exits 2. So this branch NEVER fired for
  # a repo gate and every one of them was filed as `fail`. The comment above
  # says the telemetry has to carry the distinction because the exit code
  # cannot; it was not carrying it, for the same reason, one layer up.
  #
  # The marker closes it: gate-lib appends to $A2A_UNMEASURED_MARKER whenever
  # gate_unmeasured fires, and an environment variable crosses the make
  # boundary that an exit code does not. A phase that is not a gate-lib gate
  # writes nothing and behaves exactly as before.
  if [ "$rc" -eq "${GATE_EXIT_UNMEASURED:-3}" ]; then
    verdict=unmeasured
  elif [ "$rc" -ne 0 ] && [ -s "$marker" ]; then
    verdict=unmeasured
  elif [ "$rc" -ne 0 ]; then
    verdict=fail
  fi
  rm -f "$marker"
  append_telemetry "$gate" "$verdict" "$((end - start))"
  # COLLECT-ALL IS A MODE OF THIS RUNNER, NOT A SECOND ONE (release-speed P2,
  # spec 02 T1). Inside the static block STATIC_COLLECT=1: a red phase has
  # already written its own telemetry row and printed its own failing lines
  # above, so it is NAMED in STATIC_REDS and the block carries on; the block's
  # two boundaries turn that list into the exit status. Outside the block this
  # branch is dead and the status is returned exactly as before.
  if [ "$rc" -ne 0 ] && [ "${STATIC_COLLECT:-}" = 1 ]; then
    if [ "$verdict" = unmeasured ]; then
      STATIC_REDS+=("$gate (unmeasured)")
    else
      STATIC_REDS+=("$gate")
    fi
    echo "verify: RED $gate ($verdict) - the static block carries on and names every red at its boundary." >&2
    return 0
  fi
  return "$rc"
}

trim_telemetry() {
  local telemetry tmp lines
  for telemetry in "$VERIFY_ROOT/telemetry.jsonl" "$VERIFY_ROOT/stages.jsonl"; do
    [ -f "$telemetry" ] || continue
    lines="$(wc -l <"$telemetry" | tr -d ' ')"
    [ "$lines" -le "$TELEMETRY_LIMIT" ] && continue
    tmp="$VERIFY_ROOT/.telemetry.trim.$$"
    tail -n "$TELEMETRY_LIMIT" "$telemetry" >"$tmp"
    mv "$tmp" "$telemetry"
  done
  return 0
}

bound_accelerators() {
  if command -v golangci-lint >/dev/null 2>&1; then
    bound_cache "$VERIFY_ROOT/golangci-lint" "$MAX_LINT_CACHE_KIB" \
      env GOLANGCI_LINT_CACHE="$VERIFY_ROOT/golangci-lint" golangci-lint cache clean || return 1
  fi
}

# bound_cache DIR CAP_KIB PURGE... — run the tool's own purge when DIR is over
# its cap. PURGE names DIR itself, never the exported variable: in CI GOCACHE
# points at the runner's cache, which is not this one.
bound_cache() {
  local dir="$1" cap="$2" size_after size_before
  shift 2
  [ -d "$dir" ] || return 0
  size_before="$(du -sk "$dir" | awk '{print $1}')"
  [ "$size_before" -le "$cap" ] && return 0

  echo "verify: $dir is ${size_before} KiB (cap ${cap} KiB); using tool-native purge."
  "$@"
  size_after="$(du -sk "$dir" | awk '{print $1}')"
  if [ "$size_after" -gt "$cap" ]; then
    fail "$dir remains ${size_after} KiB after tool-native purge; unknown residue retained, inspect it manually"
    return 1
  fi
  echo "verify: $dir trimmed to ${size_after} KiB."
}

# ── THE REPETITION GUARD (release-cost-2026-08 P2) ───────────────────────────
#
# MEASURED MOTIVATION, not a hunch. On 2026-08-22 `logic-e2e` ran ELEVEN times
# for 2 h 08 min, median 10.8 min, inside a total lane wall time of 4 h 37 min
# — while `.claude/rules/check-convention.md` already said, in prose, to
# iterate with the scoped test and run the lane once at a coherent step. The
# rule existed and was ignored for a whole day, which is what a rule with no
# mechanism does.
#
# THE QUESTION IT ASKS IS DELIBERATELY THE ANSWERABLE ONE: *have I already run
# THIS command over THIS EXACT TREE, and did it pass?* Not "are the declared
# inputs unchanged" — that is the mechanism the epic REFUSED, with evidence,
# because declarations here are known-incomplete. This asks git.
#
# IT JUDGES A RUN BY HAND: a CI runner (GITHUB_ACTIONS), ci-parity
# (VERIFY_AGAIN=1) and devkit's gate runner (KIT_MAKE_PID) are never refused.
#
# AND IT CANNOT TURN A RED VERDICT GREEN, by construction. It has exactly two
# outcomes: refuse to dispatch, or dispatch unchanged. It never skips a phase,
# never reports a stored verdict, and never touches a running gate's result.
# The worst it can do is refuse a run somebody wanted, which costs one
# VERIFY_AGAIN=1 — and the escape says out loud that it was used, so a
# transcript still shows what happened.
#
# CLEANUP STORY: THERE IS NO NEW STATE. The guard reads the telemetry stream
# that already exists, already has a bounded size (TELEMETRY_LIMIT above), and
# is already trimmed on every exit by trim_telemetry. A record ages out of the
# ring buffer and the guard goes quiet on its own. Every state file in this
# repository has a cleanup story; this one's is "it is not a new file".
REPEAT_GUARD_MODES="full validators coverage harness logic-e2e lane-run projection"

# cheaper_than names the command that answers the same question for less, per
# mode. A refusal that only scolds gets bypassed; one that hands over the
# right tool gets used.
cheaper_than() { # $1 = mode
  case "$1" in
    full)       echo "make lane-run — it judges what THIS tree's edits can actually reach, and refuses a path no gate claims rather than falling to the ceiling" ;;
    validators) echo "make lane-run — the derivation selects only the repo gates this diff can actually reach" ;;
    lane-run)   echo "the scoped test for the package you touched: make scoped-test PKG=./internal/<pkg>/..." ;;
    logic-e2e)  echo "ONE path instead of the catalogue: go test -tags=livee2e ./internal/livee2e/ -run '^TestLogicMatrix\$/^paths\$/^group-[0-9]+\$/^<path-id>\$' (local host: ^local-group-[0-9]+\$; one family group: '^TestLogicMatrix\$/^family-A\$', family-B, family-C)" ;;
    projection) echo "bash scripts/check-projection.sh --template-only — the sub-second half, which rehearses the publisher's template projection alone" ;;
    harness)    echo "the one gate's own --teeth: bash scripts/check-<gate>.sh --teeth" ;;
    *)          echo "the scoped test or gate for the thing you actually changed" ;;
  esac
}

# make_target_for — the command an operator would actually retype. A refusal
# that names a target `make` does not have teaches the reader to distrust the
# rest of the message; `verify.sh validators` is reached as `make
# validators-check`, and the mode name is not the target name for five of the
# seven guarded modes.
make_target_for() { # $1 = mode
  case "$1" in
    full)       echo "ceiling-check" ;;
    validators) echo "validators-check" ;;
    harness)    echo "harness-check" ;;
    coverage)   echo "coverage-test" ;;
    projection) echo "projection-check" ;;
    *)          echo "$1" ;;
  esac
}

# _telemetry_field pulls one string field out of a telemetry line. Deliberately
# not jq: this runner has no jq dependency and must work on a bare machine.
_telemetry_field() { # $1 = line, $2 = field
  printf '%s' "$1" | sed -n "s/.*\"$2\":\"\([^\"]*\)\".*/\1/p"
}

# todays_bill — how many times this mode has already run today (UTC) and what
# it cost, in minutes. The sentence nobody had on 2026-08-22.
todays_bill() { # $1 = mode -> "N runs, M min" or empty
  local today runs ms
  today="$(date -u +%Y-%m-%d)"
  [ -f "$VERIFY_ROOT/telemetry.jsonl" ] || return 0
  runs="$(grep -F "\"gate\":\"run:$1\"" "$VERIFY_ROOT/telemetry.jsonl" 2>/dev/null | grep -F "\"at\":\"$today" || true)"
  [ -n "$runs" ] || return 0
  ms="$(printf '%s\n' "$runs" | sed -n 's/.*"duration_ms":\([0-9]*\).*/\1/p' | awk '{t+=$1} END {print t+0}')"
  printf '%s run(s) today costing %s min' "$(printf '%s\n' "$runs" | wc -l | tr -d ' ')" "$((ms / 60000))"
}

repeat_guard() {
  case " $REPEAT_GUARD_MODES " in *" $MODE "*) ;; *) return 0 ;; esac

  # A RUNNER IS NOT AN ITERATING HUMAN, and a gate that refuses to run is the
  # last thing CI should ever do. On a hosted runner the cache is empty anyway,
  # so this is belt and braces — but `ci-parity-check-docker` reuses a NAMED VOLUME
  # between runs, so a second ship gate over an identical clean tree WOULD have
  # met this guard inside the container and reported `make ceiling-check` as exit 1.
  # That is a composed gate blocked by an ergonomics feature, which is not a
  # trade this guard is allowed to make. `ci-parity.sh` exports VERIFY_AGAIN=1
  # for the same reason, one layer up, so that composition is covered whether
  # or not it happens to run under Actions.
  #
  # THE IDENTITY IS COMPUTED FIRST, because only the REFUSAL is the runner's to
  # skip. Returning before it left RUN_TREE empty, and finish() writes no
  # `run:<mode>` row without one, so nothing in the container ever recorded a
  # pass and `make deliver-install` could not accept `make lane-run-docker`: 0 such rows
  # in 2000, read on 2026-10-30 while a stub-fed test said the seam worked.
  RUN_TREE="$(run_tree_identity 2>/dev/null || true)"
  if [ "${GITHUB_ACTIONS:-}" = "true" ]; then
    return 0
  fi
  # THE KIT'S GATE RUNNER IS THE OTHER COMPOSITION. check-select.py (make check,
  # check-full, check-docker, check-only) keeps its own store of green results,
  # so a goal it dispatches is owed a real run; KIT_MAKE_PID is what both of its
  # recipes set and a hand-typed goal does not carry.
  if [ -n "${KIT_MAKE_PID:-}" ]; then
    echo "verify: the repetition guard stepped aside for \`$MODE\` — devkit's gate runner dispatched it (KIT_MAKE_PID) and keeps its own record of green runs."
    return 0
  fi
  [ -n "$RUN_TREE" ] || return 0

  local bill last verdict tree when
  bill="$(todays_bill "$MODE")"

  if [ "${VERIFY_AGAIN:-}" = "1" ]; then
    echo "verify: VERIFY_AGAIN=1 — the repetition guard was BYPASSED for \`$MODE\`${bill:+ ($bill)}. Running anyway."
    return 0
  fi

  last="$(grep -F "\"gate\":\"run:$MODE\"" "$VERIFY_ROOT/telemetry.jsonl" 2>/dev/null | tail -1 || true)"
  [ -n "$last" ] || { [ -n "$bill" ] && echo "verify: \`$MODE\` — $bill."; return 0; }
  verdict="$(_telemetry_field "$last" verdict)"
  tree="$(_telemetry_field "$last" tree)"
  when="$(_telemetry_field "$last" at)"

  # ONLY AFTER A PASS. A re-run following a FAILURE is somebody reading the
  # output again, which is a legitimate thing to want and costs the operator
  # nothing to be wrong about.
  if [ "$verdict" = "pass" ] && [ -n "$tree" ] && [ "$tree" = "$RUN_TREE" ]; then
    echo "verify: REFUSING to re-run \`$MODE\` — this exact tree already passed it at $when." >&2
    echo "        Not 'the same files': the SAME BYTES. HEAD is unchanged and every path git reports as" >&2
    echo "        modified hashes identically to that run, so there is nothing new for $MODE to judge." >&2
    [ -n "$bill" ] && echo "        Already spent: $bill." >&2
    echo "        Iterate with: $(cheaper_than "$MODE")" >&2
    echo "        Run it anyway with: VERIFY_AGAIN=1 make $(make_target_for "$MODE")   (it will say that you did)" >&2
    # NOTHING RAN, SO NOTHING MAY BE RECORDED. `trap finish EXIT` is installed
    # before this function is called, so this `exit` fires finish(), which sees
    # RUN_TREE and RUN_STARTED_MS both set and would append `run:<mode> fail`
    # for a run that never happened. The next invocation would then read that
    # `fail`, find the `verdict = pass` clause false, and DISPATCH — with no
    # VERIFY_AGAIN=1 and no BYPASSED line. A straight retry would slip through
    # every other time, silently, which is precisely what the escape exists to
    # make visible. It would also count each refusal into todays_bill as an
    # expensive run. Found by review, reproduced by tooth P2h, which is the
    # only one here that goes through the trap rather than around it.
    REPEAT_REFUSED=1
    exit 1
  fi
  [ -n "$bill" ] && echo "verify: \`$MODE\` — $bill. Iterate with: $(cheaper_than "$MODE")"
  return 0
}

finish() {
  local command_status=$? maintenance_status=0
  set +e
  # THE RUN RECORD, written before the trim so it ages out with everything
  # else. It is what repeat_guard reads next time, and it is the ONLY new
  # thing P2 writes anywhere.
  #
  # REPEAT_REFUSED is the guard saying "I refused; nothing ran". Without that
  # third condition the refusal's own `exit 1` lands here and records a failed
  # run, which the next invocation reads as "the last attempt was not a pass"
  # and lets through — the guard defeating itself on alternate attempts. Tooth
  # P2h holds it, by running the whole trap sequence three times.
  if [ -n "${RUN_TREE:-}" ] && [ -n "${RUN_STARTED_MS:-}" ] && [ -z "${REPEAT_REFUSED:-}" ]; then
    if [ "$command_status" -eq 0 ]; then
      append_telemetry "run:$MODE" pass "$(( $(now_ms) - RUN_STARTED_MS ))"
    else
      append_telemetry "run:$MODE" fail "$(( $(now_ms) - RUN_STARTED_MS ))"
    fi
  fi
  trim_telemetry
  maintenance_status=$?
  if [ "$maintenance_status" -eq 0 ]; then
    bound_accelerators
    maintenance_status=$?
  fi
  set -e
  trap - EXIT
  if [ "$command_status" -ne 0 ]; then
    exit "$command_status"
  fi
  exit "$maintenance_status"
}

check_gofmt() {
  local unformatted
  unformatted="$("$(go env GOROOT)/bin/gofmt" -l .)"
  if [ -n "$unformatted" ]; then
    echo "check: gofmt -l found unformatted file(s):" >&2
    printf '%s\n' "$unformatted" >&2
    return 1
  fi
}

check_lint() {
  if [ ! -f .golangci.project.yml ]; then
    return 0
  fi
  if ! command -v golangci-lint >/dev/null 2>&1; then
    # A configured lint gate that silently skips is a hole, not a gate — and
    # one that says FAIL is a different hole: it claims the code was linted and
    # found wanting, when nothing was linted at all. UNMEASURED is both loud and
    # true, and gate_summary already makes it dominate a mixed run
    # (release-cost-2026-08 P3).
    gate_unmeasured "check: .golangci.project.yml exists but golangci-lint is not on PATH, so THE CODE WAS NOT LINTED. This is not a clean lint and not a finding. Install it, or remove .golangci.project.yml if the gate is meant to be gone."
    return "$GATE_EXIT_UNMEASURED"
  fi
  # A different linter is a different verdict: its own rules, and the gofmt of
  # the Go it was built with. Locally, only the version CI installs may judge.
  local want have
  if [ "${GITHUB_ACTIONS:-}" != "true" ]; then
    want="$(ci_golangci_version)"
    have="$(golangci-lint version 2>/dev/null | sed -nE 's/.*has version v?([0-9][0-9.]*).*/v\1/p')"
    if [ -z "$want" ] || [ "$have" != "$want" ]; then
      gate_unmeasured "check: golangci-lint ${have:-<unknown>} at $(command -v golangci-lint) is not the ${want:-<unreadable>} CI lints with, so THE CODE WAS NOT LINTED the way CI will lint it. Run \`make tools-install\` (installs CI's pin into $TOOLS_BIN)."
      return "$GATE_EXIT_UNMEASURED"
    fi
  fi
  # The packages to lint are the arguments (`verify.sh lint ./pkg...`, what
  # `make go-project-check` hands it for a light check); none means the whole module.
  if [ "$#" -eq 0 ]; then
    set -- ./...
  fi
  # Waits for golangci-lint's one host lock instead of failing after 5 s
  # (mk/kit-go.mk says why, FB-768); --allow-parallel-runners would drop it.
  golangci-lint run --allow-serial-runners -c .golangci.project.yml "$@"
}

# The golangci-lint version CI installs: the tag in ci.yml's install.sh URL.
ci_golangci_version() {
  grep -hoE 'golangci-lint/v[0-9]+(\.[0-9]+)*/install\.sh' "$ROOT/.github/workflows/ci.yml" 2>/dev/null \
    | sed -E 's#golangci-lint/(v[0-9.]+)/install\.sh#\1#' | sort -u | sed -n '1p'
}

# THE STATIC BLOCK (release-speed P2, spec 02 T1). One roster, two cost tiers:
# REPO_GATES is the membership (`make repo-gates-list`), REPO_GATES_SLOW only
# decides which tier a member runs in. Reds are collected across a tier
# (STATIC_COLLECT, see run_phase) and judged at its boundary.
STATIC_REDS=()
STATIC_ALL_GATES=""
STATIC_FAST_GATES=""
STATIC_SLOW_GATES=""

# split_repo_gates fills the three lists above, REPO_GATES order kept. A name in
# REPO_GATES_SLOW that REPO_GATES does not carry is REFUSED: the slow list is a
# cost list, and one that could name a gate the roster lacks would be a second
# roster.
split_repo_gates() {
  local gate slow
  STATIC_ALL_GATES="$(make --no-print-directory -s repo-gates-list)"
  slow="$(make --no-print-directory -s repo-gates-slow-list)"
  for gate in $slow; do
    case " $STATIC_ALL_GATES " in
      *" $gate "*) ;;
      *)
        fail "REPO_GATES_SLOW names '$gate', which is not in REPO_GATES: the slow list orders the roster, it never adds to it"
        return 1
        ;;
    esac
  done
  STATIC_FAST_GATES=""
  STATIC_SLOW_GATES=""
  for gate in $STATIC_ALL_GATES; do
    case " $slow " in
      *" $gate "*) STATIC_SLOW_GATES="$STATIC_SLOW_GATES $gate" ;;
      *) STATIC_FAST_GATES="$STATIC_FAST_GATES $gate" ;;
    esac
  done
}

run_repo_gates() {
  local gate
  for gate in "$@"; do
    run_phase "$gate" make --no-print-directory "$gate"
  done
}

# static_boundary exits 1 naming every red collected so far; $1 says what did
# not run because of it. The last line is the one a reader greps for.
static_boundary() {
  local n="${#STATIC_REDS[@]}" joined="" red
  if [ "$n" -eq 0 ]; then
    return 0
  fi
  for red in "${STATIC_REDS[@]}"; do
    joined="${joined:+$joined, }$red"
  done
  echo "static block: $1 did not run." >&2
  echo "static block: $n red: $joined" >&2
  exit 1
}

harness_stamp() {
  # The version this shared binary claims to be, read from the product rather
  # than repeated here.
  #
  # It used to be the literal 0.1.0, and that number silently disabled a whole
  # generation of tests. internal/e2e execs THIS binary whenever
  # A2A_VERIFY_BINARY is exported — which is every verify.sh mode except
  # MODE=test — and every verb authoring event/v2 (`contract activate`,
  # `verify --verdict`, `close --verdict`) is refused when the binary is older
  # than the space's floor (CC-085). A binary stamped 0.1.0 against a floor of
  # 0.19.0 cannot run any of them, so the tier stayed green by never reaching
  # them: agent-exchange-2026-08 B33, and the reason three defects that tier
  # was built to catch survived a green ceiling.
  #
  # internal/e2e/main_test.go's own fallback build derives its stamp from
  # contract.ContractPublicationFloor, which is a plain alias of
  # version.OperationalConfidenceFloor (publication_plan.go:34). Reading the
  # aliased constant here is reading the SAME value, so the two builds cannot
  # drift into stamping different binaries for the same test run.
  # Read from the SOURCE FILE, not from `go doc`.
  #
  # `go doc` asks the toolchain, and the toolchain needs a resolvable module
  # graph — which is exactly what a fresh CI checkout does not reliably have
  # before anything has been built. It returned nothing on GitHub Actions for
  # both the private repo and the v0.19.10 candidate branch, on a tree where
  # the identical query succeeds locally, and the whole downstream failure
  # (`no match for a2a 0.19.0` in TestT3Scripts) was that empty answer wearing
  # a disguise. The constant is a plain literal in one file; reading the file
  # needs no module graph, no cache, and no network, and it cannot disagree
  # with what the compiler will see.
  local floor_file="$ROOT/internal/version/operationalconfidence.go"
  local stamp
  stamp="$(sed -n 's/^const OperationalConfidenceFloor = "\(.*\)"$/\1/p' "$floor_file" 2>/dev/null | sed -n '1p')"
  if [ -z "$stamp" ]; then
    echo "verify.sh: cannot read OperationalConfidenceFloor from $floor_file — refusing to guess the harness stamp." >&2
    echo "           A wrong stamp does not fail loudly; it makes event/v2 verbs unreachable and the tier green (B33)." >&2
    return 1
  fi
  printf '%s' "$stamp"
}

build_cli() {
  # This is a synthetic test artifact with an explicit version. VCS stamping
  # adds no information, and Go 1.26's stamp resolver writes a revision stat
  # entry to the shared GOMODCACHE. Disabling it at the owning build command
  # keeps that shared input read-only inside agent sandboxes.
  # The stamp is resolved into a VARIABLE first, and checked, because
  # harness_stamp's own refusal used to be unreachable: called inside
  # `$(...)`, its `exit 1` killed only the subshell and the build carried on
  # with an EMPTY version stamp. The guard printed its warning and the run
  # continued, failing ten minutes later in tests that never mention versions.
  # A guard that cannot stop the thing it guards is decoration.
  local stamp
  if ! stamp="$(harness_stamp)"; then
    echo "verify.sh: refusing to build the shared CLI without a harness stamp." >&2
    exit 1
  fi
  go build -buildvcs=false -ldflags "-X main.version=$stamp" -o "$A2A_VERIFY_BINARY" ./cmd/a2a
}

run_go_tests() {
  # -timeout goes BEFORE the package: internal/lane takes the line's last
  # non-flag word as the tree it reads.
  go test -timeout "$GO_TEST_HANG_LIMIT" ./... -race -covermode=atomic -coverprofile=coverage.out
}

# scoped_test_args fills SCOPED_ARGS with the flags run_scoped_tests passes.
# Unset knobs leave the argv byte-identical to what it was before they existed.
scoped_test_args() {
  SCOPED_ARGS=(-race)
  if [ -n "$SCOPED_TEST_COUNT" ]; then
    SCOPED_ARGS+=("-count=$SCOPED_TEST_COUNT")
  fi
  if [ -n "${A2A_VERIFY_TEST_RUN:-}" ]; then
    SCOPED_ARGS+=(-run "$A2A_VERIFY_TEST_RUN")
  fi
  # release-speed P1 T0: let a coder see `--- PASS:` and build the livee2e tag
  # through the owned environment instead of a bare `go test`.
  if [ "${A2A_VERIFY_TEST_VERBOSE:-}" = 1 ]; then
    SCOPED_ARGS+=(-v)
  fi
  if [ -n "${A2A_VERIFY_TEST_TAGS:-}" ]; then
    SCOPED_ARGS+=("-tags=$A2A_VERIFY_TEST_TAGS")
  fi
}

run_scoped_tests() {
  local SCOPED_ARGS
  scoped_test_args
  # A -timeout among the flags after the limit would win: go takes the last one.
  go test "${SCOPED_PACKAGES[@]}" -timeout "$GO_TEST_HANG_LIMIT" "${SCOPED_ARGS[@]}"
}

validate_scoped_packages() {
  local pkg
  case "$SCOPED_TEST_COUNT" in
    '') ;;
    *[!0-9]*|0)
      fail "A2A_VERIFY_TEST_COUNT must be a positive integer (got $SCOPED_TEST_COUNT)"
      return 1
      ;;
  esac
  case "${A2A_VERIFY_TEST_TAGS:-}" in
    ''|livee2e) ;;
    *)
      fail "A2A_VERIFY_TEST_TAGS accepts only livee2e (got $A2A_VERIFY_TEST_TAGS)"
      return 1
      ;;
  esac
  if [ "${#SCOPED_PACKAGES[@]}" -eq 0 ]; then
    fail "scoped test mode requires at least one ./package pattern"
    return 1
  fi
  for pkg in "${SCOPED_PACKAGES[@]}"; do
    case "$pkg" in
      ./*) ;;
      *)
        fail "scoped test package must start with ./ (got $pkg)"
        return 1
        ;;
    esac
  done
}

# validate_lint_packages: `verify.sh lint` takes ./package patterns or none (the
# whole module). A flag or an absolute path would let a caller change which
# config or files judge, so anything not rooted at ./ is refused.
validate_lint_packages() {
  local pkg
  for pkg in ${SCOPED_PACKAGES[@]+"${SCOPED_PACKAGES[@]}"}; do
    case "$pkg" in
      ./*) ;;
      *)
        fail "lint package must start with ./ (got $pkg)"
        return 1
        ;;
    esac
  done
}

run_live_tests() {
  if [ ! -f go.mod ]; then
    echo "live-e2e: no go.mod — nothing to run." >&2
    return 2
  fi
  # Must stay above liveRunCeiling (runner_live_test.go) — the run's own
  # deadline has to expire first so the report still renders. Guarded by
  # TestLiveTimeoutCoversTheRunCeiling.
  # No -count flag: livee2e.TestFreshRunKey reads A2A_LIVE_E2E_FRESH_RUN, so a fresh
  # value per run is what keeps Go's test cache from answering a provider-facing tier.
  export A2A_LIVE_E2E_FRESH_RUN="$$-$(date +%s)"
  go test ./internal/livee2e/... -tags=livee2e -v -timeout 210m
}

run_logic_tests() {
  if [ ! -f go.mod ]; then
    echo "logic-e2e: no go.mod — nothing to run." >&2
    return 2
  fi
  # spec 09 §5a / plan D-5: TestLogicMatrix and its three siblings never call
  # LoadConfig and never read an A2A_LIVE_E2E_* variable — they stand a space
  # up on a local bare git repo and an in-process host stand-in, so unlike
  # TestLiveMatrix they need no credentials, no network and no candidate.
  # That is why this lane runs INSIDE `full` rather than being fenced away
  # from it like `live-e2e`. -run is scoped to exactly these four names —
  # widening it is how `full` would end up running the live matrix instead.
  #
  # -race, unlike the live lane. run_live_tests omits it for two reasons this
  # lane has neither of: a multi-hour instrumented run is genuinely expensive,
  # and that tier is network-bound anyway. Here the harness drives an
  # in-process HTTP host whose handlers run concurrently with the test, and
  # the harness's own scenario code uses goroutines — so this is exactly the
  # surface -race exists for, at a cost of seconds. `check` promises a raced
  # Go suite; a lane inside it that quietly opted out would be the promise
  # narrowing without anyone deciding to narrow it.
  #
  # -v and the timeout are BOTH load-bearing, and neither is a style choice.
  # `go test` discards a passing package's stdout unless -v is set (verified
  # directly), and spec 09 D-7's LOGIC_TIER_ROWS_SHA256 marker reaches the
  # release-evidence contract only by being IN this transcript. Without -v the
  # marker is emitted and thrown away, and the release gate reds with no
  # explanation an operator could act on.
  #
  # The timeout is GO_TEST_HANG_LIMIT, a CEILING against a hang and not a budget
  # (the matrix is ~5m on a quiet host and several times that on a loaded one).
  # A slow tier is answered by making it faster, never by this number.
  # -skip, NOT a four-name -run allowlist, and the difference was 22 tests.
  #
  # Until 2026-08-29 this line named four tests explicitly. NINE test files in
  # this package carry `//go:build livee2e` and they declare 27 tests between
  # them, so an allowlist of four meant 22 of them ran NOWHERE — not here, not
  # in `go-test` (the build tag excludes them there), not in CI. A test that no
  # lane executes is not a slower test, it is an absent one, and nothing said so.
  #
  # COUNT IT WITH `go test -list`, NOT WITH grep. A first pass here claimed 77
  # by grepping every file that MENTIONS `//go:build livee2e`; six of those
  # mention it in prose — two of them in a sentence saying the file does not
  # carry the tag — and only nine carry it as a real constraint on line 1.
  # `go test -tags=livee2e -list '.*'` minus the untagged run is the number, and
  # it is 27.
  #
  # MEASURED before changing it, raced and offline with no credentials: the
  # previously-unreached set is 321 passing assertions (subtests included) in
  # 23 s, zero failures, zero skips. 14.2 s of that is
  # TestReadBoundRefusesRatherThanTruncates alone, which is deliberately slow.
  # So the allowlist was hiding 22 tests to save twenty-odd seconds against a
  # lane whose matrix already costs ~5 minutes.
  #
  # The inversion is the point: an allowlist goes stale silently every time
  # someone adds a test, and a DENYLIST of one cannot. TestLiveMatrix is the
  # only thing that must not run here — it is the real-GitHub tier, it needs
  # credentials, and it calls run.Abort rather than t.Skip when they are absent,
  # so it cannot be trusted to exclude itself. Everything else in the tag is by
  # definition offline-capable or it would not have passed this measurement.
  #
  # The transcript is kept (release-speed P1 T2) so logic_stage_rows can turn
  # its `logic-stage:` and `logic-spawns:` lines into stages.jsonl rows. stdout
  # only, through tee, so the D-7 marker still reaches the caller's stdout.
  # pipefail is on, so the pipeline's status is go test's, not tee's; run_phase
  # calls this inside `if`, so `set -e` does not abort before the rows are
  # written on a red run.
  local log rc=0
  log="$VERIFY_ROOT/.logic-e2e.$$.log"
  # The cap is explicit (release-speed P3 T1): inside the host queue go test's
  # -parallel default is GOMAXPROCS, which the shim sets to the grant, so this
  # changes no value; it makes the binding cap visible where the tier starts.
  # Outside the queue the variable is unset and go test's default stays.
  # No -count flag: see run_live_tests; a fresh A2A_LIVE_E2E_FRESH_RUN keeps the cache from answering.
  export A2A_LIVE_E2E_FRESH_RUN="$$-$(date +%s)"
  # shellcheck disable=SC2086 # empty when unset: two words or none, on purpose
  go test ./internal/livee2e/... -tags=livee2e -race -v -skip '^TestLiveMatrix$' -timeout "$GO_TEST_HANG_LIMIT" ${HEAVY_RUN_CORES:+-parallel "$HEAVY_RUN_CORES"} | tee "$log" || rc=$?
  logic_stage_rows "$log"
  rm -f "$log"
  return "$rc"
}

# logic_stage_rows <path> reads a logic-tier transcript and appends to the
# stages sink (never telemetry.jsonl):
#   - one row per `logic-stage: <stage> <start|end> +<s>` stage:
#     gate "logic-e2e:<stage>", duration_ms = end - start, verdict pass when
#     both edges exist, unmeasured when only start does;
#   - per `logic-spawns: <verb> n=<c> total=<s> mean=<ms>` line two rows:
#     gate "logic-spawns:<verb>" (duration_ms = total) and
#     gate "logic-spawns-n:<verb>" whose duration_ms carries the COUNT.
# No such line, no row. The sink is read by people and by P3/P4, never by
# `make lane-list`'s medians.
logic_stage_rows() {
  local log="$1" gate verdict ms sink
  [ -f "$log" ] || return 0
  sink="$(stages_sink)"
  while read -r gate verdict ms; do
    [ -n "$gate" ] || continue
    append_telemetry "$gate" "$verdict" "$ms" "$sink"
  done < <(awk '
    function clean(v) { gsub(/[^A-Za-z0-9_.:<>-]/, "", v); return v }
    /^logic-stage: / {
      st = clean($2); edge = $3; off = $4; sub(/^\+/, "", off)
      if (st == "" || (edge != "start" && edge != "end") || off !~ /^[0-9]+(\.[0-9]+)?$/) next
      if (!(st in seen)) { seen[st] = 1; order[++ns] = st }
      if (edge == "start" && !(st in s)) s[st] = off + 0
      if (edge == "end") e[st] = off + 0
      next
    }
    /^logic-spawns: / {
      verb = clean($2); n = $3; tot = $4
      sub(/^n=/, "", n); sub(/^total=/, "", tot)
      if (verb == "" || n !~ /^[0-9]+$/ || tot !~ /^[0-9]+(\.[0-9]+)?$/) next
      printf "logic-spawns:%s pass %d\n", verb, tot * 1000 + 0.5
      printf "logic-spawns-n:%s pass %d\n", verb, n
    }
    END {
      for (i = 1; i <= ns; i++) {
        st = order[i]
        if (!(st in s)) continue
        if (st in e) printf "logic-e2e:%s pass %d\n", st, (e[st] - s[st]) * 1000 + 0.5
        else printf "logic-e2e:%s unmeasured 0\n", st
      }
    }' "$log")
}

# phase_is_dispatchable — can run_derived_phase actually execute this name?
#
# The explicit cases first, then whether the Makefile DEFINES a target of that
# name. The question is "does a recipe exist", and the answer is the target
# definition — NOT `.PHONY` membership, which is orthogonal bookkeeping about
# file-vs-task and says nothing about whether `make <name>` runs.
#
# The first draft asked `.PHONY`, and this refusal — the one that exists to stop
# a silent drop — became a FALSE REFUSAL on its first real lane, against
# `runner-economics-check`. Three REPO_GATES targets are outside `.PHONY` today
# (dashboard-props-check, card-content-check, runner-economics-check), all of them perfectly
# runnable. A guard that reads a proxy for the fact instead of the fact is the
# same defect one layer up.
phase_is_dispatchable() {
  case "$1" in
    build-cli|gofmt|vet|golangci-lint|go-test|coverage-policy|logic-e2e|harness-teeth|live-e2e|go-test-scoped:*) return 0 ;;
  esac
  grep -qE "^$1:" "$ROOT/Makefile"
}

# go_test_lines_without_timeout FILE prints `<line>: <text>` for every `go test`
# command in FILE that names no -timeout. A comment or a quoted message that only
# mentions `go test` is not a command; a `$(go test` inside quotes is one.
go_test_lines_without_timeout() {
  awk '
    /^[[:space:]]*#/ { next }
    {
      code = $0
      gsub(/"(\\.|[^"\\])*"|\047[^\047]*\047/, "\"\"", code)
      sub(/[[:space:]]#.*$/, "", code)
      if ($0 ~ /\$\(go test/) code = $0
      if (code !~ /(^|[[:space:];&|(])go test([[:space:];&|)]|$)/) next
      if (code ~ /(^|[[:space:]])-timeout([[:space:]=]|$)/) next
      printf "%d: %s\n", NR, $0
    }' "$1"
}

# NO `go test` HERE RUNS ON GO'S 10-MINUTE DEFAULT, and each tier passes the one
# hang limit to the binary it starts.
teeth_go_test_hang_limit() {
  local dir="$1" found lines gt='go test' run_output tier
  mkdir -p "$dir/bin" "$dir/work" "$dir/vroot"

  printf '%s\n' \
    "$gt ./..." \
    "  $gt \"\$pkg\" -race" \
    "run_phase x $gt ./a -race  # -timeout only in a comment" \
    "out=\"\$($gt ./...)\"" \
    "$gt ./... -timeout \"\$LIMIT\"" \
    "$gt ./... -timeout=5m | tee log" \
    "echo \"iterate with: $gt ./x\"" \
    "# $gt ./..." \
    'go vet ./...' >"$dir/fixture.sh"
  found="$(go_test_lines_without_timeout "$dir/fixture.sh")"
  lines="$(awk -F: '{printf "%s ", $1}' <<<"$found")"
  if [ "$lines" != "1 2 3 4 " ]; then
    echo "verify --teeth: FAIL — a go test line with no -timeout must be refused, lines 1-4 of the fixture and no other; got [$lines]:" >&2
    echo "$found" >&2
    return 1
  fi
  found="$(go_test_lines_without_timeout "$ROOT/scripts/verify.sh")"
  if [ -n "$found" ]; then
    echo "verify --teeth: FAIL — these go test lines of scripts/verify.sh name no -timeout, so they run on Go's 10-minute default; pass \$GO_TEST_HANG_LIMIT:" >&2
    echo "$found" >&2
    return 1
  fi

  printf '#!/bin/sh\necho "$*"\n' >"$dir/bin/go"
  chmod +x "$dir/bin/go"
  : >"$dir/work/go.mod"
  for tier in run_go_tests run_scoped_tests run_logic_tests; do
    run_output="$(cd "$dir/work" && PATH="$dir/bin:$PATH" VERIFY_ROOT="$dir/vroot" MODE=teeth RUN_TREE="" \
      SCOPED_PACKAGES=(./x) && "$tier")"
    case " $run_output " in
      *" -timeout 60m "*) ;;
      *)
        echo "verify --teeth: FAIL — $tier must start go test with -timeout 60m; it started: $run_output" >&2
        return 1
        ;;
    esac
  done
  echo "verify --teeth: every go test line names its -timeout, and the coverage, scoped and logic tiers start it with the 60m hang limit."
}

run_teeth() {
  local tmp="$1" fixture_root foreign out rc
  mkdir -p "$tmp/project/scripts"
  fixture_root="$(cd "$tmp/project" && pwd -P)"
  cp "$0" "$fixture_root/scripts/verify.sh"

  # The helper functions are tested in this process against a runner-created
  # fixture; production never accepts an environment-selected cleanup root.
  foreign="$tmp/foreign"
  mkdir -p "$foreign"
  mkdir -p "$fixture_root/.a2a/cache"
  ln -s "$foreign" "$fixture_root/.a2a/cache/verify"
  set +e
  out="$(ROOT="$fixture_root" VERIFY_ROOT="$fixture_root/.a2a/cache/verify" MARKER="$fixture_root/.a2a/cache/verify/.a2ahub-verify-cache-v1" prepare_cache_root 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ] || ! grep -q "is a symlink" <<<"$out"; then
    echo "verify --teeth: FAIL — symlinked cache root was not refused:" >&2
    echo "$out" >&2
    return 1
  fi
  if [ -n "$(find "$foreign" -mindepth 1 -print -quit)" ]; then
    echo "verify --teeth: FAIL — refusing the symlink modified its target." >&2
    return 1
  fi

  rm "$fixture_root/.a2a/cache/verify"
  mkdir -p "$fixture_root/.a2a/cache/verify"
  printf 'foreign\n' >"$fixture_root/.a2a/cache/verify/unknown"
  set +e
  out="$(ROOT="$fixture_root" VERIFY_ROOT="$fixture_root/.a2a/cache/verify" MARKER="$fixture_root/.a2a/cache/verify/.a2ahub-verify-cache-v1" prepare_cache_root 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ] || ! grep -q "non-empty but has no ownership marker" <<<"$out"; then
    echo "verify --teeth: FAIL — unowned non-empty root was not refused:" >&2
    echo "$out" >&2
    return 1
  fi
  if [ ! -f "$fixture_root/.a2a/cache/verify/unknown" ]; then
    echo "verify --teeth: FAIL — unowned residue was deleted." >&2
    return 1
  fi

  rm "$fixture_root/.a2a/cache/verify/unknown"
  if ! out="$(ROOT="$fixture_root" VERIFY_ROOT="$fixture_root/.a2a/cache/verify" MARKER="$fixture_root/.a2a/cache/verify/.a2ahub-verify-cache-v1" prepare_cache_root 2>&1)"; then
    echo "verify --teeth: FAIL — an empty exact project root was not accepted:" >&2
    echo "$out" >&2
    return 1
  fi
  if [ ! -f "$fixture_root/.a2a/cache/verify/.a2ahub-verify-cache-v1" ]; then
    echo "verify --teeth: FAIL — accepted cache root has no ownership marker." >&2
    return 1
  fi

  # A WORKTREE'S GO CACHE IS DEVKIT'S, SHARED; ITS BINARY IS ITS OWN.
  local wt_fx
  mkdir -p "$tmp/main"
  git -C "$tmp/main" init -q
  git -C "$tmp/main" -c user.email=teeth@a2ahub -c user.name=teeth commit -q --allow-empty -m init
  git -C "$tmp/main" worktree add -q --detach "$tmp/wt"
  wt_fx="$(cd "$tmp/wt" && pwd -P)"
  # GOCACHE unset in the subshell, not as a prefix: a prefix on a function call
  # is restored on return, and the printf below would read the caller's value.
  if ! out="$(unset GOCACHE; ROOT="$wt_fx" VERIFY_ROOT="$wt_fx/.a2a/cache/verify" MARKER="$wt_fx/.a2a/cache/verify/.a2ahub-verify-cache-v1" GITHUB_ACTIONS= \
      prepare_cache_root >/dev/null && printf '%s\n%s\n%s\n' "$GOCACHE" "$A2A_VERIFY_BINARY" "$GOLANGCI_LINT_CACHE")"; then
    echo "verify --teeth: FAIL — a worktree's cache roots were not accepted." >&2
    return 1
  fi
  if [ "$out" != "$HOME/.devkit/cache/go-build"$'\n'"$wt_fx/.a2a/cache/verify/bin/a2a"$'\n'"$wt_fx/.a2a/cache/verify/golangci-lint" ]; then
    echo "verify --teeth: FAIL — a worktree must share devkit's GOCACHE and keep its own binary and lint cache; got:" >&2
    echo "$out" >&2
    return 1
  fi

  # A CACHE OVER ITS CAP IS PURGED BY ITS TOOL; RESIDUE IT CANNOT CLEAR FAILS.
  local cap_fx
  cap_fx="$tmp/cap"
  mkdir -p "$cap_fx"
  head -c 65536 /dev/zero >"$cap_fx/blob"
  if ! ( bound_cache "$cap_fx" 32 rm -f "$cap_fx/blob" ) >/dev/null 2>&1 || [ -e "$cap_fx/blob" ]; then
    echo "verify --teeth: FAIL — a cache over its cap was not purged by the command given." >&2
    return 1
  fi
  head -c 65536 /dev/zero >"$cap_fx/blob"
  if ( bound_cache "$cap_fx" 32 true ) >/dev/null 2>&1; then
    echo "verify --teeth: FAIL — a cache still over its cap after the purge was accepted." >&2
    return 1
  fi

  # A LINTER THAT IS NOT CI'S DOES NOT JUDGE LOCALLY.
  local lint_fx rc
  lint_fx="$tmp/lint"
  mkdir -p "$lint_fx/bin"
  touch "$lint_fx/.golangci.project.yml"
  printf '#!/bin/sh\necho "golangci-lint has version 2.15.0 built with go1.27.2"\n' >"$lint_fx/bin/golangci-lint"
  chmod +x "$lint_fx/bin/golangci-lint"
  rc=0
  (cd "$lint_fx" && PATH="$lint_fx/bin:$PATH" GITHUB_ACTIONS= A2A_UNMEASURED_MARKER= check_lint) >/dev/null 2>&1 || rc=$?
  if [ "$rc" -ne "$GATE_EXIT_UNMEASURED" ]; then
    echo "verify --teeth: FAIL — a golangci-lint that is not CI's pin was allowed to judge (exit $rc, want $GATE_EXIT_UNMEASURED)." >&2
    return 1
  fi

  # `lint [./pkg...]` (what `make go-project-check` calls): the packages reach the
  # project config's run unchanged, none means the whole module, and a flag-shaped
  # or absolute package is refused before any linter runs.
  printf '#!/bin/sh\nprintf "%%s\\n" "$*" >"$0.args"\n' >"$lint_fx/bin/golangci-lint"
  (cd "$lint_fx" && PATH="$lint_fx/bin:$PATH" GITHUB_ACTIONS=true check_lint ./internal/cli ./cmd/a2a) >/dev/null 2>&1 || true
  # golangci-lint holds one lock per host and by default gives up after 5 s, so
  # another checkout's lint would red this one.
  if ! grep -q -- '--allow-serial-runners' "$lint_fx/bin/golangci-lint.args" 2>/dev/null; then
    echo "verify --teeth: FAIL — lint does not wait for another golangci-lint on this host (--allow-serial-runners is missing)." >&2
    return 1
  fi
  if [ "$(cat "$lint_fx/bin/golangci-lint.args" 2>/dev/null)" != "run --allow-serial-runners -c .golangci.project.yml ./internal/cli ./cmd/a2a" ]; then
    echo "verify --teeth: FAIL — lint did not hand its packages to the project-config golangci-lint run." >&2
    return 1
  fi
  (cd "$lint_fx" && PATH="$lint_fx/bin:$PATH" GITHUB_ACTIONS=true check_lint) >/dev/null 2>&1 || true
  if [ "$(cat "$lint_fx/bin/golangci-lint.args" 2>/dev/null)" != "run --allow-serial-runners -c .golangci.project.yml ./..." ]; then
    echo "verify --teeth: FAIL — lint with no package did not lint the whole module." >&2
    return 1
  fi
  SCOPED_PACKAGES=(-c /etc/other.yml)
  if validate_lint_packages >/dev/null 2>&1; then
    echo "verify --teeth: FAIL — a flag-shaped lint package was accepted." >&2
    return 1
  fi
  SCOPED_PACKAGES=(./internal/cli ./cmd/a2a)
  if ! validate_lint_packages; then
    echo "verify --teeth: FAIL — valid lint packages were refused." >&2
    return 1
  fi

  SCOPED_PACKAGES=()
  if validate_scoped_packages >/dev/null 2>&1; then
    echo "verify --teeth: FAIL — empty scoped package set was accepted." >&2
    return 1
  fi
  SCOPED_PACKAGES=(-run)
  if validate_scoped_packages >/dev/null 2>&1; then
    echo "verify --teeth: FAIL — flag-shaped scoped package was accepted." >&2
    return 1
  fi
  SCOPED_PACKAGES=(./internal/cache/...)
  if ! validate_scoped_packages; then
    echo "verify --teeth: FAIL — valid scoped package was refused." >&2
    return 1
  fi

  MODE=test
  A2A_VERIFY_BINARY="$tmp/stale-a2a"
  configure_verify_binary
  if [ -n "${A2A_VERIFY_BINARY+x}" ]; then
    echo "verify --teeth: FAIL — scoped test mode retained a potentially stale shared binary." >&2
    return 1
  fi
  MODE=teeth
  configure_verify_binary
  if [ "${A2A_VERIFY_BINARY:-}" != "$VERIFY_ROOT/bin/a2a" ]; then
    echo "verify --teeth: FAIL — full verification lost its owned shared binary path." >&2
    return 1
  fi

  mkdir -p "$tmp/workspace" "$tmp/home"
  if ! out="$(
    HOME="$tmp/home" \
      GITHUB_ACTIONS=true \
      GITHUB_WORKSPACE="$tmp/workspace" \
      GOCACHE="$tmp/home/.devkit/cache/go-build" \
      VERIFY_ROOT="$fixture_root/.a2a/cache/verify" \
      configure_go_cache 2>&1
  )"; then
    echo "verify --teeth: FAIL — the kit's cache path was refused under GitHub Actions:" >&2
    echo "$out" >&2
    return 1
  fi
  set +e
  out="$(
    HOME="$tmp/home" \
      GITHUB_ACTIONS=true \
      GITHUB_WORKSPACE="$tmp/workspace" \
      GOCACHE="$tmp/workspace/.cache/ci-go-build" \
      VERIFY_ROOT="$fixture_root/.a2a/cache/verify" \
      configure_go_cache 2>&1
  )"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ] || ! grep -q "must equal the kit's cache path" <<<"$out"; then
    echo "verify --teeth: FAIL — an unrelated GitHub GOCACHE was accepted:" >&2
    echo "$out" >&2
    return 1
  fi

  # Exit fidelity: a red command stays red and its telemetry records fail.
  VERIFY_ROOT="$tmp/phase"
  MODE=teeth
  mkdir -p "$VERIFY_ROOT"
  set +e
  run_phase deliberate-red false
  rc=$?
  set -e
  if [ "$rc" -eq 0 ] || ! grep -q '"gate":"deliberate-red","verdict":"fail"' "$VERIFY_ROOT/telemetry.jsonl"; then
    echo "verify --teeth: FAIL — phase exit status/telemetry fidelity is broken." >&2
    return 1
  fi

  # Lane strict mode: an empty input set under --require-nonempty is a
  # refusal (exit 1, named), never the silent exit 0 that let a CI job
  # report green having run zero gates. `lane` (print), not `lane-run`, for
  # both cases here — a non-empty `lane-run` would actually execute the
  # derived phases (repo gates, harness-teeth, the matrix), which this
  # self-test must not do. Runs the real, on-disk script against the real
  # project ROOT (not a fixture): the empty-set branch returns before
  # touching anything beyond the owned cache root it already prepares for
  # every mode, and the non-empty branch is exactly what `make lane-list` does.
  set +e
  out="$(LANE_FILES=" " bash "$ROOT/scripts/verify.sh" lane --require-nonempty 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ] || ! grep -q "REFUSED" <<<"$out"; then
    echo "verify --teeth: FAIL — empty lane input under --require-nonempty was not refused:" >&2
    echo "$out" >&2
    return 1
  fi

  set +e
  out="$(LANE_FILES="internal/lane/lanecheck.go" bash "$ROOT/scripts/verify.sh" lane --require-nonempty 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -ne 0 ]; then
    echo "verify --teeth: FAIL — a non-empty lane input under --require-nonempty was refused:" >&2
    echo "$out" >&2
    return 1
  fi

  set +e
  out="$(bash "$ROOT/scripts/verify.sh" lane --require-nonempy 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -ne 2 ] || ! grep -q "^usage:" <<<"$out"; then
    echo "verify --teeth: FAIL — a misspelled lane flag was not refused by usage:" >&2
    echo "$out" >&2
    return 1
  fi

  set +e
  out="$(LANE_FILES="scripts/ci-parity.sh" bash "$ROOT/scripts/verify.sh" lane --plan 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -ne 2 ] || ! grep -q -- "--plan is a lane-run flag" <<<"$out"; then
    echo "verify --teeth: FAIL — \`lane --plan\` must be refused by the mode that cannot honour it, not accepted and ignored:" >&2
    echo "$out" >&2
    return 1
  fi

  set +e
  out="$(LANE_FILES=" " bash "$ROOT/scripts/verify.sh" lane 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -ne 0 ] || ! grep -q "nothing changed against HEAD" <<<"$out"; then
    echo "verify --teeth: FAIL — the interactive default (no strict flag) stopped exiting 0 on an empty set:" >&2
    echo "$out" >&2
    return 1
  fi

  # ── THE DERIVED SET AND THE EXECUTED SET MUST BE THE SAME SET. ──
  #
  # Until 2026-08-21 `lane-run` filtered the derived phases through a
  # hand-written roster and printed its own truncated count as the lane's
  # size: `make lane-list` derived 12, the runner executed 10, and the green line
  # said "10 derived phase(s) green". `projection` was one of the two it threw
  # away, so a gate declared on nearly every commit had been executed by a lane
  # exactly zero times since it was written.
  #
  # Three cases, and the third is what keeps the first from being a blanket
  # refusal that would red every real lane. The fixture is a COPY of the
  # declaration corpus with one undispatchable phase appended, reached through
  # LANE_ROOT — the derivation reads the fixture, the runner stays real, and
  # the refusal fires during classification. `--plan` keeps it honest AND
  # safe: without it, a blunted refusal would let this self-test execute the
  # derived lane, which selects `harness-teeth` — the self-test running itself.
  local lanefix lane_out lane_rc=0
  lanefix="$(mktemp -d "${TMPDIR:-/tmp}/verify-lane-teeth.XXXXXX")"
  cp "$ROOT/Makefile" "$lanefix/"
  cp -R "$ROOT/scripts" "$lanefix/scripts"
  ( cd "$ROOT" && find internal -name doc.go -print0 ) | while IFS= read -r -d '' f; do
    mkdir -p "$lanefix/$(dirname "$f")" && cp "$ROOT/$f" "$lanefix/$f"
  done

  # (c) FIRST, and deliberately: the untouched copy must derive and classify
  # cleanly. A refusal tooth that never sees a green run cannot tell "refuses
  # the undispatchable" from "refuses everything".
  set +e
  lane_out="$(LANE_ROOT="$lanefix" LANE_FILES="scripts/ci-parity.sh" bash "$ROOT/scripts/verify.sh" lane --require-nonempty 2>&1)"
  lane_rc=$?
  set -e
  if [ "$lane_rc" -ne 0 ]; then
    echo "verify --teeth: FAIL — the unmodified lane fixture did not derive cleanly, so the refusal case below proves nothing:" >&2
    echo "$lane_out" >&2
    rm -rf "$lanefix"
    return 1
  fi

  # (a) an undispatchable derived phase is REFUSED BY NAME, not dropped.
  printf '%s\n' '' \
    'if [ "$MODE" = teeth-undispatchable ]; then' \
    '  # lane-inputs:' \
    '  #   scripts/ci-parity.sh' \
    '  run_phase teeth-no-such-target true' \
    '  exit 0' \
    'fi' >> "$lanefix/scripts/verify.sh"
  set +e
  lane_out="$(LANE_ROOT="$lanefix" LANE_FILES="scripts/ci-parity.sh" bash "$ROOT/scripts/verify.sh" lane-run --plan 2>&1)"
  lane_rc=$?
  set -e
  if [ "$lane_rc" -eq 0 ] || ! grep -q "teeth-no-such-target" <<<"$lane_out" || ! grep -q "REFUSED" <<<"$lane_out"; then
    echo "verify --teeth: FAIL — a derived phase this runner cannot execute must be refused BY NAME, never dropped:" >&2
    echo "$lane_out" >&2
    rm -rf "$lanefix"
    return 1
  fi
  rm -rf "$lanefix"

  # (a2) EVERY PHASE THE CORPUS CAN PRODUCE IS DISPATCHABLE. The refusal above
  # only helps if it fires on genuinely undispatchable names; a predicate that
  # reads a PROXY for "a recipe exists" turns it into a refusal of working
  # gates. The first draft asked `.PHONY` membership, and three REPO_GATES
  # targets are outside `.PHONY` — so the very first real lane after the
  # refusal shipped refused `runner-economics-check`, which runs perfectly well.
  #
  # A one-off enumeration missed it because the enumeration used the same
  # proxy. This asserts the invariant against the REAL predicate instead.
  local undispatchable="" g
  for g in $(make --no-print-directory -s -C "$ROOT" repo-gates-list); do
    phase_is_dispatchable "$g" || undispatchable="$undispatchable $g"
  done
  if [ -n "$undispatchable" ]; then
    echo "verify --teeth: FAIL — these repo gates are derivable but phase_is_dispatchable says the runner cannot execute them, so a real lane would REFUSE them:$undispatchable" >&2
    return 1
  fi
  if phase_is_dispatchable "teeth-no-such-target-anywhere"; then
    echo "verify --teeth: FAIL — phase_is_dispatchable accepts a name no target defines; the refusal it guards can then never fire." >&2
    return 1
  fi

  # (b) the ship tier is real and non-vacuous: `projection` is DERIVED by an
  # ordinary Go edit (so it is not excluded) AND named as ship-tier (so the
  # commit lane will defer rather than run it). Both halves, or "deferred"
  # cannot be told apart from "never selected".
  local shiplist alllist
  shiplist="$(printf '%s\n' internal/cache/store.go | (cd "$ROOT" && go run internal/lane/lanecheck.go --ship-phases) 2>&1)"
  alllist="$(printf '%s\n' internal/cache/store.go | (cd "$ROOT" && go run internal/lane/lanecheck.go --phases) 2>&1)"
  if ! grep -qx "projection" <<<"$shiplist" || ! grep -qx "projection" <<<"$alllist"; then
    echo "verify --teeth: FAIL — projection must be BOTH derived and ship-tier; derived=[$(grep -cx projection <<<"$alllist")] ship=[$(grep -cx projection <<<"$shiplist")]" >&2
    return 1
  fi

  # ── gate-lib's ANNOTATION MODE, which every other tooth is now blind to. ──
  #
  # `harness-teeth-test` pins GITHUB_ACTIONS empty for the whole teeth block (see
  # the Makefile comment), because a self-test asserts what a gate SAYS and the
  # annotation format is presentation owned by CI. That fix has a cost: with
  # the format pinned, nothing else exercises the annotation path at all. This
  # is the one place that does.
  #
  # Both halves matter and the second is the one that bit: under CI the
  # emitters write to STDOUT, in plain mode to STDERR. A tooth capturing only
  # one stream sees an empty string rather than a wrong string.
  #
  # The `.` that loads gate-lib is deliberately kept INSIDE the command string
  # rather than on a line of its own: classify-guard check 5 resolves top-level
  # `source`/`.` lines to literal paths and refuses what it cannot resolve —
  # correctly, and it refused an earlier draft of this tooth. gate-lib is
  # public (PUBLIC_VALIDATOR_FILES), so no boundary is being dodged, only an
  # unresolvable line avoided.
  local gatelib ann probe
  gatelib="$ROOT/scripts/lib/gate-lib.sh"
  probe='GATE_ROOT="$(mktemp -d)"; export GATE_ROOT; . "$1"; gate_fail "boom"; gate_warn "hmm"'
  ann="$(env GITHUB_ACTIONS=true bash -c "$probe" _ "$gatelib" 2>/dev/null)"
  if ! grep -q '^::error::boom$' <<<"$ann" || ! grep -q '^::warning::hmm$' <<<"$ann"; then
    echo "verify --teeth: FAIL — GITHUB_ACTIONS=true must put ::error::/::warning:: on STDOUT, got:" >&2
    printf '%s\n' "$ann" >&2
    return 1
  fi
  ann="$(env -u GITHUB_ACTIONS bash -c "$probe" _ "$gatelib" 2>&1 >/dev/null)"
  if ! grep -q 'FAIL.*boom' <<<"$ann" || ! grep -q 'WARN.*hmm' <<<"$ann"; then
    echo "verify --teeth: FAIL — plain mode must put FAIL/WARN on STDERR, got:" >&2
    printf '%s\n' "$ann" >&2
    return 1
  fi

  # ── UNMEASURED SURVIVES THE MAKE BOUNDARY (release-cost-2026-08 P3) ───────
  #
  # THE DEFECT THIS PINS WAS LIVE AND SILENT. `run_phase` files a phase as
  # `unmeasured` rather than `fail` by testing for exit 3 — and it dispatches
  # every REPO_GATES member as `make <gate>`, so GNU make had already collapsed
  # that 3 into its own 2. Measured 2026-08-23:
  # `bash scripts/check-operational-confidence.sh` with no ripgrep exits 3;
  # `make operational-confidence-check` on the same PATH exits 2. So the branch
  # never fired for a repo gate, and the distinction this file's own comment
  # says "the TELEMETRY has to carry" was not in the telemetry.
  #
  # Both halves are asserted, because the first alone would pass against a
  # run_phase that filed EVERYTHING as unmeasured.
  local mkt mkgate mkout
  mkt="$(mktemp -d)"
  mkdir -p "$mkt/verify"

  # (a) a phase that could not measure, reached through `make`, files
  #     `unmeasured` even though make reports 2.
  # WRITTEN WITH printf, NOT A HEREDOC, and the reason is a gate two doors
  # down. classify-guard scans every PUBLIC script for a line whose FIRST
  # token is `source` or `.` and refuses one it cannot resolve to a literal
  # path — correctly, because a public gate that reads a stripped file dies on
  # the candidate's first `make ceiling-check`. A heredoc body is invisible to that:
  # the sourcing line sat at column zero in THIS file and read as a dependency
  # of the runner, which it is not. The runner does not source that path; it
  # WRITES a fixture that does. printf makes the text stop claiming otherwise,
  # rather than teaching the guard to parse heredocs.
  printf '#!/usr/bin/env bash\n. "%s"\ngate_unmeasured "the fixture tool is absent, so nothing was scanned"\nexit "$GATE_EXIT_UNMEASURED"\n' "$ROOT/scripts/lib/gate-lib.sh" >"$mkt/gate.sh"
  printf 'fixture:\n\t@bash %s/gate.sh\n' "$mkt" >"$mkt/Makefile"
  ( VERIFY_ROOT="$mkt/verify" MODE=teeth
    run_phase fixture-unmeasured make --no-print-directory -C "$mkt" fixture >/dev/null 2>&1 ) || true
  mkout="$(grep -F '"gate":"fixture-unmeasured"' "$mkt/verify/telemetry.jsonl" 2>/dev/null | tail -1)"
  if ! grep -q '"verdict":"unmeasured"' <<<"${mkout:-}"; then
    echo "verify --teeth: FAIL — a gate that could not measure, reached through make, must be filed as unmeasured; got: ${mkout:-<no record>}" >&2
    rm -rf "$mkt"; return 1
  fi

  # (b) AND A REAL FAILURE THROUGH THE SAME BOUNDARY IS STILL `fail`. Without
  #     this, (a) passes against a runner that stopped telling them apart in
  #     the other direction — which is the same defect, mirrored.
  printf '#!/usr/bin/env bash\n. "%s"\ngate_fail "the fixture measured something and it is wrong"\nexit 1\n' "$ROOT/scripts/lib/gate-lib.sh" >"$mkt/gate.sh"
  ( VERIFY_ROOT="$mkt/verify" MODE=teeth
    run_phase fixture-failed make --no-print-directory -C "$mkt" fixture >/dev/null 2>&1 ) || true
  mkout="$(grep -F '"gate":"fixture-failed"' "$mkt/verify/telemetry.jsonl" 2>/dev/null | tail -1)"
  if ! grep -q '"verdict":"fail"' <<<"${mkout:-}"; then
    echo "verify --teeth: FAIL — a gate that measured and refused must stay \`fail\`, or the two verdicts have merged the other way; got: ${mkout:-<no record>}" >&2
    rm -rf "$mkt"; return 1
  fi
  rm -rf "$mkt"
  echo "verify --teeth: UNMEASURED survives the make boundary — a repo gate that could not measure files as unmeasured while make reports its own 2, and a gate that measured and refused still files as fail."

  # ── THE REPETITION GUARD (release-cost-2026-08 P2) ────────────────────────
  #
  # Exercised through a FIXTURE REPOSITORY with its own telemetry file, never
  # against this checkout: a guard whose only observable behaviour is refusing
  # would otherwise be watched by breaking the tree it guards.
  local rg rgt rgout rgrc
  rg="$(mktemp -d)"
  git -C "$rg" init -q -b main
  git -C "$rg" config user.email teeth@example.invalid
  git -C "$rg" config user.name "repeat guard teeth"
  printf 'one\n' >"$rg/a.txt"
  # `.a2a/` IS GITIGNORED IN THE REAL REPOSITORY, and the fixture has to say so
  # or it is not a fixture of anything. Without this line the telemetry file
  # this guard writes shows up as an untracked path in the fixture's own delta,
  # so the act of RECORDING a run changes the tree identity and no run can ever
  # match its own record — the guard silently never fires, which is precisely
  # the failure the fixture exists to detect.
  printf '.a2a/\n' >"$rg/.gitignore"
  git -C "$rg" add a.txt .gitignore
  git -C "$rg" commit -q -m "seed"
  rgt="$rg/.a2a/cache/verify"
  mkdir -p "$rgt"

  # THE GUARD REFUSES BY CALLING `exit`, so its status has to be read off the
  # command substitution itself — a trailing `echo rc=$?` INSIDE the subshell
  # never runs on the refusing path, which is how this harness silently ate the
  # first green run of these teeth.
  # AND IT CONTROLS ITS OWN INPUTS. The guard's early exits are read from the
  # ENVIRONMENT, so a tooth that inherits the caller's would be vacuously green
  # or red exactly where it matters most: a lane invoked as
  # `VERIFY_AGAIN=1 make lane-run` (which is how a developer runs it while
  # iterating, and how this tooth was first seen to fail), CI, where
  # GITHUB_ACTIONS=true makes repeat_guard return before it decides anything,
  # and `make check`, where devkit's gate runner sets KIT_MAKE_PID. Without
  # these assignments the whole P2 set would pass there without testing a thing.
  _rg() { # sets rgout and rgrc, with the guard's three escapes explicitly OFF
    rgrc=0
    rgout="$( set +e; VERIFY_AGAIN="" GITHUB_ACTIONS="" KIT_MAKE_PID="" repeat_guard 2>&1 )" || rgrc=$?
  }

  # The guard is a function in THIS file, so exercise it in-process with the
  # fixture's variables swapped in and restored — cheaper and more faithful
  # than re-entering verify.sh, which would run real phases.
  local save_root="$ROOT" save_vroot="$VERIFY_ROOT" save_mode="$MODE" save_tree="${RUN_TREE:-}"
  ROOT="$rg"; VERIFY_ROOT="$rgt"; MODE="full"

  # T-P2a — AN EMPTY STREAM CANNOT REFUSE. This is also AC-5's "inert once
  # cleared": the guard's whole state is the telemetry ring buffer, so a
  # trimmed-away record leaves exactly this situation.
  : >"$rgt/telemetry.jsonl"
  _rg
  if [ "$rgrc" -ne 0 ]; then
    echo "verify --teeth: FAIL — P2a: an empty telemetry stream must not refuse anything: $rgout" >&2
    ROOT="$save_root"; VERIFY_ROOT="$save_vroot"; MODE="$save_mode"; RUN_TREE="$save_tree"; rm -rf "$rg"; return 1
  fi

  # T-P2b — A PASS OVER THIS EXACT TREE REFUSES, names a cheaper command, and
  # names the escape.
  #
  # THE TREE IS MADE DIRTY FIRST, and that is not incidental. P2c below has to
  # edit a file that is ALREADY in the delta — otherwise it changes the delta's
  # MEMBERSHIP, which even a file-name key notices, and the tooth passes
  # against a guard keyed the wrong way. It did exactly that until a mutation
  # (hash-object replaced by the bare path) left P2c green.
  printf 'two\n' >>"$rg/a.txt"
  RUN_TREE=""
  RUN_TREE="$(run_tree_identity)"
  append_telemetry "run:full" pass 900000
  _rg
  if [ "$rgrc" -eq 0 ] \
    || ! grep -q 'REFUSING to re-run' <<<"$rgout" \
    || ! grep -q 'VERIFY_AGAIN=1' <<<"$rgout" \
    || ! grep -q 'make lane-run' <<<"$rgout"; then
    echo "verify --teeth: FAIL — P2b: a pass over the identical tree must refuse, naming a cheaper command and the escape: $rgout" >&2
    ROOT="$save_root"; VERIFY_ROOT="$save_vroot"; MODE="$save_mode"; RUN_TREE="$save_tree"; rm -rf "$rg"; return 1
  fi

  # T-P2c — AND A CHANGED TREE DOES NOT. Without this the guard is a rate
  # limiter wearing a repetition guard's name.
  #
  # The edit is to the CONTENT of a file ALREADY IN THE DELTA — the same path
  # set before and after — which is the single case a file-NAME key gets wrong,
  # and it is the commonest iteration there is: fix the bug in the file you
  # were already editing, run again. A guard that refused here would be
  # refusing the loop it exists to serve.
  printf 'three\n' >>"$rg/a.txt"
  RUN_TREE=""
  _rg
  if [ "$rgrc" -ne 0 ] || grep -q 'REFUSING' <<<"$rgout"; then
    echo "verify --teeth: FAIL — P2c: editing a file already in the delta must clear the guard; a name-keyed guard would still refuse: $rgout" >&2
    ROOT="$save_root"; VERIFY_ROOT="$save_vroot"; MODE="$save_mode"; RUN_TREE="$save_tree"; rm -rf "$rg"; return 1
  fi

  # T-P2d — THE ESCAPE WORKS AND SAYS THAT IT WAS USED. A bypass nobody can
  # see in a transcript is how "it passed" stops meaning anything.
  git -C "$rg" checkout -q -- a.txt
  RUN_TREE=""
  rgrc=0; rgout="$( set +e; VERIFY_AGAIN=1 GITHUB_ACTIONS="" KIT_MAKE_PID="" repeat_guard 2>&1 )" || rgrc=$?
  if [ "$rgrc" -ne 0 ] || ! grep -q 'BYPASSED' <<<"$rgout"; then
    echo "verify --teeth: FAIL — P2d: VERIFY_AGAIN=1 must run anyway AND announce it: $rgout" >&2
    ROOT="$save_root"; VERIFY_ROOT="$save_vroot"; MODE="$save_mode"; RUN_TREE="$save_tree"; rm -rf "$rg"; return 1
  fi

  # T-P2e — A FAILING PREVIOUS RUN NEVER REFUSES. Re-running after a red is
  # somebody reading the output again, and being wrong about that costs the
  # operator a gate they wanted.
  : >"$rgt/telemetry.jsonl"
  RUN_TREE=""
  RUN_TREE="$(run_tree_identity)"
  append_telemetry "run:full" fail 900000
  _rg
  if [ "$rgrc" -ne 0 ] || grep -q 'REFUSING' <<<"$rgout"; then
    echo "verify --teeth: FAIL — P2e: a previous FAILING run must never block a re-run: $rgout" >&2
    ROOT="$save_root"; VERIFY_ROOT="$save_vroot"; MODE="$save_mode"; RUN_TREE="$save_tree"; rm -rf "$rg"; return 1
  fi

  # T-P2f — A RUNNER IS NEVER REFUSED. CI must not be blocked by an
  # ergonomics feature, and ci-parity-docker's named volume makes this
  # reachable rather than theoretical.
  : >"$rgt/telemetry.jsonl"
  RUN_TREE=""
  RUN_TREE="$(run_tree_identity)"
  append_telemetry "run:full" pass 900000
  rgrc=0; rgout="$( set +e; VERIFY_AGAIN="" GITHUB_ACTIONS=true repeat_guard 2>&1 )" || rgrc=$?
  if [ "$rgrc" -ne 0 ] || grep -q 'REFUSING' <<<"$rgout"; then
    echo "verify --teeth: FAIL — P2f: GITHUB_ACTIONS=true must never meet this guard: $rgout" >&2
    ROOT="$save_root"; VERIFY_ROOT="$save_vroot"; MODE="$save_mode"; RUN_TREE="$save_tree"; rm -rf "$rg"; return 1
  fi
  # A runner skips the refusal and still names its tree, or a pass in the
  # container leaves no `run:` row for `make deliver-install` to read.
  RUN_TREE=""
  VERIFY_AGAIN="" GITHUB_ACTIONS=true repeat_guard >/dev/null 2>&1 || true
  if [ -z "$RUN_TREE" ]; then
    echo "verify --teeth: FAIL — P2f: GITHUB_ACTIONS=true must still compute the run identity" >&2
    ROOT="$save_root"; VERIFY_ROOT="$save_vroot"; MODE="$save_mode"; RUN_TREE="$save_tree"; rm -rf "$rg"; return 1
  fi

  # T-P2i — NOR IS DEVKIT'S GATE RUNNER. It keeps its own record of green runs,
  # so a goal it dispatches is owed a real run. The record P2f wrote still
  # stands: a pass over this identical tree.
  RUN_TREE=""
  rgrc=0; rgout="$( set +e; VERIFY_AGAIN="" GITHUB_ACTIONS="" KIT_MAKE_PID=1 repeat_guard 2>&1 )" || rgrc=$?
  if [ "$rgrc" -ne 0 ] || grep -q 'REFUSING' <<<"$rgout" || ! grep -q 'stepped aside' <<<"$rgout"; then
    echo "verify --teeth: FAIL — P2i: a dispatch by the kit's gate runner (KIT_MAKE_PID) must pass the guard and say why: $rgout" >&2
    ROOT="$save_root"; VERIFY_ROOT="$save_vroot"; MODE="$save_mode"; RUN_TREE="$save_tree"; rm -rf "$rg"; return 1
  fi
  RUN_TREE=""
  VERIFY_AGAIN="" GITHUB_ACTIONS="" KIT_MAKE_PID=1 repeat_guard >/dev/null 2>&1 || true
  if [ -z "$RUN_TREE" ]; then
    echo "verify --teeth: FAIL — P2i: a dispatch by the kit's gate runner must still compute the run identity" >&2
    ROOT="$save_root"; VERIFY_ROOT="$save_vroot"; MODE="$save_mode"; RUN_TREE="$save_tree"; rm -rf "$rg"; return 1
  fi

  # T-P2g — THE GUARD NEVER TOUCHES A VERDICT. It has two outcomes and this
  # reads them out of its own source: every exit inside repeat_guard is either
  # `exit 1` (refuse) or `return 0` (dispatch unchanged). An arm that returned
  # anything else would be an arm that had started editing results.
  local body sawother
  body="$(awk '/^repeat_guard\(\)/{f=1} f{print} f && /^}/{exit}' "$save_root/scripts/verify.sh")"
  sawother="$(grep -oE '^[[:space:]]*(exit|return) [0-9]+' <<<"$body" | grep -vE '(exit 1|return 0)$' || true)"
  if [ -n "$sawother" ]; then
    echo "verify --teeth: FAIL — P2g: repeat_guard may only refuse (exit 1) or dispatch unchanged (return 0); found: $sawother" >&2
    ROOT="$save_root"; VERIFY_ROOT="$save_vroot"; MODE="$save_mode"; RUN_TREE="$save_tree"; rm -rf "$rg"; return 1
  fi

  # T-P2h — THE REFUSAL MUST NOT LOOK LIKE A RUN, and every previous tooth here
  # was blind to it because `_rg` calls the guard inside a command
  # substitution: `exit 1` leaves only that subshell, and `trap finish EXIT` is
  # not installed there. In a real invocation the trap IS installed (two lines
  # above the guard's call site), so the refusal's own `exit 1` fires finish(),
  # which sees RUN_TREE and RUN_STARTED_MS both set and appends
  # `run:<mode> fail` for a run that never happened.
  #
  # The consequence is the guard defeating itself on alternate attempts: the
  # next invocation reads that `fail`, the `verdict = pass` clause is false,
  # and it dispatches — with no VERIFY_AGAIN=1 and no BYPASSED line. A bypass
  # nobody can see in a transcript is the exact thing P2d exists to forbid.
  #
  # So this exercises the WHOLE sequence, trap included, three times over one
  # unchanged tree: run, refuse, refuse. The third is the assertion.
  local n3 refusals=0
  : >"$rgt/telemetry.jsonl"
  for n3 in 1 2 3; do
    ( trap finish EXIT
      RUN_STARTED_MS="$(now_ms)"
      VERIFY_AGAIN="" GITHUB_ACTIONS="" KIT_MAKE_PID="" repeat_guard
      true ) >/dev/null 2>&1 || refusals=$((refusals + 1))
  done
  if [ "$refusals" -ne 2 ]; then
    echo "verify --teeth: FAIL — P2h: over ONE unchanged tree, run/refuse/refuse must give 2 refusals; got $refusals. A refusal recorded as a run lets every other retry through silently." >&2
    ROOT="$save_root"; VERIFY_ROOT="$save_vroot"; MODE="$save_mode"; RUN_TREE="$save_tree"; rm -rf "$rg"; return 1
  fi
  if grep -q '"gate":"run:full","verdict":"fail"' "$rgt/telemetry.jsonl"; then
    echo "verify --teeth: FAIL — P2h: a REFUSAL was recorded as a failed run. Nothing ran, so nothing may be recorded — and the next invocation reads that record and dispatches." >&2
    ROOT="$save_root"; VERIFY_ROOT="$save_vroot"; MODE="$save_mode"; RUN_TREE="$save_tree"; rm -rf "$rg"; return 1
  fi

  ROOT="$save_root"; VERIFY_ROOT="$save_vroot"; MODE="$save_mode"; RUN_TREE="$save_tree"
  rm -rf "$rg"
  echo "verify --teeth: the repetition guard refuses a byte-identical tree that already passed, clears when a file already in the delta is EDITED (not renamed), announces its own bypass, never blocks a re-run after a red, never meets a CI runner or devkit's gate runner, can only refuse or dispatch, and does not record its own refusal as a run — so a straight retry does not slip through every other time."

  # release-speed P1: scoped knobs, the second sink, and the capture.
  local sa_def sa_v sa_t sa_n sa_bad
  sa_def="$( (unset A2A_VERIFY_TEST_VERBOSE A2A_VERIFY_TEST_TAGS A2A_VERIFY_TEST_RUN; SCOPED_TEST_COUNT=; scoped_test_args; echo "${SCOPED_ARGS[*]}") )"
  sa_v="$( (unset A2A_VERIFY_TEST_TAGS A2A_VERIFY_TEST_RUN; A2A_VERIFY_TEST_VERBOSE=1 SCOPED_TEST_COUNT=; scoped_test_args; echo "${SCOPED_ARGS[*]}") )"
  sa_t="$( (unset A2A_VERIFY_TEST_VERBOSE A2A_VERIFY_TEST_RUN; A2A_VERIFY_TEST_TAGS=livee2e SCOPED_TEST_COUNT=; scoped_test_args; echo "${SCOPED_ARGS[*]}") )"
  sa_n="$( (unset A2A_VERIFY_TEST_VERBOSE A2A_VERIFY_TEST_TAGS A2A_VERIFY_TEST_RUN; SCOPED_TEST_COUNT=3; scoped_test_args; echo "${SCOPED_ARGS[*]}") )"
  if [ "$sa_def" != "-race" ] || [ "$sa_v" != "-race -v" ] || [ "$sa_t" != "-race -tags=livee2e" ] || [ "$sa_n" != "-race -count=3" ]; then
    echo "verify --teeth: FAIL — scoped knobs: default [$sa_def] (want '-race', no -count so Go's test cache answers), VERBOSE [$sa_v], TAGS [$sa_t], A2A_VERIFY_TEST_COUNT=3 [$sa_n] (want '-race -count=3')." >&2
    return 1
  fi
  SCOPED_PACKAGES=(./internal/cache/...)
  set +e
  sa_bad="$(A2A_VERIFY_TEST_TAGS=other validate_scoped_packages 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ] || ! grep -q 'A2A_VERIFY_TEST_TAGS accepts only livee2e' <<<"$sa_bad"; then
    echo "verify --teeth: FAIL — A2A_VERIFY_TEST_TAGS=other must be refused with a named message (rc=$rc): $sa_bad" >&2
    return 1
  fi

  # The live and logic tiers stay uncacheable by the test's own env read, not by -count=1.
  if ! grep -q 'A2A_LIVE_E2E_FRESH_RUN' "$ROOT/internal/livee2e/freshrun_test.go" \
    || [ "$(grep -c 'A2A_LIVE_E2E_FRESH_RUN=' "$ROOT/scripts/verify.sh")" -lt 2 ]; then
    echo "verify --teeth: FAIL — the live and the logic tier must each export A2A_LIVE_E2E_FRESH_RUN, and internal/livee2e/freshrun_test.go must read it: without that Go's test cache answers a tier whose verdict is not in its key." >&2
    return 1
  fi

  local sk="$tmp/sink" fxlog
  mkdir -p "$sk"
  fxlog="$sk/fixture.log"
  printf '%s\n' \
    'noise line' \
    'logic-stage: setup start +0.0' \
    'logic-stage: setup end +2.5' \
    'logic-stage: family:alpha start +3.0' \
    'logic-stage: family:alpha end +7.5' \
    'logic-stage: group-9 start +8.0' \
    'logic-spawns: propose n=4 total=1.5 mean=375' \
    'logic-spawns: <none> n=2 total=0.2 mean=100' >"$fxlog"
  ( VERIFY_ROOT="$sk" MODE=teeth RUN_TREE=""
    logic_stage_rows "$fxlog" )
  if [ -e "$sk/telemetry.jsonl" ]; then
    echo "verify --teeth: FAIL — logic_stage_rows wrote to telemetry.jsonl, which ci-parity counts as phases." >&2
    return 1
  fi
  if ! grep -q '"gate":"logic-e2e:setup","verdict":"pass","duration_ms":2500,' "$sk/stages.jsonl" \
    || ! grep -q '"gate":"logic-e2e:family:alpha","verdict":"pass","duration_ms":4500,' "$sk/stages.jsonl" \
    || ! grep -q '"gate":"logic-e2e:group-9","verdict":"unmeasured",' "$sk/stages.jsonl" \
    || ! grep -q '"gate":"logic-spawns:propose","verdict":"pass","duration_ms":1500,' "$sk/stages.jsonl" \
    || ! grep -q '"gate":"logic-spawns-n:propose","verdict":"pass","duration_ms":4,' "$sk/stages.jsonl" \
    || ! grep -q '"gate":"logic-spawns-n:<none>","verdict":"pass","duration_ms":2,' "$sk/stages.jsonl"; then
    echo "verify --teeth: FAIL — logic_stage_rows rows are wrong:" >&2
    cat "$sk/stages.jsonl" >&2
    return 1
  fi
  printf 'no stage lines here\n' >"$sk/empty.log"
  rm -f "$sk/stages.jsonl"
  ( VERIFY_ROOT="$sk" MODE=teeth RUN_TREE=""
    logic_stage_rows "$sk/empty.log" )
  if [ -s "$sk/stages.jsonl" ]; then
    echo "verify --teeth: FAIL — a transcript with no stage line produced rows." >&2
    return 1
  fi

  # Both sinks are trimmed to TELEMETRY_LIMIT.
  local limit_save="$TELEMETRY_LIMIT" vsave="$VERIFY_ROOT"
  TELEMETRY_LIMIT=3
  VERIFY_ROOT="$sk"
  rm -f "$sk/telemetry.jsonl" "$sk/stages.jsonl"
  for i in 1 2 3 4 5; do
    printf 'row%s\n' "$i" >>"$sk/telemetry.jsonl"
    printf 'row%s\n' "$i" >>"$sk/stages.jsonl"
  done
  trim_telemetry
  TELEMETRY_LIMIT="$limit_save"
  VERIFY_ROOT="$vsave"
  if [ "$(wc -l <"$sk/telemetry.jsonl" | tr -d ' ')" -ne 3 ] || [ "$(wc -l <"$sk/stages.jsonl" | tr -d ' ')" -ne 3 ] \
    || [ "$(head -n1 "$sk/stages.jsonl")" != row3 ]; then
    echo "verify --teeth: FAIL — trim_telemetry must trim BOTH sinks to the limit, keeping the newest rows." >&2
    return 1
  fi

  # Capture: a red go test stays red through tee, the stage lines still reach
  # stdout and the rows are still written.
  local cap="$tmp/capture" cap_out cap_rc
  mkdir -p "$cap/bin" "$cap/work" "$cap/vroot"
  printf '#!/bin/sh\nprintf "logic-stage: setup start +0.0\\nlogic-stage: setup end +1.5\\n"\nexit 1\n' >"$cap/bin/go"
  chmod +x "$cap/bin/go"
  : >"$cap/work/go.mod"
  set +e
  cap_out="$( cd "$cap/work" && PATH="$cap/bin:$PATH" VERIFY_ROOT="$cap/vroot" MODE=teeth RUN_TREE="" run_logic_tests )"
  cap_rc=$?
  set -e
  if [ "$cap_rc" -ne 1 ]; then
    echo "verify --teeth: FAIL — run_logic_tests swallowed go test's exit code through tee (got $cap_rc, want 1)." >&2
    return 1
  fi
  if ! grep -q 'logic-stage: setup end' <<<"$cap_out"; then
    echo "verify --teeth: FAIL — the transcript no longer reaches stdout through tee: $cap_out" >&2
    return 1
  fi
  if ! grep -q '"gate":"logic-e2e:setup","verdict":"pass","duration_ms":1500,' "$cap/vroot/stages.jsonl" 2>/dev/null; then
    echo "verify --teeth: FAIL — no stage row was written on a red logic run." >&2
    return 1
  fi
  if ls "$cap/vroot"/.logic-e2e.*.log >/dev/null 2>&1; then
    echo "verify --teeth: FAIL — the logic transcript was left behind." >&2
    return 1
  fi
  echo "verify --teeth: scoped knobs leave the default argv unchanged and refuse an unknown tag; stage and spawn rows land in stages.jsonl and never telemetry.jsonl; both sinks are trimmed; the logic tier's exit code survives its capture."

  teeth_go_test_hang_limit "$tmp/hang-limit" || return 1

  echo "verify --teeth: owned root accepted by construction; symlink and foreign residue refused; scoped tests reject stale binaries; target preserved; red status recorded and returned; lane strict mode refuses an empty or misspelled input and stays out of the way of a clean-tree default; a derived phase the runner cannot execute is refused by name rather than dropped, every repo gate is dispatchable so that refusal cannot fire on a working one, and the ship tier is both derived and deferred."
}

if [ "$MODE" = "--teeth" ]; then
  teeth_root="$(mktemp -d)"
  trap 'rm -rf "$teeth_root"' EXIT
  run_teeth "$teeth_root"
  exit 0
fi

case "$MODE" in
  full|validators|coverage|harness|live|logic-e2e|lane|lane-run|projection) ;;
  test) validate_scoped_packages ;;
  lint) validate_lint_packages ;;
  *)
    echo "usage: $0 [full|validators|coverage|harness|live|logic-e2e|lane|lane-run|projection|test ./pkg...|lint [./pkg...]|--teeth]" >&2
    exit 2
    ;;
esac

prepare_cache_root
# A KILLED RUN IS NOT A PASS, and until 2026-08-29 it recorded one.
#
# Only EXIT was trapped here. On SIGTERM bash runs the EXIT trap with `$?` set
# to the last COMPLETED command's status — 0 whenever the phase before the kill
# succeeded — so finish() appended `verdict: pass` for a run that never reached
# its last phase. That receipt then made repeat_guard REFUSE the next honest
# run ("this exact tree already passed it"), so a tree nothing had fully judged
# both looked proven AND could not be re-judged without VERIFY_AGAIN=1.
#
# Observed, not theorised: a `lane-run` terminated inside `harness-teeth-test`,
# 309 log lines of ~1250 with logic-e2e never reached, recorded
# `run:lane-run pass` 2.8 min after it started, and the next invocation refused.
#
# `exit 143` (128+SIGTERM) makes finish() see a non-zero command_status and
# record `fail`. `fail` rather than a third verdict is deliberate: D9's rule is
# that UNMEASURED is a SEVERITY, never a fourth verdict, and this record has
# exactly one consumer — repeat_guard, which asks only whether the last run was
# a pass. Recording `fail` is not a claim that the tree is bad; it is the
# honest statement that this run proved nothing.
on_signal() { exit 143; }
trap on_signal TERM INT
trap finish EXIT
cd "$ROOT"

RUN_STARTED_MS="$(now_ms)"
repeat_guard

changed_paths() {
  # What THIS working tree has changed against HEAD: staged, unstaged and
  # untracked, which is exactly the set a session is about to ask a gate to
  # judge. `--porcelain` is used over `diff --name-only` on purpose — the
  # latter cannot see an untracked file, and a brand-new file is precisely
  # the case the hand-maintained map used to classify wrongly.
  #
  # Explicit paths win when given (`make lane-list FILES="a b"`), so the incident
  # in the spec can be replayed against a clean tree.
  if [ -n "${LANE_FILES:-}" ]; then
    # Whitespace-separated, and therefore SPACE-HOSTILE by construction: this
    # is the ergonomic escape hatch for replaying a diff by hand, not the
    # general input. A path containing a space goes through the derivation's
    # own stdin form instead
    # (`printf '%s\n' "a path" | go run internal/lane/lanecheck.go --derive`).
    # Stated rather than silently mangled.
    # shellcheck disable=SC2086
    printf '%s\n' $LANE_FILES
    return 0
  fi
  # The porcelain walk, including the rename case that cost a real bug, lives
  # in working_tree_delta — the same set run_tree_identity reads, on purpose.
  working_tree_delta
}

# run_derived_phase maps ONE derived phase name to the thing that runs it.
# The mapping lives here because verify.sh is already the one place that
# knows how each phase is invoked; a second table would be the copy problem
# this whole phase exists to remove.
run_derived_phase() {
  local pkg
  case "$1" in
    build-cli)       run_phase build-cli build_cli ;;
    gofmt)           run_phase gofmt check_gofmt ;;
    vet)             run_phase vet go vet -tags=livee2e ./... ;;
    golangci-lint)   run_phase golangci-lint check_lint ;;
    go-test)         run_phase go-test run_go_tests ;;
    coverage-policy) run_phase coverage-policy go run internal/coveragepolicy/covercheck.go coverage.out ;;
    logic-e2e)       run_phase logic-e2e run_logic_tests ;;
    harness-teeth)   run_phase harness-teeth env A2A_STAGES_SINK="$(stages_sink)" RUN_TREE="${RUN_TREE:-}" make --no-print-directory harness-teeth-test ;;
    live-e2e)
      fail "live-e2e is declared NEVER and must not be reachable from a derived lane"
      return 1
      ;;
    go-test-scoped:*)
      pkg="${1#go-test-scoped:}"
      run_phase "go-test-scoped $pkg" go test "$pkg" -race -timeout "$GO_TEST_HANG_LIMIT"
      ;;
    *)
      # Everything else is a Makefile target: the REPO_GATES entries and the
      # opt-in ones (web-quality-check).
      run_phase "$1" make --no-print-directory "$1"
      ;;
  esac
}

if [ "$MODE" = lane ] || [ "$MODE" = lane-run ]; then
  # Strict mode: an empty (or unresolvable) input set is a REFUSAL, never a
  # silent green. The interactive default — a developer at a keyboard on a
  # clean tree — stays the friendly message and exit 0; CI opts into strict
  # by the flag or the env var. Both are supported because Makefile:75 passes
  # `make lane-run` through with no extra args and the Makefile is not this
  # brief's to touch — the env var is the only way a CI recipe can reach this
  # today, while the flag is the explicit form for a direct `bash
  # scripts/verify.sh lane[-run] --require-nonempty` call. Follows the file's
  # own boolean convention (`GITHUB_ACTIONS` above): exact string "true", not
  # bare `-n`, so an accidentally-set empty var does not silently arm it.
  require_nonempty=0
  plan_only=0
  for arg in "${@:2}"; do
    case "$arg" in
      "") ;;
      --require-nonempty) require_nonempty=1 ;;
      # --plan — CLASSIFY WITHOUT EXECUTING. Derive, apply the ship tier,
      # refuse an undispatchable phase, and print what would run; run nothing.
      #
      # It exists because the alternative is unsafe: a self-test that exercises
      # the refusal has to reach `lane-run`, and a `lane-run` whose refusal is
      # blunted EXECUTES the derived lane — which selects `harness-teeth`,
      # which is the self-test. The tooth would run itself. Found on
      # 2026-08-22 by a red-check that hung for ten minutes doing exactly that.
      # It is also the honest way for a person to ask "what will this cost?"
      # without paying it.
      --plan) plan_only=1 ;;
      *)
        echo "usage: $0 $MODE [--require-nonempty] [--plan]" >&2
        exit 2
        ;;
    esac
  done
  if [ "${A2A_VERIFY_REQUIRE_NONEMPTY:-}" = "true" ]; then
    require_nonempty=1
  fi
  # `lane` DERIVES AND PRINTS; it never executes, so it has no plan to make.
  # Accepting the flag and ignoring it would be the shape this whole change
  # removes — a caller told the tool something and the tool silently did not
  # do it. Refuse, and name the mode that implements it.
  if [ "$MODE" = lane ] && [ "$plan_only" = 1 ]; then
    echo "verify: --plan is a lane-run flag; \`$0 lane\` already executes nothing and prints the derived set." >&2
    echo "        You probably want: $0 lane-run --plan  (classify, refuse, name deferrals, run nothing)." >&2
    exit 2
  fi

  paths="$(changed_paths)"
  if [ -z "$paths" ]; then
    if [ "$require_nonempty" = 1 ]; then
      echo "lane: REFUSED — nothing changed against HEAD and --require-nonempty (or A2A_VERIFY_REQUIRE_NONEMPTY=true) demands a non-empty input; a lane that ran zero gates must not report green." >&2
      echo '      Pass LANE_FILES="a b c" to derive for an explicit set.' >&2
      exit 1
    fi
    echo "lane: nothing changed against HEAD — no lane to derive." >&2
    echo '      Pass LANE_FILES="a b c" to derive for an explicit set.' >&2
    exit 0
  fi
  if [ "$MODE" = lane ]; then
    printf '%s\n' "$paths" | go run internal/lane/lanecheck.go --derive
    exit $?
  fi
  # lane-run: derive first, and let a REFUSAL stop the run. Deriving a lane
  # the tool does not fully understand and running the part it does is the
  # silent-hole shape this phase removes (spec 12 J2).
  if ! phases="$(printf '%s\n' "$paths" | go run internal/lane/lanecheck.go --phases)"; then
    echo "lane: refusing to run a lane the derivation could not settle (see above)." >&2
    exit 1
  fi
  # ORDER, NOT MEMBERSHIP — and until 2026-08-21 this was one hand-written
  # string that silently decided both.
  #
  # The roster named all 22 phases in order to express exactly TWO couplings
  # (its own comment said so): `build-cli` feeds the binary-backed static
  # gates, and `coverage-policy` reads the profile `go-test` writes. Membership
  # was its side effect — a derived phase absent from the string was DROPPED,
  # and `ran` was then printed as though it were the lane's size. Measured that
  # day: `make lane-list` derived 12, `lane-run` executed 10, and the green line
  # said 10. A phase could be declared, matched against the diff, and never run,
  # with nothing saying so.
  #
  # So the couplings are expressed as couplings and nothing else is ordered:
  # build-cli first, coverage-policy after the whole-module tests, scoped
  # package tests last (their names carry a package path, and they narrow what
  # the whole-module phases already ran). Everything else runs in derivation
  # order. A phase this runner cannot dispatch is now a NAMED REFUSAL — the
  # same discipline as a path no gate claims.
  ship_phases="$(printf '%s\n' "$paths" | go run internal/lane/lanecheck.go --ship-phases)" || {
    echo "lane: refusing to run a lane whose ship-tier set could not be resolved (see above)." >&2
    exit 1
  }

  derived=0 ran=0 deferred=0
  run_now="" run_last="" run_coverage=""
  for phase in $phases; do
    derived=$((derived + 1))
    if [ -n "$ship_phases" ] && grep -qxF "$phase" <<<"$ship_phases"; then
      deferred=$((deferred + 1))
      echo "lane: $phase — DERIVED and DEFERRED to the ship lane (\`lane-tier: ship\`). Not run here; the public candidate's CI runs its commands before promotion (release runbook steps 11-13), and \`make $(make_target_for "$phase")\` pays it now."
      continue
    fi
    case "$phase" in
      build-cli)         run_now="build-cli $run_now" ;;
      coverage-policy)   run_coverage="coverage-policy" ;;
      go-test-scoped:*)  run_last="$run_last $phase" ;;
      *)
        # DISPATCHABILITY IS CHECKED, NOT ASSUMED. run_derived_phase's
        # fallback is `make <phase>`, so a derived phase that is neither an
        # explicit case nor a real target would fail as a make error — a
        # different message, at a different layer, for what is really "this
        # runner does not know this phase".
        if ! phase_is_dispatchable "$phase"; then
          echo "lane: REFUSED — the derivation selected phase '$phase', and this runner cannot execute it." >&2
          echo "      It is neither a case in run_derived_phase nor a .PHONY target in the Makefile." >&2
          echo "      Either give it a target/case, or declare it \`# lane-tier: ship\` if only a ship lane should pay for it." >&2
          echo "      A derived phase is never silently dropped: that is how 'projection' went unrun from every lane it was ever selected for." >&2
          exit 1
        fi
        run_now="$run_now $phase"
        ;;
    esac
  done

  # THE STATIC BLOCK'S RULE, APPLIED TO THE STATIC PHASES THE LANE SELECTED
  # (release-speed P2, spec 02 T1). Same tiers, same collect-all, same two
  # boundaries as `full`; only the phases the diff reached run. Membership is
  # untouched: every phase in run_now still runs exactly once. Phases that are
  # not static gates (go-test, logic-e2e, harness-teeth, web-quality-check) keep the
  # derivation order after the block.
  split_repo_gates
  # Roster order, not derivation order, inside each tier: the same order `full`
  # runs them in, so the two lanes name reds in the same sequence.
  lane_tier1="" lane_tier2="" lane_rest=""
  for phase in build-cli gofmt vet golangci-lint $STATIC_FAST_GATES; do
    case " $run_now " in *" $phase "*) lane_tier1="$lane_tier1 $phase" ;; esac
  done
  for phase in $STATIC_SLOW_GATES; do
    case " $run_now " in *" $phase "*) lane_tier2="$lane_tier2 $phase" ;; esac
  done
  for phase in $run_now; do
    case " $lane_tier1 $lane_tier2 " in
      *" $phase "*) ;;
      *) lane_rest="$lane_rest $phase" ;;
    esac
  done
  run_now="$lane_tier1 $lane_tier2 $lane_rest"

  if [ "$plan_only" = 1 ]; then
    for phase in $run_now $run_coverage $run_last; do
      echo "lane: would run $phase"
      ran=$((ran + 1))
    done
    echo "lane: PLAN ONLY — $derived derived, $ran would run, $deferred deferred to the ship lane. Nothing executed."
    exit 0
  fi

  STATIC_COLLECT=1
  for phase in $lane_tier1; do run_derived_phase "$phase"; ran=$((ran + 1)); done
  static_boundary "the slow gates and everything after them"
  for phase in $lane_tier2; do run_derived_phase "$phase"; ran=$((ran + 1)); done
  static_boundary "everything after the static block"
  STATIC_COLLECT=""
  for phase in $lane_rest; do run_derived_phase "$phase"; ran=$((ran + 1)); done
  for phase in $run_coverage; do run_derived_phase "$phase"; ran=$((ran + 1)); done
  for phase in $run_last; do run_derived_phase "$phase"; ran=$((ran + 1)); done

  # THREE NUMBERS, because one cannot carry the meaning. "$ran green" over a
  # derived set of a different size is the shape that hid the drop.
  if [ "$deferred" -gt 0 ]; then
    echo "lane: $derived derived, $ran run and green, $deferred deferred to the ship lane (named above). This is NOT the ceiling — a release runs 'make ceiling-check' (spec 12 J5)."
  else
    echo "lane: $derived derived, all $ran run and green. This is NOT the ceiling — a release runs 'make ceiling-check' (spec 12 J5)."
  fi
  exit 0
fi

if [ "$MODE" = test ]; then
  # lane-inputs: NEVER
  # lane-reason: parameterised by the caller (`make scoped-test PKG=…`). The derivation
  #   emits `go-test-scoped:<pkg>` from a package's OWN doc.go lane-inputs block;
  #   this bare phase is that mechanism's implementation, never a selectable one.
  run_phase go-test-scoped run_scoped_tests
  exit 0
fi

# `validators` and `full` run build-cli as the first phase of their static block
# (below), so that block can name its red with every other one; every other mode
# builds here, as before.
if [ "$MODE" = lint ]; then
  # Not a phase: the derived lane runs this same check_lint over the whole module
  # as `golangci-lint` (a function backs one phase), so this mode is that check
  # narrowed to the packages `make go-project-check` hands it, called bare: set -e
  # ends the run on its exit code, an UNMEASURED one included.
  check_lint ${SCOPED_PACKAGES[@]+"${SCOPED_PACKAGES[@]}"}
  exit 0
fi

if [ "$MODE" != live ] && [ "$MODE" != logic-e2e ] && [ "$MODE" != validators ] && [ "$MODE" != full ]; then
  # lane-inputs: ALWAYS
  # lane-reason: a prerequisite, not a verdict — the binary-backed static gates
  #   (skill-citations-check runs `a2a __catalog`, localserver-routes-check probes the
  #   built router) need it whatever the diff touched. ~405 ms median, n=53.
  run_phase build-cli build_cli
fi

if [ "$MODE" = live ]; then
  # lane-inputs: NEVER
  # lane-reason: two credentials, network, and a real throwaway GitHub space with
  #   Actions latency (Makefile:109 — "NEVER in `check`, never a merge gate"). No
  #   diff may select it; `make live-e2e` is its only entry.
  # lane-reads-opaque: trim_telemetry (line ~156) rotates
  #   "$VERIFY_ROOT"/telemetry.jsonl through "$tmp". Both are inside
  #   .a2a/cache/, this runner's own accelerator cache — not repo content, and
  #   nothing a diff can contain. It is flagged because the classifier resolves
  #   literals, not because the read is a lane input.
  run_phase live-e2e run_live_tests
  exit 0
fi

if [ "$MODE" = logic-e2e ]; then
  # The inner loop: someone iterating on a scenario runs just this lane
  # instead of the whole ceiling. Same entry points `full` runs, same
  # -run scope — never a second, wider invocation.
  #
  # This is `logic-e2e`'s canonical declaration; the phase is invoked from a
  # second call site inside `full` below, and one declaration covers both
  # (P12 plan D-2 — dedup by phase name).
  #
  # 338 s median (n=29) — 78% of the ceiling, so this is the single phase the
  # derivation exists to keep out of a lane that cannot reach it (spec 12 §3.4).
  # The Go tree is declared whole rather than as `go list -deps ./internal/livee2e`:
  # an honest over-approximation, because narrowing it is a tiering decision and
  # J4 forbids a tier without its own before/after numbers. Filed in
  # docs/backlog.md; the win this phase banks is on every NON-Go change.
  # lane-inputs:
  #   **/*.go
  #   go.mod
  #   go.sum
  #   schemas/**
  #   space-template/**
  # lane-reads-opaque: trim_telemetry (line ~156) rotates
  #   "$VERIFY_ROOT"/telemetry.jsonl through "$tmp". Both are inside
  #   .a2a/cache/, this runner's own accelerator cache — not repo content, and
  #   nothing a diff can contain. It is flagged because the classifier resolves
  #   literals, not because the read is a lane input.
  run_phase logic-e2e run_logic_tests
  exit 0
fi

if [ "$MODE" = harness ]; then
  # mk/**, .devkit/** and config/** are make's own inputs, like the two makefiles
  # above them: Makefile's `-include mk/*.mk` makes every make-run phase read mk/,
  # and the rendered GNUmakefile and the kit's make read .devkit/config.env and
  # config/check-map (D-2, devkit-adoption-2026-12). A claim over a path that does
  # not exist yet judges nothing, and no later commit has to remember to move it.
  # lane-inputs:
  #   scripts/**
  #   Makefile
  #   GNUmakefile
  #   mk/**
  #   .devkit/**
  #   config/**
  #   docs/runbooks/publish-to-public.sh
  run_phase harness-teeth env A2A_STAGES_SINK="$(stages_sink)" RUN_TREE="${RUN_TREE:-}" make --no-print-directory harness-teeth-test
  exit 0
fi

if [ "$MODE" = projection ]; then
  #
  # PRESENCE-GATED, and the reason is this phase's own subject. verify.sh SHIPS;
  # scripts/check-projection.sh is on the private path set and does not. Inside
  # a projection the phase would therefore reference a file that is not there —
  # a shipped artifact depending on a stripped path, which is precisely what
  # this gate exists to refuse. Found by the gate itself, on its own first
  # acceptance run, against HEAD.
  #
  # Shipping the gate instead would be worse: in the published repository every
  # private path is ALREADY absent, so its own empty/unmatched-set refusal
  # (teeth T6/T6b) would red every public run for the right reason at the wrong
  # time. An announced skip is the shape every other private gate here uses.
  #
  # NOTE: this guard stops the RUN. The one internal/lane reads is the
  # Makefile RECIPE's — `recipeGuardsPresence` tolerates an absent script only
  # when the recipe guards it, which is why `projection:` carries the same
  # `if [ -f ... ]` shape feature-lint and its five siblings do. Both exist on
  # purpose: this one for anyone invoking verify.sh directly, that one for the
  # corpus scanner.
  if [ ! -f "$ROOT/scripts/check-projection.sh" ]; then
    echo "projection: skip — scripts/check-projection.sh absent (public checkout); there is nothing to project inside a projection."
    exit 0
  fi
  # THE PROJECTION GATE (release-loop-2026-08 P3). It materialises a public
  # projection of the commit under test and runs CI's `check` job inside it, so
  # "a shipped artifact reads a path the publisher removes" reds here instead
  # of at a published candidate 45 minutes later.
  #
  # DELIBERATELY NOT INSIDE `full`. This phase runs `make ceiling-check` and
  # `make harness-check` in the projection, so ceiling membership would mean
  # the ceiling runs the ceiling: roughly double the ~15-minute `check` job
  # plus the ~136-second teeth, on every Go edit, as a COMMIT gate. It is the
  # derived lane and the ship lane that reach it. The re-entry that membership
  # would create is also refused by name inside the gate itself.
  #
  # SHIP TIER (added 2026-08-21). Kind and Tier answer different questions:
  # the globs below decide WHETHER a diff selects this phase, `lane-tier:`
  # decides WHO EXECUTES it once selected. `NEVER` would be a false statement
  # here — a docs-only commit genuinely must not select this gate and an
  # internal/** one must, which is spec 03's AC5 — while `commit` would be
  # wrong for a different reason: the commit lane judges the tree you are
  # about to commit, and this gate judges a PUBLIC PROJECTION of a commit.
  # Different question, different lane.
  #
  # It was already reachable: `make projection-check` is a phase-1 member of
  # `make release-check` and ran there for 358 s on 2026-08-21. What it was
  # NOT is honestly reported — `lane-run` filtered the derived set through a
  # hand-written roster and printed its own truncated count as the lane's
  # size, so this phase was derived on nearly every commit and executed by a
  # lane exactly zero times. `lane-run` now names it instead.
  #
  # The declaration below is as wide as the projection really is and no wider:
  # the projection CONTAINS every shipped path, so any of them can change its
  # verdict, while the private trees it removes cannot. The exclusions are the
  # private path set (scripts/lib/strip-set.txt) minus its own home, which
  # stays IN — a commit that only adds a path to the strip set can introduce
  # this exact defect by making a file a shipped artifact already reads
  # disappear, and a declaration that missed it would be a false green.
  # docs/** is excluded and that is what AC5 asks for; the strip set is NOT in
  # docs/, which is precisely why it can be.
  # lane-inputs:
  #   **
  #   !docs/**
  #   !.agents/**
  #   !.claude/**
  #   !.codex/**
  #   !.mate/**
  #   !AGENTS.md
  #   !CLAUDE.md
  #   !.devkit/**
  #   !config/**
  #   !mk/**
  #   !scripts/kit/**
  #   !.copier-answers.devkit.yml
  # lane-tier: ship
  # lane-reads-opaque: check-projection.sh reads its path set out of
  #   scripts/lib/strip-set.txt at runtime, not a literal in this window —
  #   the extractor cannot resolve it. The ** claim above is still TRUE (the
  #   fourteen lines of reasoning above it), just unresolvable; this
  #   directive is P1's "opaque" verdict, not a narrowed glob.
  run_phase projection bash "$ROOT/scripts/check-projection.sh" --all
  exit 0
fi

if [ "$MODE" = validators ] || [ "$MODE" = full ]; then
  # THE STATIC BLOCK (release-speed P2, spec 02 T1): `validators` is this block
  # alone, `full` runs it ahead of any Go test. Collect-all in two cost tiers:
  #   tier 1  build-cli, gofmt, vet, golangci-lint, then REPO_GATES minus
  #           REPO_GATES_SLOW; any red -> name them all and stop
  #   tier 2  REPO_GATES_SLOW; any red -> name them all and stop
  # A green tree runs exactly the phases it ran before; only the order moved.
  split_repo_gates
  STATIC_COLLECT=1
  run_phase build-cli build_cli
  # lane-inputs:
  #   **/*.go
  run_phase gofmt check_gofmt
  # The tagged tree is a strict superset: this repository has no !livee2e
  # production file, so one vet invocation covers both ordinary and live code.
  # lane-inputs:
  #   **/*.go
  #   go.mod
  #   go.sum
  run_phase vet go vet -tags=livee2e ./...
  # lane-inputs:
  #   **/*.go
  #   go.mod
  #   go.sum
  #   .golangci.project.yml
  run_phase golangci-lint check_lint
  # shellcheck disable=SC2086 # the gate lists are space-separated names, split on purpose
  run_repo_gates $STATIC_FAST_GATES
  static_boundary "tier 2 (the slow gates), the Go tests and the logic tier"
  # shellcheck disable=SC2086
  run_repo_gates $STATIC_SLOW_GATES
  static_boundary "the Go tests and the logic tier"
  STATIC_COLLECT=""
  if [ "$MODE" = validators ]; then
    echo "validators-check: static block green (build-cli, gofmt, vet, golangci-lint, $STATIC_ALL_GATES). No tests ran."
    exit 0
  fi
fi

# lane-inputs:
#   **/*.go
#   go.mod
#   go.sum
#   schemas/dashboard-view-objects.schema.json
#   schemas/fixtures/dashboard-view-objects/**
#   web/design-source/cards.manifest.json
run_phase go-test run_go_tests
# Reads the coverage.out this run just produced plus its own policy source; the
# aggregate floor is a function of the whole Go tree, so it is declared as such
# rather than as the one package that holds the thresholds.
# lane-inputs:
#   **/*.go
#   go.mod
#   go.sum
run_phase coverage-policy go run internal/coveragepolicy/covercheck.go coverage.out

if [ "$MODE" = full ]; then
  # After the Go tests, not before: a broken package fails on the cheaper
  # untagged signal first. This is the logic tier's own lane inside the
  # merge gate (spec 09 §5a) — it needs no credentials and no network, so
  # unlike `live-e2e` it belongs here rather than fenced away from `check`.
  run_phase logic-e2e run_logic_tests
  echo "check: repo gates + Go gates green (coverage floor met)."
else
  echo "coverage: Go race suite green (coverage floor met)."
fi
