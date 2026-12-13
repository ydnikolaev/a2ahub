#!/usr/bin/env bash
# classify-guard.sh — the publish-boundary gate (make-ABI: wired into `make ceiling-check`
# and `make check-validators`).
#
# Invariant: the a2ahub repo tracks ONLY public (product) paths — plus the
# private-but-tracked classes below, stripped at publish — and every
# top-level entry in the working tree is EXPLICITLY classified — public (ALLOW),
# private (DENY), tracked-here-stripped-at-publish (PRIVATE_TRACKED and
# PRIVATE_ONLY_FILES, derived from strip-set.txt), machine-local (LOCAL_STATE:
# never tracked, must be ignored), pending-untrack (PENDING), or ephemeral
# (IGNORE). A new,
# unclassified entry is a RED: it forces a public/private decision instead of
# silently defaulting to whatever git happens to do. This is the "never forget
# to classify" guarantee.
#
# a2ahub-specific deviation from the sporo original this was ported from: docs/
# (planning) is tracked today and classified PENDING, not DENY — its untrack to
# a private planning home is deferred to publish-prep phase P6. Check 1
# TOLERATES a tracked PENDING path (note, no fail); DENY_DIRS/DENY_FILES still
# fail check 1 loudly; check 3 does NOT require PENDING dirs to be gitignored.
#
# Fail-closed: non-zero on any violation AND on its own internal error (set -e).
# The message prints the FIX, not the symptom.
#
# Honest limit: this guards new top-level entries and known globs. It does NOT
# catch a private note buried inside a public dir — that residual rests on the
# "planning goes in docs/" convention plus a secret scanner.

# lane-inputs: ALWAYS
# lane-reason: check 1 reads `git ls-files` over the whole tracked set (line 114) and check 2 globs every top-level working-tree entry with `for e in *` (line 123) — any newly tracked or newly appearing top-level path can flip the verdict
# lane-claims:
#   scripts/lib/strip-set.txt
# lane-reads-opaque: the publish boundary's private path set is read through
#   $STRIP_SET_FILE (defaulting to scripts/lib/strip-set.txt, declared in
#   lane-claims just above) so the teeth can point this at a fixture's own
#   list; the classifier resolves literals, not the seam variable.
# lane-reads-opaque: check 5 greps each PUBLIC gate script in turn — `grep -E ... "$public_file"` — where $public_file is bound by iterating ALLOW_FILES, this file's own literal list. The set is declared here and nowhere else, so the read is bounded by this script's own contents rather than by any caller input; the classifier resolves literals, not a loop variable.
set -euo pipefail

# The tree under judgement. Defaults to this repository, which is the only
# thing it was ever pointed at — and that is precisely why this gate was the
# last one in the repo with no teeth: a check that can only ever run against a
# tree that is green by construction has nowhere to put a violating fixture.
# `scripts/tests/classify_guard_test.sh` builds one repo per check and points
# this at it. Same shape as CONTRACT_CARRIED_SET_ROOT next door.
#
# The asymmetry that makes the teeth mean something: the BOUNDARY (ALLOW/DENY/
# PENDING/PRIVATE_ONLY, below) is declared in THIS file and is never read from
# the tree, while the tree supplies only the facts being judged. Teaching these
# lists to read from $CLASSIFY_GUARD_ROOT would make every fixture agree with
# itself and silently delete every case below — the same trap
# check_contract_carried_set.sh records in its own header.
cd "${CLASSIFY_GUARD_ROOT:-$(git rev-parse --show-toplevel)}"

# STRIP_PATHS: the publish boundary's private path set, read ONCE up here so
# that both PRIVATE_ONLY_FILES below and check 4 further down judge the SAME
# extraction. One entry per line; a trailing "/" marks a directory strip.
#
# It is read from scripts/lib/strip-set.txt — THE definition (release-loop-2026-08
# P3). It used to be scraped out of the publisher's own `STRIP=( )` array with
# awk, which worked only because the publisher is present here: that file lives
# under docs/ and is stripped, so the same derivation was impossible for
# .github/workflows/classify-guard.yml, the one reader that only ever runs on
# the PUBLIC checkout. That backstop therefore carried a hand-typed regex, and
# it had drifted by five of six entries. The list now ships, and all four
# readers parse this one file.
#
# STRIP_SET_FILE stays a variable rather than a literal so classify_guard_test.sh
# can point this at a fixture's own list (the CLASSIFY_GUARD_ROOT idiom): the
# BOUNDARY is still declared outside the tree under judgement, never read from it.
# A tree that PREDATES the move — this gate's own fixtures, and any worktree
# checked out at an older commit — still carries the list inside the
# publisher's `STRIP=( )` array, so that read is kept as a second HOME for the
# same list, never as a second copy of it. In this tree it can no longer
# succeed: the publisher builds its array from the file and has no literal
# left, so a missing strip-set.txt yields nothing here and check 4 refuses,
# which is the fail-closed direction.
STRIP_SET_FILE="${STRIP_SET_FILE:-scripts/lib/strip-set.txt}"
PUBLISHER=docs/runbooks/publish-to-public.sh
STRIP_PATHS=""
# `|| true` on both reads is load-bearing: grep exits 1 on no match, and under
# `set -euo pipefail` that failure propagates out of the command substitution
# and kills this script BEFORE any refusal can print — a bare non-zero exit
# with no message at all, which is the shape that gets misdiagnosed as an
# unrelated crash. See check 4's own note.
if [ -f "$STRIP_SET_FILE" ]; then
  STRIP_PATHS="$(grep -Ev '^[[:space:]]*(#|$)' "$STRIP_SET_FILE" || true)"
