#!/usr/bin/env bash
# check-release-order.sh — nothing is published before the macOS companion is
# built. `make workflow-lint` runs it; its tooth is
# scripts/tests/check_release_order_test.sh.
#
# WHY. release.yml built the companion AFTER goreleaser had created the GitHub
# Release. When the hosted macOS runner was not given, the Release was already
# public and Latest, with no companion zip and no signed cohort.
#
# THE RULE, over release.yml: every job that can write the Release (effective
# `contents: write`, the job's own `permissions:` replacing the workflow's)
# needs `macos-notifier`, directly or through other jobs, and no status
# function in its `if:` lets it run after a failure. `macos-notifier` itself
# cannot write the Release and cannot `continue-on-error`.
#
# Usage: bash scripts/check-release-order.sh [workflow-file]
#
# The parser is the same 2-space-indent reading of GitHub Actions YAML that
# check-runner-economics.sh makes, not a general YAML parser.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
workflow="${1:-$ROOT/.github/workflows/release.yml}"

[ -r "$workflow" ] || {
  echo "workflow-lint: FAIL — release order: cannot read $workflow" >&2
  exit 1
}

awk -v builder="macos-notifier" '
  function clean(s) {
    sub(/[ \t]+#.*$/, "", s); gsub(/["\047]/, "", s)
    sub(/^[ \t]+/, "", s); sub(/[ \t]+$/, "", s)
    return s
  }
  function refuse(msg) { print "workflow-lint: FAIL — release order: " msg; bad = 1 }
  function writes(j) { return own[j] ? write[j] : (top_set ? top_write : 1) }
  function waits(j,    i, m, part, d) {
    if (j in memo) return memo[j]
    memo[j] = 0
    m = split(needs[j], part, ",")
    for (i = 1; i <= m; i++) {
      d = clean(part[i])
      if (d != "" && (d == builder || waits(d))) memo[j] = 1
    }
    return memo[j]
  }

  /^[ \t]*(#.*)?$/ { next }

  /^[^ \t]/ {
    in_jobs = ($0 ~ /^jobs:/); job = ""; in_top_perm = 0
    if ($0 ~ /^permissions:/) {
      v = $0; sub(/^permissions:/, "", v); v = clean(v)
      top_set = 1; in_top_perm = 1
      if (v ~ /write/) top_write = 1
    }
    next
  }
  in_top_perm && /^  contents:[ \t]*write/ { top_write = 1; next }

  in_jobs && /^  [A-Za-z0-9_-]+:/ {
    job = $0; sub(/^  /, "", job); sub(/:.*/, "", job)
    order[++jobs] = job; declared[job] = 1; key = ""
    next
  }
  job == "" { next }

  /^    [A-Za-z0-9_-]+:/ {
    key = $0; sub(/^    /, "", key); sub(/:.*/, "", key)
    v = $0; sub(/^    [A-Za-z0-9_-]+:/, "", v); v = clean(v)
    if (key == "permissions") { own[job] = 1; if (v ~ /write/) write[job] = 1 }
    if (key == "needs") { gsub(/[][]/, "", v); needs[job] = v }
    if (key == "if") cond[job] = v
    if (key == "continue-on-error" && v != "false") soft[job] = 1
    next
  }
  key == "permissions" && /^      contents:[ \t]*write/ { write[job] = 1 }
  key == "needs" && /^ +- / { v = $0; sub(/^ +- /, "", v); needs[job] = needs[job] "," v }
  key == "if" && /^      / { cond[job] = cond[job] " " clean($0) }

  END {
    if (!declared[builder]) {
      refuse("no `" builder "` job, so nothing holds the Release back until the macOS companion is built")
      exit 1
    }
    if (writes(builder)) refuse("`" builder "` can write the Release; give it job-level `permissions: contents: read`")
    if (soft[builder]) refuse("`" builder "` carries continue-on-error, so a failed build would not stop the Release")
    for (i = 1; i <= jobs; i++) {
      j = order[i]
      if (j == builder || !writes(j)) continue
      if (!waits(j)) refuse("`" j "` can write the Release and does not need `" builder "`, so it can publish before the macOS companion is built")
      if (cond[j] ~ /(always|failure|cancelled)[ \t]*\(/) refuse("`" j "` can write the Release and its `if:` runs it after a failed `" builder "`")
    }
    if (bad) exit 1
    print "workflow-lint: every job that can write the Release waits for the macOS companion."
  }
' "$workflow" >&2