elif [ -f "$PUBLISHER" ]; then
  STRIP_PATHS="$(awk '/^STRIP=\(/{inside=1} inside{print} inside&&/\)/{exit}' "$PUBLISHER" |
    grep -oE -- '--path [^ )]+' | sed 's/^--path //' || true)"
fi

flag() { printf '  \033[31m✗\033[0m %s\n' "$1" >&2; fail=1; }
note() { printf '  \033[33m•\033[0m %s\n' "$1" >&2; }
in_list() { local n=$1; shift; local x; for x in "$@"; do [ "$x" = "$n" ] && return 0; done; return 1; }
top() { printf '%s' "${1%%/*}"; }

# ── SSOT of the public/private boundary.──────────────────────────────────────────
# Every DENY entry MUST also be in .gitignore — check 3 asserts it, so the two can
# never drift into a leak. PENDING entries are deliberately NOT required to be
# gitignored (see docs/ above) until they graduate to DENY.
# `.claude-plugin` and `plugins` are PUBLIC and are the point: they are the
# install surface this repository offers Claude Code, Codex and Antigravity
# (built-not-listed-2026-08 P4). The CATALOGUE must sit at the repository root
# — Claude Code requires `.claude-plugin/marketplace.json` there — while the
# plugin it names lives under `plugins/`, which is why two entries appear here
# rather than one.
ALLOW_DIRS=( .github .claude-plugin cmd integrations internal plugins schemas skill space-template testkit seeds feedback web ui releasenotes )
PUBLIC_VALIDATOR_FILES=(
  scripts/check-dashboard-cards.sh
  scripts/check-dashboard-derivation.sh
  scripts/check-lane-declarations.sh
  # Found by deriving PRIVATE_ONLY_FILES from the publisher's STRIP set
  # instead of hand-typing it (release-loop-2026-08 P5): neither script was
  # ever in STRIP, so both ship, and PRIVATE_ONLY_FILES claiming otherwise was
  # itself the drift the derivation exists to remove.
  scripts/check-notify-secrets.sh
  scripts/check-notify-workflow.sh
  # answers-that-hold-2026-08 P11 and P12. Both read ONLY shipped code —
  # internal/spacenotify plus the binary's own `__catalog --vocabulary`, and
  # internal/mcp — so both ship rather than being presence-gated private
  # gates: a gate whose inputs are public and whose script is not is skipped
  # in every public checkout, which is the class check 4 exists to refuse.
  scripts/check-notify-selector-coverage.sh
  # built-not-listed-2026-08 P6. PUBLIC because every input ships: the plugin
  # manifests under `plugins/`, the catalogue at `.claude-plugin/`, and both
  # canonical sides — the binary built from `cmd/`+`internal/`, and
  # `skill/`'s shipped content. A private gate over public artifacts is
  # skipped in every public checkout, which is the class check 4 refuses.
  scripts/check-plugin-manifests.sh
  # Its teeth ship with it, per the rule strip-set.txt states for every other
  # public validator: a tooth is public because ITS GATE is. HARNESS_TEETH
  # names this file, so stripping it makes `make harness-check` report
  # rostered-but-absent in every public checkout — the gate-vanishes-in-public
  # class, one level up.
  scripts/tests/check_plugin_manifests_test.sh
  scripts/tests/build_mcpb_test.sh
  scripts/tests/check_mcp_publish_preconditions_test.sh
  # release-speed-2026-11 P2: the static block's own teeth. PUBLIC because
  # scripts/verify.sh is, and harness-check runs every scripts/tests/*_test.sh
  # in a public checkout.
  scripts/tests/verify_static_block_test.sh
  # release-speed-2026-11 P5: the teeth runner's own tooth. PUBLIC because the
  # runner it drives is, and harness-check runs every scripts/tests/*_test.sh
  # in a public checkout.
  scripts/tests/harness_run_test.sh
  scripts/check-mcp-publish-preconditions.sh
  scripts/check-mcp-schema-decodable.sh
  # answers-that-hold-2026-08 P4/P13. PUBLIC for the same reason the two above
  # are: their inputs are SHIPPED code (internal/cli/**, releasenotes/**), the
  # Makefile that names them in REPO_GATES is itself public, and a public
  # checkout's own `make ceiling-check` therefore has to be able to run them. A gate
  # named by a public Makefile whose script is stripped is the v0.19.9 defect
  # this list exists to prevent.
  #
  # Their BUDGET files ship with them, and that is not a detail: each gate
  # READS its budget, so a public gate with a stripped budget is P14 check 5
  # exactly — a shipped file naming a path the publisher removes.
  scripts/check-refusal-ratchet.sh
  scripts/check-vocabulary-carriers.sh
  scripts/check-deadcode-ceiling.sh
  scripts/check-discard-ceiling.sh
  scripts/lib/refusal-ratchet-budget.txt
  scripts/check-release-note-detect.sh
  scripts/lib/release-note-detect-budget.txt
  # ci-changes.sh is PUBLIC because `.github/workflows/ci.yml` calls it, and a
  # workflow that is published without the script it invokes is exactly the
  # v0.19.9 defect this list exists to prevent (see publish-to-public.sh's own
  # header): the private tree stayed green while the candidate refused.
  scripts/ci-changes.sh
  scripts/ci-skill-drift.sh
  scripts/ci-usage-report.sh
  scripts/check-runner-economics.sh
  scripts/check-frozen-allowlist.sh
  scripts/ci-parity.sh
  scripts/ci-parity-docker.sh
  scripts/ci-parity.Dockerfile
  scripts/ci-parity-entrypoint.sh
  # PUBLIC with the script it tests: a linked-worktree fixture over the shipped
  # ci-parity-docker.sh, and a public checkout carries that script.
  scripts/tests/ci_parity_docker_worktree_test.sh
  # PUBLIC with the script it tests: the exclude-list teeth over the shipped
  # ci-parity-entrypoint.sh, and a public checkout carries that script.
  scripts/tests/ci_parity_entrypoint_excludes_test.sh
  scripts/feedback-intake-policy.sh
  scripts/lib/lane-ungated.txt
  scripts/lib/lane-opaque-ceiling.txt
  scripts/lib/vocabulary-carrier-ceiling.txt
  scripts/lib/deadcode-ceiling.txt
  scripts/lib/discard-ceiling.txt
  scripts/lib/job-timeouts.tsv
  scripts/lib/ci-usage-window.json
  scripts/lib/gate-lib.sh
  scripts/check_contract_carried_set.sh
  scripts/check_event_writer_receipts.sh
  scripts/check_live_e2e_evidence.sh
  scripts/check_localserver_readonly_routes.sh
  scripts/check_operational_projection_single_source.sh
  scripts/check_work_checkpoint_schema.sh
  scripts/tests/check_contract_carried_set_test.sh
  scripts/tests/check_event_writer_receipts_test.sh
  scripts/tests/check_live_e2e_evidence_test.sh
  scripts/tests/check_localserver_readonly_routes_test.sh
  scripts/tests/check_operational_projection_single_source_test.sh
  scripts/tests/check_work_checkpoint_schema_test.sh
  scripts/tests/check_human_gates_test.sh
  # computed-not-listed-2026-08 P4. PUBLIC: every input it reads ships —
  # schemas/verdict-exit-codes.yaml (schemas/ is an ALLOW_DIR), internal/cli/**
  # and cmd/a2a/{wire,catalog}.go. A public Makefile names it in REPO_GATES, so
  # a public checkout's own `make ceiling-check` has to be able to run it.
  scripts/check-verdict-exit-mapping.sh
  scripts/tests/check_verdict_exit_mapping_test.sh
  scripts/tests/check_loop_reachability_test.sh
  scripts/tests/check_loop_coverage_test.sh
  scripts/tests/classify_guard_test.sh
  # devkit-adoption-2026-12 PUBLISH-BOUNDARY: the teeth of the tracked-here,
  # stripped-at-publish class. PUBLIC because its gate is.
  scripts/tests/classify_guard_private_tracked_test.sh
  # answers-that-hold-2026-08 P3. PUBLIC for the reason the P11/P12 pair above
  # is: the gate's whole universe is the SHIPPED binary's own
  # `__catalog --surfaces --json`, its comparand is schemas/render-ledger.yaml
  # (schemas/ is an ALLOW_DIR, so the budget ships with the gate), and the
  # Makefile that names it in REPO_GATES is public. A public checkout's
  # `make ceiling-check` has to be able to run it.
  scripts/check-render-ledger.sh
  scripts/tests/check_render_ledger_test.sh
  # answers-that-hold-2026-08 P8, same argument again: the gate's universe is
  # the shipped binary's own `__catalog`, its comparand is
  # skill/a2ahub/docs-manifest.json (which ships), and it drives `a2a docs`
  # to prove each topic it names is accepted. Every input is public, so the
  # script must be too.
  scripts/check-usage-workflow.sh
  scripts/tests/check_usage_workflow_test.sh
  # release-speed-2026-11 P9. PUBLIC: it runs as a repo gate (REPO_GATES) in
  # public CI, reads only tracked shell, and the Makefile that names it is public.
  scripts/check-pipefail-early-exit.sh
  scripts/tests/check_pipefail_early_exit_test.sh
)
ALLOW_FILES=( server.json .gitignore .golangci.project.yml .goreleaser.yaml .gitleaks.toml .govulncheck-allow.txt Makefile SECURITY.md README.md LICENSE NOTICE go.mod go.sum cc-coverage.yaml scripts/install.sh scripts/dev-install.sh scripts/deliver.sh scripts/lib/tree-identity.sh scripts/lib/harness-run.sh scripts/lib/projection-tree.sh scripts/e2e-authoring-smoke.sh scripts/classify-guard.sh scripts/release-preflight.sh scripts/check-release-notes-freshness.sh scripts/check-flaky-tests.sh scripts/lib/flaky-tests.txt scripts/check-roadmap-release-decisions.sh scripts/check-provider-tier-deferral.sh scripts/check-unmeasured-reach.sh scripts/bump-space-template.sh scripts/check-gosec-scope.sh scripts/check-readme.sh scripts/dashboard-template-drift.sh scripts/check-view-vocabulary.sh scripts/check-pendency-uniqueness.sh scripts/check-loop-coverage.sh scripts/check-human-gates.sh scripts/check-loop-reachability.sh scripts/check-prose-roster.sh scripts/check-prose-coverage.sh scripts/check-operational-confidence.sh scripts/check-error-codes.sh scripts/verify.sh scripts/build-release-cohort.sh scripts/build-mcpb.sh scripts/lib/mcpb-manifest.template.json scripts/rewrite-server-json.sh scripts/release-postflight.sh scripts/lib/strip-set.txt "${PUBLIC_VALIDATOR_FILES[@]}" )
# scripts/ is handled below (install.sh + e2e-authoring-smoke.sh are the public exceptions).
DENY_DIRS=( .sporo )
# HISTORY_DIRS: strip-set directories that published history still holds files
# under (commits 727309b7 to b3e531f7) but no checkout may hold. Unlike DENY they
# are never present and never ignored, so a tree that reappears is an UNCLASSIFIED
# top-level entry (check 2) and a tracked file under one is flagged by check 1's
# generic branch. The strip set keeps them for good: the publisher strips every
# commit. The three directories are the next line; nothing else reads it but the
# derivation loop below, which skips it as it skips DENY_DIRS.
HISTORY_DIRS=( .agents .codex .mate )
DENY_FILES=( AGENTS.md )
PENDING_DIRS=( docs )   # deferred to P6 — tracked today, tolerated by check 1, classified by check 2, exempt from check 3.
# LOCAL_STATE: machine-local state. NEVER tracked, and .gitignore MUST hide it.
# A literal list like DENY — a boundary this file declares, never one read from
# the tree under judgement. It sits INSIDE trees that are tracked here
# (.claude/), so it cannot be derived from strip-set.txt and must be decided
# before PRIVATE_TRACKED's note. A trailing "/" is a directory: the exact path
# and everything under it (a2a creates `.claude/skills/a2ahub` as a symlink,
# internal/surface/link.go). LOCAL_STATE_GLOB is the basename class `*.local.*`,
# anywhere in the tree (devkit-adoption LR-2). The two sporo skills are `sporo
# update`'s: untracked, and since `.claude/` is tracked they must be ignored.
LOCAL_STATE=( .claude/settings.local.json .claude/.telemetry/ .claude/launch.json .claude/worktrees/ .claude/skills/a2ahub/ .claude/skills/sporo-recipe/ .claude/skills/sporo-seed/ )
LOCAL_STATE_GLOB='*.local.*'   # read by is_local_state below (as a literal case pattern) and named in check 3
LOCAL_STATE_GLOB_PROBE=config/_probe.local.env   # a path the class matches, for check 3
# PRIVATE_ONLY_FILES: tracked HERE, deliberately stripped at publish. Same
# shape as PENDING_DIRS (tracked, not published, so not required to be
# gitignored) but permanent rather than deferred — these live inside an
# ALLOW_DIRS tree, so without this list they would classify as "public" and the
# guard would be lying about the boundary.
#
# DERIVED from STRIP_PATHS (scripts/lib/strip-set.txt, read above) — never a
# second, hand-typed copy. Filtered to individual FILE entries minus DENY_FILES
# (a DENY file is never tracked: listing it here let a force-tracked AGENTS.md
# print a note and pass). A trailing "/" is a directory strip: it is the
# PRIVATE_TRACKED list's concern, below. Until this derivation, this WAS a
# hand-typed second copy, and it had already drifted: it named
# scripts/check-notify-secrets.sh and scripts/check-notify-workflow.sh as
# stripped when the publisher strips neither — both ship, and the Makefile's
# private-gate guard printed "absent (public checkout)" about files that are
# present.
#
# PRIVATE_TRACKED is the directory half, derived in the same loop: the strip
# set's directory entries minus DENY_DIRS (untracked, ignored) minus PENDING_DIRS
# (tracked, tolerated, not required un-ignored). What is left is tracked HERE,
# stripped at publish, and must NOT be ignored (check 3) — `.claude .devkit
# config mk scripts/kit` today (D-2). Entries are kept without the trailing "/".
PRIVATE_ONLY_FILES=()
PRIVATE_TRACKED=()
if [ -n "$STRIP_PATHS" ]; then
  while IFS= read -r entry; do
    [ -n "$entry" ] || continue
    case "$entry" in
      */)
        in_list "${entry%/}" "${DENY_DIRS[@]}" "${HISTORY_DIRS[@]}" "${PENDING_DIRS[@]}" && continue
        PRIVATE_TRACKED+=("${entry%/}") ;;
      *)
        in_list "$entry" "${DENY_FILES[@]}" && continue
        PRIVATE_ONLY_FILES+=("$entry") ;;
    esac
  done <<< "$STRIP_PATHS"
fi

# under_dir <path> <dir>: <path> is <dir> itself or anything beneath it, at a
# path boundary (`.claude` is not `.claude-plugin`).
under_dir() { local d="${2%/}"; [ "$1" = "$d" ] || [[ "$1" == "$d"/* ]]; }
# private_tracked_dir <path>: sets PRIVATE_HIT to the PRIVATE_TRACKED directory
# holding <path>. A global, not a printed value: check 1 calls this once per
# tracked path, and a command substitution per path is a fork per path.
PRIVATE_HIT=""
private_tracked_dir() {
  local d
  for d in "${PRIVATE_TRACKED[@]:-}"; do
    [ -n "$d" ] || continue
    if under_dir "$1" "$d"; then PRIVATE_HIT="$d"; return 0; fi
  done
  return 1
}
# is_local_state <path>: <path> is a LOCAL_STATE entry, beneath one, or a
# basename in the LOCAL_STATE_GLOB class.
is_local_state() {
  local e
  for e in "${LOCAL_STATE[@]}"; do
    under_dir "$1" "$e" && return 0
  done
  case "${1##*/}" in *.local.*) return 0 ;; esac   # LOCAL_STATE_GLOB, written out: a case pattern is a literal here
  return 1
}
# .history is the editor's own local-history tree (VS Code writes timestamped
# snapshots of edited files there). Ephemeral and machine-local like .DS_Store:
# never tracked, never published, and it reappears the moment anyone edits a
# file, so classifying it once beats re-deciding it on every red gate.
# .artifacts is an agent tool's scratch tree (an empty .artifacts/browser
# appeared at the repo root on 2026-10-27, written by no repo code). It is
# local and ephemeral like .history: never tracked, never published.
# .a2ahub is the a2a skill link's target dir (devkit harness.py:80-81 wants it
# ignored): machine-local, outside every tracked tree, never tracked or published.
# .cache is devkit's cache root (cache-trim.sh's <checkout>/.cache/: the lint
# cache, and CI's Go build cache, LR-20); never tracked or published.
IGNORE=( .git a2a bin dist go.work go.work.sum coverage.out .DS_Store .env .a2a .a2ahub .history .artifacts .cache )

fail=0
# ── 1. No private path is tracked in this repo (the core teeth). ──────────────────
# Decided in this order, so a path lands in exactly one class:
#   ALLOW_FILES (public) → DENY (a flag, always) → LOCAL_STATE (a flag, always)
#   → PRIVATE_ONLY_FILES / PRIVATE_TRACKED (a note) → ALLOW_DIRS, the scripts/
#   branch, PENDING (a note, once per dir) and the generic flag.
# DENY and LOCAL_STATE come before every note: PRIVATE_ONLY_FILES once held
# AGENTS.md, and a note decided first let a force-tracked DENY file pass.
# PRIVATE_TRACKED comes before the scripts/ branch because scripts/kit/ sits
# under scripts/.
pending_noted=()
private_noted=()
while IFS= read -r f; do
  [ -z "$f" ] && continue
  in_list "$f" "${ALLOW_FILES[@]}" && continue
  t=$(top "$f")
  if in_list "$t" "${DENY_DIRS[@]}" || in_list "$f" "${DENY_FILES[@]}"; then
    flag "tracked but NOT public: $f  → 'git rm --cached $f' (private), or add it to ALLOW in scripts/classify-guard.sh (public)"
    continue
  fi
  if is_local_state "$f"; then
    flag "tracked machine-local state: $f  → 'git rm --cached $f'; local state is never committed (LOCAL_STATE in scripts/classify-guard.sh), and .gitignore must hide it"
    continue
  fi
  if in_list "$f" "${PRIVATE_ONLY_FILES[@]:-}"; then
    note "private-only (tracked here, stripped at publish): $f"
    continue
  fi
  if private_tracked_dir "$f"; then
    if ! in_list "$PRIVATE_HIT" "${private_noted[@]:-}"; then
      note "private-only (tracked here, stripped at publish): $PRIVATE_HIT/"
      private_noted+=("$PRIVATE_HIT")
    fi
    continue
  fi
  in_list "$t" "${ALLOW_DIRS[@]}" && continue
  if [ "$t" = scripts ]; then
    [ "$f" = "scripts/install.sh" ] && continue
    [ "$f" = "scripts/dev-install.sh" ] && continue
    [ "$f" = "scripts/e2e-authoring-smoke.sh" ] && continue
    [ "$f" = "scripts/release-preflight.sh" ] && continue
    [ "$f" = "scripts/check-release-notes-freshness.sh" ] && continue
    [ "$f" = "scripts/check-release-record.sh" ] && continue
    [ "$f" = "scripts/check-roadmap-release-decisions.sh" ] && continue
    [ "$f" = "scripts/check-gosec-scope.sh" ] && continue
    [ "$f" = "scripts/check-readme.sh" ] && continue
    [ "$f" = "scripts/check-operational-confidence.sh" ] && continue
    [ "$f" = "scripts/build-release-cohort.sh" ] && continue
    [ "$f" = "scripts/build-mcpb.sh" ] && continue
    [ "$f" = "scripts/rewrite-server-json.sh" ] && continue
    # install.sh's own regression net (P40 AC-1002.*) — public for the same
    # reason install.sh is. Matched as a prefix, not a filename: it is a Go
    # test package, so a second file in it is normal growth, not a new
    # boundary decision. Mirrored by `!scripts/installsh/` in .gitignore.
    case "$f" in scripts/installsh/*) continue ;; esac
    case "$f" in scripts/releasebody/*) continue ;; esac
    flag "tracked but NOT public: $f  → 'git rm --cached $f' (private), or add it to ALLOW in scripts/classify-guard.sh (public)"
    continue
  fi
  if in_list "$t" "${PENDING_DIRS[@]:-}"; then
    if ! in_list "$t" "${pending_noted[@]:-}"; then
      note "pending-untrack (deferred to P6): $t/"
      pending_noted+=("$t")
    fi
    continue
  fi
  flag "tracked but NOT public: $f  → 'git rm --cached $f' (private), or add it to ALLOW in scripts/classify-guard.sh (public)"
done < <(git -c core.quotePath=false ls-files)

# ── 2. Every present top-level entry is classified. ──────────────────────────────
# `for e in *` with dotglob/nullglob — NOT `$(ls -A)`, whose UNQUOTED word-split
# lets a top-level entry whose name contains IFS whitespace evade classification
# (a gate that greens on an unclassified entry is a hole). dotglob makes `*`
# include dotfiles; nullglob makes an empty tree a clean no-op; neither yields
# `.`/`..`. Scoped to this loop; check 3 below uses no globs.
shopt -s dotglob nullglob
private_tops=()
for d in "${PRIVATE_TRACKED[@]:-}"; do
  if [ -n "$d" ]; then private_tops+=("$(top "$d")"); fi
done
for e in *; do
  t=$(top "$e")
  in_list "$t" "${ALLOW_DIRS[@]}" && continue
  in_list "$e" "${ALLOW_FILES[@]}" && continue
  in_list "$t" "${DENY_DIRS[@]}" && continue
  in_list "$e" "${DENY_FILES[@]}" && continue
  in_list "$t" "${PENDING_DIRS[@]:-}" && continue
  in_list "$t" "${private_tops[@]:-}" && continue        # a PRIVATE_TRACKED directory's top segment
  in_list "$e" "${PRIVATE_ONLY_FILES[@]:-}" && continue  # a top-level PRIVATE_ONLY_FILES entry
  [ "$t" = scripts ] && continue
  in_list "$t" "${IGNORE[@]}" && continue
  flag "UNCLASSIFIED top-level entry: $e  → decide public/private, add it to ALLOW or DENY in scripts/classify-guard.sh"
done
shopt -u dotglob nullglob

# ── 3. Manifest ↔ .gitignore coherence: every DENY is actually ignored. ──────────
# PENDING_DIRS (docs/) is deliberately excluded — it is not gitignored yet.
# --no-index: this is a pure pattern-match check ("would .gitignore hide this
# path"), independent of whether the path happens to be tracked right now. A
# tracked path is never reported "ignored" by plain `git check-ignore` (that's
# real git semantics, not a bug) — pre-untrack, the DENY paths ARE still
# tracked, and without --no-index this check would false-fail alongside check 1
# instead of proving the manifest/.gitignore text agree.
for d in "${DENY_DIRS[@]}"; do
  git check-ignore -q --no-index -- "$d/_probe" || flag "DENY dir not ignored: $d/  → add '$d/' to .gitignore (else it can be committed)"
done
for f in "${DENY_FILES[@]}"; do
  git check-ignore -q --no-index -- "$f" || flag "DENY file not ignored: $f  → add '$f' to .gitignore"
done
# The opposite direction (D-2): what is tracked HERE and stripped at publish must
# NOT be ignored, else `git add` of the render refuses it and `-f` hides the leak
# from every later check. PRIVATE_TRACKED directories are probed by a path
# beneath them, the top-level PRIVATE_ONLY_FILES entries by the path itself.
for d in "${PRIVATE_TRACKED[@]:-}"; do
  [ -n "$d" ] || continue
  if git check-ignore -q --no-index -- "$d/_probe"; then
    flag "PRIVATE-TRACKED dir is ignored: $d/  → remove the rule that hides '$d/' from .gitignore (tracked here, stripped at publish)"
  fi
done
for f in "${PRIVATE_ONLY_FILES[@]:-}"; do
  case "$f" in ""|*/*) continue ;; esac   # top-level entries only; nested ones keep their own handling
  if git check-ignore -q --no-index -- "$f"; then
    flag "PRIVATE-ONLY file is ignored: $f  → remove the rule that hides '$f' from .gitignore (tracked here, stripped at publish)"
  fi
done
# LOCAL_STATE is the other half: never tracked, so it must be ignored. A
# directory entry is probed by a path beneath it, the glob class by one path.
for e in "${LOCAL_STATE[@]}"; do
  case "$e" in */) probe="${e}_probe" ;; *) probe="$e" ;; esac
  git check-ignore -q --no-index -- "$probe" || flag "LOCAL_STATE not ignored: $e  → add it to .gitignore (machine-local state, never committed)"
done
git check-ignore -q --no-index -- "$LOCAL_STATE_GLOB_PROBE" || flag "LOCAL_STATE class not ignored: $LOCAL_STATE_GLOB (probe $LOCAL_STATE_GLOB_PROBE)  → add '$LOCAL_STATE_GLOB' to .gitignore"
git check-ignore -q --no-index -- scripts/_probe || flag "scripts/ not ignored  → add 'scripts/*' to .gitignore"
if git check-ignore -q --no-index -- scripts/install.sh; then
  flag "scripts/install.sh must stay PUBLIC  → add '!scripts/install.sh' to .gitignore"
fi
if git check-ignore -q --no-index -- scripts/e2e-authoring-smoke.sh; then
  flag "scripts/e2e-authoring-smoke.sh must stay PUBLIC  → add '!scripts/e2e-authoring-smoke.sh' to .gitignore"
fi
if git check-ignore -q --no-index -- scripts/release-preflight.sh; then
  flag "scripts/release-preflight.sh must stay PUBLIC (the pre-tag release gate)  → add '!scripts/release-preflight.sh' to .gitignore"
fi
if git check-ignore -q --no-index -- scripts/check-release-notes-freshness.sh; then
  flag "scripts/check-release-notes-freshness.sh must stay PUBLIC (the offline notes gate)  → add '!scripts/check-release-notes-freshness.sh' to .gitignore"
fi
if git check-ignore -q --no-index -- scripts/check-release-record.sh; then
  flag "scripts/check-release-record.sh must stay PUBLIC (the release-record gate: it runs inside \`make ceiling-check\`, and a gate absent from the public checkout is green there while red here)  → add '!scripts/check-release-record.sh' to .gitignore"
fi
if git check-ignore -q --no-index -- scripts/check-gosec-scope.sh; then
  flag "scripts/check-gosec-scope.sh must stay PUBLIC (the gosec scope gate)  → add '!scripts/check-gosec-scope.sh' to .gitignore"
fi
if git check-ignore -q --no-index -- scripts/check-readme.sh; then
  flag "scripts/check-readme.sh must stay PUBLIC (the README release gate)  → add '!scripts/check-readme.sh' to .gitignore"
fi
# Release-time scripts a PUBLIC workflow invokes by path. If one is ignored the
# published tree carries a workflow calling a file that is not there — the
# v0.19.9 defect, at release time instead of gate time. This was one hand-typed
# check until 2026-08-30; built-not-listed-2026-08 P5 added two more callers, so
# it is a list rather than a fourth copy of the same three lines.
for f in \
  "scripts/build-release-cohort.sh:the signed cohort manifest builder, called by release.yml" \
  "scripts/build-mcpb.sh:the .mcpb bundle builder, called by release.yml" \
  "scripts/lib/mcpb-manifest.template.json:the bundle manifest template, READ BY PATH by the public build-mcpb.sh" \
  "scripts/rewrite-server-json.sh:the registry substitution, called by publish-mcp.yml"
do
  path="${f%%:*}"; why="${f#*:}"
  if git check-ignore -q --no-index -- "$path"; then
    flag "$path must stay PUBLIC ($why)  → add '!$path' to .gitignore"
  fi
done
for f in "${PUBLIC_VALIDATOR_FILES[@]}"; do
  if git check-ignore -q --no-index -- "$f"; then
    flag "$f must stay PUBLIC (operational-confidence validator/gate)  → unignore it in .gitignore"
  fi
done
if git check-ignore -q --no-index -- scripts/classify-guard.sh; then
  flag "scripts/classify-guard.sh must stay PUBLIC (it IS this gate)  → add '!scripts/classify-guard.sh' to .gitignore"
fi
if git check-ignore -q --no-index -- scripts/releasebody/main.go; then
  flag "scripts/releasebody/ must stay PUBLIC (it renders GitHub Release notes from the shipped SSOT)  → add '!scripts/releasebody/' to .gitignore"
fi

# ── check 4: the publisher's STRIP set may not delete a file this gate calls PUBLIC. ──
#
# PRIVATE_ONLY_FILES above is now DERIVED from the same STRIP_PATHS read at
# the top of this script, so the two cannot drift from EACH OTHER any more —
# but a public file classified here (ALLOW_FILES) can still drift from
# STRIP_PATHS itself, in the other direction: the publisher stripping
# something this gate calls public. That is what this check still catches.
# On 2026-08-06 that happened: P12 added `scripts/lib/lane-ungated.txt` —
# classified PUBLIC right here, in PUBLIC_VALIDATOR_FILES — while the
# publisher went on stripping the whole of `scripts/lib/`. So the public tree
# shipped `check-lane-declarations.sh` without the list it reads, and
# `make ceiling-check` refused on its first phase.
#
# It cost a full release cycle to find, because it is invisible from here: the
# private tree is green by construction, and the ONLY thing that executes the
# filtered tree is a candidate. None had been cut between P12 landing and
# v0.19.9.
#
# Guarded on the presence of a strip-set HOME, not of the publisher: since
# release-loop-2026-08 P3 the list lives in scripts/lib/strip-set.txt, which
# SHIPS, so this check now bites in a public checkout too — one more place the
# 2026-08-06 shape can be caught. A tree carrying neither home has nothing to
# compare against, and skipping is the honest answer there, not a failure.
if [ -f "$STRIP_SET_FILE" ] || [ -f "$PUBLISHER" ]; then
  # `|| true` is load-bearing, and it was missing until 2026-08-18. `grep`
  # exits 1 when it matches nothing; under `set -euo pipefail` that failure
  # propagates out of the command substitution and kills the script BEFORE the
  # refusal below can print. So a publisher whose STRIP block this cannot read
  # produced a bare non-zero exit with no message at all — fail-closed, but
  # mute, which is the shape that gets misdiagnosed as an unrelated crash. This
  # gate's own header promises "the message prints the FIX, not the symptom".
  # Found by writing the teeth (scripts/tests/classify_guard_test.sh); the
  # branch had been unreachable dead code since check 4 was written. Preserved
  # here even though STRIP_PATHS is now read once at the top: the top-of-file
  # read has the same `|| true` and this guard still needs its OWN check,
  # because "a strip-set home EXISTS but yielded nothing" is exactly the state
  # STRIP_PATHS="" cannot otherwise distinguish from "no home is present".
  #
  # An EMPTY strip set is never "nothing to strip". It means git filter-repo
  # would be handed no --path at all and force-push the private tree, and it
  # means every derived reader below judges a boundary that classifies
  # everything as public. Fail-closed, loudly, naming both homes.
  strip_paths="$STRIP_PATHS"
  if [ -z "$strip_paths" ]; then
    flag "the publish boundary's private path set is EMPTY — $STRIP_SET_FILE is absent or lists nothing, and could not read its STRIP=( ) block from $PUBLISHER either; this check cannot vouch for the boundary  → restore scripts/lib/strip-set.txt"
  fi
  for public_file in "${ALLOW_FILES[@]}"; do
    while IFS= read -r stripped; do
      [ -n "$stripped" ] || continue
      case "$stripped" in
        */)
          # a directory strip swallows everything beneath it
          case "$public_file" in
            "$stripped"*)
              flag "$public_file is classified PUBLIC here but $PUBLISHER strips '$stripped' — it will be absent from every candidate" ;;
          esac ;;
        *)
          [ "$public_file" = "$stripped" ] &&
            flag "$public_file is classified PUBLIC here but $PUBLISHER strips it by name" ;;
      esac
    done <<< "$strip_paths"
  done
fi

# ── 5. A PUBLIC gate must not `source` a file that is not itself public. ──────
#
# Check 4 above catches a public file the publisher strips BY NAME. It cannot
# see the shape that actually shipped: a public script whose DEPENDENCY is
# private. On 2026-08-12, seven tracked gates in REPO_GATES sourced
# `scripts/lib/gate-lib.sh`, which STRIP deleted as part of `scripts/lib/`. Each
# of them dies in the filtered candidate with "No such file or directory" and
# then "GATE_ROOT: unbound variable", and `make ceiling-check` refuses on the first —
# while the private tree is green by construction, because the file is right
# there.
#
# It is the same defect check 4 was written for after the 2026-08-06
# lane-ungated.txt incident ("it cost a full release cycle to find"), one edge
# further out in the graph: that time the missing thing WAS the public file,
# this time it was what the public file reads. Seven gates instead of one, and
# four of them shipped during P13.
#
# The extractor is deliberately literal — a `source "$(dirname ...)/lib/x.sh"`
# line resolves to `scripts/lib/x.sh` and nothing cleverer. A sourced path this
# cannot resolve is NOT silently passed: it is flagged, the same refuse-loudly
# rule the lane declaration parser uses for a construct it cannot read.
for public_file in "${ALLOW_FILES[@]}"; do
  case "$public_file" in scripts/*.sh) ;; *) continue ;; esac
  [ -f "$public_file" ] || continue
  while IFS= read -r line; do
    # Only the self-locating form this repo actually writes:
    #   source "$(dirname "${BASH_SOURCE[0]}")/lib/gate-lib.sh"
    #
    # TWO forms, both literal-resolvable, and the second is not a stylistic
    # variant. A gate whose own tooth runs it under a MINIMAL PATH — to prove
    # an absent tool reports UNMEASURED rather than a verdict — has no
    # `dirname` on that PATH either, so `$(dirname ...)` cannot locate the
    # script and the refusal it exists to make becomes impossible. Parameter
    # expansion is a bash builtin and has none of that dependency.
    # Taught here rather than skipped, as the refusal below instructs.
    dep="$(printf '%s' "$line" |
      sed -n -e 's|.*\$(dirname "\${BASH_SOURCE\[0\]}")/\([^"]*\)".*|\1|p' \
             -e 's|.*"\${BASH_SOURCE\[0\]%/\*}/\([^"]*\)".*|\1|p')"
    if [ -z "$dep" ]; then
      # A sourced path this cannot resolve is flagged, never passed silently —
      # the same refuse-loudly rule the lane parser applies to a construct it
      # cannot read. If a new form appears, teach the extractor; do not widen
      # the skip.
      flag "$public_file has a \`source\` line this check cannot resolve to a literal path, so the boundary cannot be vouched for: $line"
      continue
    fi
    dep="scripts/$dep"
    in_list "$dep" "${ALLOW_FILES[@]}" ||
      flag "$public_file sources $dep, which is NOT classified PUBLIC — the gate ships without the file it reads and dies on the candidate's first \`make ceiling-check\`"
  done < <(grep -E '^[[:space:]]*(source|\.)[[:space:]]' "$public_file")
done

# ── 5b. A shipped file's own CONTENT must not NAME a path the publisher strips. ──
#
# Check 4 above catches a public FILE the publisher strips by name; check 5
# catches a public file whose `source` DEPENDENCY is private. Neither sees the
# third edge of the same graph: a public file whose CONTENT points a reader at
# a path that will not exist for them. `schemas/envelope/v2/contract.schema.json`
# shipped exactly that — a JSON Schema `description`, embedded via
# `schemas/embed.go` and published, naming a `docs/` spec path that
# `git ls-tree public/main docs/` returns nothing for.
#
# Scope, measured (answers-that-hold-2026-08 P14 AC-12): the same sweep across
# the rest of the shipped tree (cmd/, internal/, .github/, feedback/, ...)
# returns roughly two orders of magnitude more hits than schemas/** does —
# internal cross-references inside Go test names, backlog trackers, and runbook
# citations, not documentation handed to an external reader. `schemas/**`'s own
# `description` fields are a different kind of artifact: they are embedded and
# read by a consumer of the CONTRACT, not a contributor to this repo. So this
# check is scoped to schemas/**/*.json, per that measurement — a check whose
# universe was guessed is exactly the class this epic exists to close. Widening
# it further is a future phase's decision, made with its own measurement, never
# by this one's silence.
#
# Derived from STRIP_PATHS (read once, at the top of this file) — the SAME read
# check 4 and PRIVATE_ONLY_FILES already use. No literal `docs/` here: a
# directory strip becomes a prefix match, a file strip becomes an exact-name
# match, both built FROM the list, never hand-typed beside it.
#
# The three citations inside schemas/feedback/v1/* are exempt, not silently —
# both files are byte-frozen in schemas/published-v1.sha256 (the P0 ratchet),
# so a rewrite here would break the pin. That debt is recorded in
# docs/backlog.md, dated, naming feedback/v2 as the release that lifts it; this
# check notes it rather than either failing on unfixable debt or hiding it.
strip_name_pattern=""
if [ -n "$STRIP_PATHS" ]; then
  while IFS= read -r entry; do
    [ -n "$entry" ] || continue
    esc="$(printf '%s' "$entry" | sed -e 's/[.[\*^$()+?{}|]/\\&/g')"
    case "$entry" in
      # directory strip: a prefix match, anchored at a path boundary. Unanchored,
      # `config/` matched inside `internal/config/x.go`, a path nobody strips.
      */) part="(^|[^A-Za-z0-9._/-])${esc}[A-Za-z0-9._/-]*" ;;
      *)  part="${esc}" ;;                    # file strip: exact-name match
    esac
    strip_name_pattern="${strip_name_pattern:+$strip_name_pattern|}$part"
  done <<< "$STRIP_PATHS"
fi
if [ -n "$strip_name_pattern" ]; then
  frozen_schema_paths=()
  if [ -f schemas/published-v1.sha256 ]; then
    while IFS= read -r p; do
      [ -n "$p" ] || continue
      frozen_schema_paths+=("$p")
    done < <(awk '{print $2}' schemas/published-v1.sha256)
  fi
  while IFS= read -r schema_file; do
    [ -f "$schema_file" ] || continue
    while IFS=: read -r lineno named; do
      [ -n "$lineno" ] || continue
      # The boundary anchor above puts the one character before the path into
      # the match unless the path starts the line. Every entry starts with a
      # path character, so a first character outside that class is the boundary.
      case "${named:0:1}" in [A-Za-z0-9._/-]) ;; *) named="${named#?}" ;; esac
      if in_list "$schema_file" "${frozen_schema_paths[@]:-}"; then
        note "frozen citation (schemas/published-v1.sha256 pins this file's bytes; tracked as debt in docs/backlog.md): $schema_file:$lineno names $named"
      else
        flag "$schema_file:$lineno names $named, a path the publisher strips — it 404s for every reader of the published schema  → rewrite the description to say what the field MEANS, not where its rule came from"
      fi
    done < <(grep -noE "$strip_name_pattern" "$schema_file" 2>/dev/null || true)
  done < <(git ls-files -- 'schemas/*.json')
fi

if [ "$fail" -ne 0 ]; then
  printf '\nclassify-guard: \033[31mFAIL\033[0m — public/private boundary violated (fixes above).\n' >&2
  exit 1
fi
printf 'classify-guard: \033[32mOK\033[0m — every path classified, no private path tracked (docs/ pending-untrack deferred to P6).\n'
