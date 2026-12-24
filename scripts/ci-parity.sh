#!/usr/bin/env bash
# ci-parity — run what CI runs, locally, and refuse when the two lists drift.
#
# lane-inputs: ALWAYS
# lane-reason: it reads every .github/workflows/*.yml and compares them against
#   its own execution list; any workflow edit can change its verdict, and it
#   claims no path of its own.
# lane-claims:
#   docs/runbooks/release-public.md
#   scripts/lib/gate-lib.sh
# lane-reads-opaque: the dogfood EXECUTES step and tooth T1 both `cat "$report"`,
#   a file this script CREATES with mktemp and deletes — it is the validator's
#   own JSON output, never a repository input, so no repo path can flip a
#   verdict through it. Declared rather than silenced: the classifier is right
#   that it cannot resolve the path, and an unresolved read that nobody explains
#   is how a gate ends up judging something it never named.
#
# WHY THIS EXISTS, in one paragraph, because the cost is documented.
#
# Before 2026-08-20 no local command ran what CI ran, and the gap was not
# theoretical:
#
#   - `make harness-check` — the gates' own --teeth — is reached by NO local
#     flow. `make ceiling-check`'s own comment says it does not reach the teeth;
#     `make lane-list` selects harness-check only when a gate script changes; the
#     release runbook's step 5 is `make ceiling-check`. So the card-content tooth went
#     FALSE GREEN on 2026-08-13 and nobody saw it for a week.
#   - `gitleaks` has no local runner at all — its only executor is a workflow.
#     A fabricated credential fixture added on 2026-08-18 was invisible locally
#     until the release push became the first CI run to see it, and was then
#     chased as a possible leak.
#   - CI runs `make lane-strict-run`; the convention tells humans to run
#     `make lane-run`. Different target, different refusal.
#
# The point is NOT that CI is authoritative. It is that neither surface knew
# what the other skipped, so "green" meant different things in each and nobody
# could say which.
#
# TWO LIMITS THIS CANNOT SEE, both worth knowing before trusting a green:
#
#   - It compares COMMANDS, not conditions. A job gated on `if:` that evaluates
#     false on every run still contributes its `run:` lines, so the audit reports
#     them covered while CI executes them never. `ci.yml`'s `web` job is exactly
#     that today: added 2026-08-14, `skipped` in 100% of runs since, so
#     `dashboard-drift-check` and `npm run check:unit` have never once
#     executed in CI. The audit said "covered" throughout.
#   - It runs on darwin with BSD userland; every non-notifier CI job runs on
#     Linux with GNU userland. Same command, different verdict — three live
#     defects on 2026-08-20 alone. `make ci-parity-check-docker` is the half that
#     closes it, and the release runbook names both.
#
# THE LIST IS DERIVED, NOT DUPLICATED. `--audit` extracts every `run:` command
# from every workflow and refuses when one is neither executed here nor
# explicitly excused below. A hand-copied list would drift exactly the way the
# two secret scanners drifted.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

# A COMPOSITION IS NEVER AN ITERATING HUMAN (release-cost-2026-08 P2).
# verify.sh refuses to re-run a mode over a byte-identical tree that already
# passed — the right answer for somebody typing `make ceiling-check` twice, and the
# wrong one for a ship gate, which runs `make ceiling-check` inside a container whose
# work volume PERSISTS BETWEEN RUNS. Two ship gates over the same clean tree
# would otherwise meet the guard in there and report the ceiling as exit 1.
# Exported once, at the entry to every ci-parity path, rather than sprinkled
# at the call sites that happen to be remembered.
export VERIFY_AGAIN=1

# THE RUNNER HAS NO HUB REF, AND THIS MACHINE DOES — which made every local
# verdict from check-feedback-corpus a statement about a DIFFERENT corpus than
# the one CI judges. Its resolve_corpus_root prefers a fetched
# `refs/remotes/public/feedback-hub` over the working tree; a runner has only
# the tree. So the same commit, the same script and the same container asked
# two different questions, and a green ship gate coexisted with a red CI run on
# the SAME SHA (2026-08-28, v0.25.6, 59f15a9b: digest.md's last mention of
# fb-20260818-76f29d read "accepted" while the tree's own record read
# "shipped" — invisible here, refused there).
#
# Container parity was never the gap. `ci-parity-check-docker` mounts this repo's
# .git, hub ref included, so the container inherited the same blind spot: it
# gives GNU-userland parity, not MACHINE-STATE parity. Naming that distinction
# is the point — every gate whose source of truth can be a fetched ref rather
# than a tracked path has this shape, and this is the one that had it.
#
# Forced to the tree for the whole composed run, because that is what the
# runner has. Local `make ceiling-check` keeps the hub-first behaviour deliberately:
# reading the published corpus is a real, different question, and the answer
# to it is a publish-pending WARNING rather than a refusal.
# NOT exported globally, and the first attempt was: `make harness-check` runs
# every gate's --teeth against SYNTHETIC fixture trees, and this variable is the
# FIRST thing resolve_corpus_root honours, so a global export pointed the teeth
# at the real repository and 30 of them failed at once. Set on the one step that
# needs it — the `make ceiling-check` below, which is the step a runner's `check` job
# actually is.

# gate_unmeasured, and the exit code that separates "I measured it and it is
# wrong" (1) from "I could not measure it" (3). A composed SHIP gate is the
# worst possible place to blur those two: "Docker is down" and "the tree is
# broken" are opposite instructions to the operator, and only one of them is a
# statement about shippability. Sourced, never executed (the lib guards its own
# --teeth on BASH_SOURCE), and tracked + unstripped, so the projection's
# `make ceiling-check` reaches it the same way every other gate's does.
# shellcheck source=lib/gate-lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/gate-lib.sh"
# shellcheck source=lib/projection-tree.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/projection-tree.sh"

# EXCUSED — each with the reason it cannot or should not run locally. An entry
# here is a decision, not a hiding place: it prints on every audit.
excused_reason() { # $1 = command
  case "$1" in
    *"go install"*|*"go mod download"*|*"npm ci"*|*"playwright install"* \
    | *"check-deadcode-ceiling.sh --prime"*)
      # --prime is `go install` wearing the gate's own name: it exists so the
      # version has ONE home instead of being restated in a workflow. It
      # fetches the oracle and asserts nothing, and the thing it provisions is
      # judged by the deadcode-ceiling-check phase this suite already runs. Excused
      # from the audit, not from provisioning: the container's entrypoint runs
      # both `go mod download` and --prime, as ci.yml does.
      echo "provisioning, not a check" ;;
    echo\ *)
      echo "a workflow's own explanatory echo, not a check" ;;
    # govulncheck.yml runs `make vuln-scan`; the ship gate does not, because
    # `make release-preflight-check` (runbook step 6) runs it later on the same HEAD
    # and gates the tag, so a member here asked the same question twice
    # (release-speed P7 T4 / R-2 Q2). Excused from the audit, not from the gate.
    "make vuln-scan")
      echo "run by \`make release-preflight-check\` (runbook step 6), which gates the tag" ;;
    *"a2a feedback validate --ci"*)
      echo "runs inside a space's own CI against a submitted file, not this repo" ;;
    *"npm run build"*)
      echo "covered by 'npm run check', which invokes it as prebuild+build" ;;
    # dashboard-rare-truth.yml runs this one file; the suite's 'npm run check:a11y'
    # member is a bare `playwright test` over web/tests, this file included
    # (release-speed P10). Exact text, so no other playwright invocation wears it.
    "npx playwright test tests/dashboard-visual-contract.spec.mjs")
      echo "covered by 'npm run check:a11y', which runs every spec under web/tests, this one included" ;;
    # NARROWED 2026-08-23. This arm used to read
    #   *"gitleaks version"*|*"install -m 0755 gitleaks"*|*"curl"*|*"tar "*|*"sha256sum"*
    # and the three bare globs at the end excused ANY command containing
    # `curl`, `tar ` or `sha256sum` — under a reason naming gitleaks. The
    # golangci-lint install in ci.yml, which NO local step runs, was reported
    # as "installs the pinned gitleaks binary". This audit is the declared
    # SSOT for what CI runs, and it was answering with a claim it had not
    # checked — the epic's own defect class, inside the gate the epic built.
    #
    # Every glob below now names gitleaks or the variable its own step
    # defines, so a command from another step cannot wear this excuse.
    *"gitleaks version"* \
    | *"install -m 0755 gitleaks"* \
    | *'archive="gitleaks_'* \
    | *"releases/download/v\${GITLEAKS_VERSION}"* \
    | *'echo "${GITLEAKS_SHA256}'* \
    | *'tar -xzf "$archive" gitleaks'*)
      echo "installs the pinned gitleaks binary; the scans themselves are executed below" ;;

    # --- P1 close, 2026-08-21: the lead's triage of the remaining 73. ------

    # Group 3 — release.yml, tag-triggered release machinery (~20). Runs only
    # on a version tag, against a real GitHub release — goreleaser build,
    # cosign signing and asset upload need a tag and credentials that do not
    # exist locally. What proves this path is the release runbook's own
    # post-tag verification, not a local re-run.
    *": > dist/SHA256SUMS"* \
    | *'sha256sum "$asset" | sed'* \
    | *"cosign sign-blob"* \
    | *'cp "releasenotes/'* \
    | *"find dist -maxdepth 1 -type f"* \
    | *'gh release download "$GITHUB_REF_NAME"'* \
    | *"gh release upload "* \
    | *'gh release view "$GITHUB_REF_NAME"'* \
    | *'go run ./scripts/releasebody'* \
    | *'if [ ! -f "$notes" ]; then'* \
    | *'mkdir -p dist'* \
    | *'name="$(basename "$asset")"'* \
    | *"npm run package:vsix"* \
    | *'npm version "${GITHUB_REF_NAME#v}"'* \
    | *"scripts/build-release-cohort.sh dist"* \
    | *"scripts/build-mcpb.sh dist"* \
    | *'SHA256SUMS|*.cosign.bundle) continue ;;'* \
    | *'while IFS= read -r asset; do'*)
      echo "runs only on a version tag, against a real GitHub release — goreleaser build, cosign signing and asset upload need a tag and credentials that do not exist locally. What proves this path is the release runbook's own post-tag verification, not a local re-run." ;;

    # Group 3b — publish-mcp.yml, the MCP Registry listing. DELIBERATELY NOT
    # ARMED: `workflow_dispatch` only, no tag trigger, so it does not run even
    # in CI unless a person starts it (docs/runbooks/release-public.md step 17a says
    # why — a listing widens who runs a write-capable MCP surface against their
    # own credential, and that is an operator decision).
    #
    # It needs three things no local run has: a PUBLISHED tag whose release
    # already carries SHA256SUMS, the network, and a registry OIDC identity.
    # What DOES get proven locally is the only part that can be wrong without
    # anyone noticing — `scripts/rewrite-server-json.sh` is a plain script,
    # runnable against a fixture checksum set, and it refuses rather than
    # emitting a half-substituted document. `check-plugin-manifests.sh` also
    # asserts, independently of this audit, that the substitution step precedes
    # the publish call.
    *"mcp-publisher"* \
    | *"mcp_publisher"* \
    | *"rewrite-server-json.sh"* \
    | *"check-mcp-publish-preconditions.sh"* \
    | *"registry.modelcontextprotocol.io"* \
    | *'tag=$tag'* \
    | *'echo "skip=true"'* \
    | *'echo "skip=false"'* \
    | *'exit "$rc"'* \
    | *'EVENT_NAME" = "workflow_dispatch"'* \
    | *'gh release download "$TAG"'* \
    | *"registry/releases/latest/download/mcp-publisher"*)
      echo "publish-mcp.yml follows a SUCCESSFUL Release run (workflow_run) or a hand dispatch, and needs a published tag, the network and a registry OIDC identity — none of which a local run has; its falsifiable parts are SCRIPTS rather than inline shell — scripts/rewrite-server-json.sh against a fixture checksum set, and scripts/check-mcp-publish-preconditions.sh's own --teeth (wired into harness-check) against both shapes that actually failed: a tag typed without its leading v, and a release carrying no .mcpb — while its step ORDER is asserted by check-plugin-manifests.sh and by that script's own test" ;;

    # Group 4 — feedback-intake.yml, hub intake (~22). Runs on
    # pull_request_target against a feedback file submitted by an incoming
    # PR; there is no such event locally. The validator it drives is
    # exercised by its own Go tiers.
    *'arm-feedback: invalid kind output'* \
    | *"verdict-diff /tmp/record-base.yaml"* \
    | *"chmod +x ./a2a"* \
    | *"grep -cE '^kind:"* \
    | *'elif [ "$ARM_RESULT" != "skipped" ]; then'* \
    | *'gh api "repos/${REPO}/contents/'* \
    | *'gh api "repos/${REPO}/pulls/${PR_NUMBER}/files"'* \
    | *"enablePullRequestAutoMerge"* \
    | *'gh label create "feedback'* \
    | *'gh pr edit "${PR_NUMBER}"'* \
    | *'gh release download "v${A2A_INTAKE_VERSION}"'* \
    | *'if [ "$ARM_RESULT" != "success" ]; then'* \
    | *'if [ "$count" -ne 1 ]; then'* \
    | *'if [ "$IS_FEEDBACK" = "true" ]; then'* \
    | *'if [ "$POLICY_RESULT" != "success" ]; then'* \
    | *'kind=$(grep -E'* \
    | *'mkdir -p "$(dirname "$FILE_PATH")"'* \
    | *'node_id=$(gh api "repos/${REPO}/pulls/${PR_NUMBER}"'* \
    | *'test -s "$RUNNER_TEMP/policy.sh"'*)
      echo "runs on pull_request_target against a feedback file submitted by an incoming PR; there is no such event locally. The validator it drives is exercised by its own Go tiers." ;;

    # Group 5 — macos-notifier. THE GAP IS CLOSED, AND ONLY ONE LINE OF IT IS
    # STILL EXCUSED (release-loop-2026-08 P4, 2026-08-21).
    #
    # This entry used to excuse all three of the macos-15 commands with
    # "NOTHING local or containerised covers these two jobs". That was true of
    # the CONTAINER and false of the HOST: `ci.yml`'s check job is
    # `runs-on: ubuntu-latest`, so a darwin host run is parity with nothing in
    # CI *except* these two jobs — and this machine has the toolchain
    # (`/usr/bin/swift`, Apple Swift 6.2.4). The excuse was covering for the
    # fact that nobody had pointed the host at the one thing only the host can
    # judge. They are now EXECUTES members: see macos_delta() below, which runs
    # them and reports gate_unmeasured — never a silent skip — when the
    # toolchain or the platform is absent.
    #
    # What remains excused is release.yml's variant of the SAME script, which
    # differs from the ci.yml invocation only in where VERSION comes from.
    *'VERSION="${VERSION#v}" integrations/macos-notifier/scripts/package-release.sh'*)
      echo "the same script the ci.yml macos-15 step runs below, in the same SIGNING_MODE=adhoc mode; the only difference is VERSION, which release.yml derives from the tag being cut and which does not exist locally" ;;

    # `make lane-strict-run` — LEFT the composition, 2026-08-21, and this is
    # the coverage argument that lets it. It is a "covered by" excuse of the
    # same shape as the `npm run build` one above, and it is derived, not
    # asserted:
    #
    #   * `scripts/verify.sh`'s MODE=full ordered set is run_repo_gates plus
    #     gofmt, vet, golangci-lint, go-test, coverage-policy and logic-e2e.
    #     `run_derived_phase` can emit exactly those names plus four others:
    #     harness-teeth, web-quality-check, web-dist-check and projection, and `go-test-scoped:<pkg>`
    #     — which is `go test <pkg>`, a strict subset of go-test's `./...`.
    #   * Three of the others are EXECUTES members in their own right:
    #     `make harness-check` (harness-teeth), `npm run check` (web-dist-check, and the
    #     first half of web-quality-check), `npm run check:a11y` (web-quality-check's
    #     Playwright half, every spec, in the container) and
    #     `npm run check:quality:host` (its Lighthouse half, on the host;
    #     release-speed P10). The fourth, projection, is a member
    #     of this suite again (R-1 / D-041, release-speed P6): `make projection-check`
    #     runs the template rehearsal and then CI's own `check` inside a public
    #     projection, so the one local judge covers it.
    #   * What the lane adds beyond the phases is the DERIVATION REFUSAL — a
    #     changed path no gate claims. `make lane-list` is exactly that, derive-only,
    #     and it is an EXECUTES member below.
    #
    # So every phase this command can run is run by the suite around it, and
    # running it again re-pays them. Measured on this repo's own telemetry
    # (.a2a/cache/verify/telemetry.jsonl, 2026-08-21): mode=full sums to 845 s
    # of medians, of which logic-e2e alone is 542 s; `make lane-list` on a single Go
    # file selects 26 phases including `projection` and `logic-e2e`. That
    # duplicate was being paid ONCE PER USERLAND.
    #
    # THE ONE THING THIS EXCUSE DOES NOT COVER, said out loud: CI runs this
    # target over a PULL REQUEST's changed set, and the local invocation could
    # only ever run it over `git diff HEAD~1`, a different set entirely. The
    # audit could never have proved the derivation right for CI's input; what
    # it can prove is that no phase goes unrun, which is what the list above
    # does.
    "make lane-strict-run")
      echo "every phase it can derive is run by the suite around it — MODE=full covers all of them except harness-teeth, web-quality-check and web-dist-check, each an EXECUTES member of its own ('make harness-check', 'npm run check', and for web-quality-check 'npm run check:a11y' plus 'npm run check:quality:host'), and projection-check, an EXECUTES member of its own ('make projection-check', R-1 / D-041), and the derivation refusal it adds is 'make lane-list', also below. Re-running it re-paid a whole ceiling per userland." ;;

    # Group 7 — shell scaffolding (set/exit lines with no check of their own).
    "set -e" | "set +e" | "set -euo pipefail" | "set -o pipefail" \
    | "exit 1" | "exit 2" | 'exit "$status"')
      echo "shell scaffolding, not a check" ;;

    # ci.yml's own ripgrep provisioning for `make ceiling-check` (job `check`) and
    # `make lane-strict-run` (job `lane`) — same rationale as the `go
    # install`/`npm ci` case above: a dev machine already has (or lacks, same
    # as the runner would) ripgrep; `make ceiling-check`/`make lane-strict-run` below
    # are the actual checks. NOT one of the lead's seven named groups —
    # ADDED here because the audit cannot reach 0 uncovered without it and
    # the rationale is identical to the existing provisioning case just
    # above (flagged as a deviation in this wave's report).
    *"apt-get install -y -qq ripgrep"* | *"rg --version"*)
      echo "provisioning, not a check" ;;

    # golangci-lint's own installer. Surfaced UNCOVERED on 2026-08-23 the
    # moment the gitleaks arm above stopped excusing every command containing
    # `curl` — until then this call, which NO local step runs, was reported as
    # "installs the pinned gitleaks binary". It is provisioning: `make
    # golangci-lint` runs the linter itself and IS executed below.
    #
    # Recorded rather than smoothed over: unlike the gitleaks install beside
    # it, this one is `curl | sh` with NO checksum and NO signature — it is
    # pinned by version in the URL and nothing verifies what arrives.
    # docs/backlog.md carries that as its own row; this excuse covers the
    # command not being locally re-run, and claims nothing about its integrity.
    # The download RETRY LOOPS' own control flow — gitleaks.yml's install and
    # the two reusable workflows' `Install a2a`. One arm because the three are
    # deliberately the same shape, and the reason is true of all three: a loop
    # that exists so a transient CDN read does not red a job has nothing for a
    # local step to reproduce. Locally the tools are provisioned by the
    # developer's own environment, and the SCANS and VALIDATIONS those loops
    # feed are what the composed gate executes.
    #
    # Narrow on purpose: these globs name the loop's own variables (`$rc`,
    # `$attempt`, `$archive`, `$RUNNER_TEMP/$asset`), not `curl`. The arm this
    # sits beside used to end in a bare *"curl"* and excused a golangci-lint
    # install under a gitleaks reason for it.
    *'curl -fsSL -o "$archive" "$url"'* \
    | *'curl -fsSL -o "$RUNNER_TEMP/$asset" "$base/$asset"'* \
    | *'if [ "$rc" -eq 0 ]; then'* \
    | *'if [ "$rc" -eq 22 ]; then'* \
    | *'[ "$attempt" -lt 3 ] || break'*)
      echo "a download retry loop's own control flow; the scan or validation it feeds is executed below" ;;

    *"golangci-lint/v2.12.2/install.sh"*)
      echo "provisioning, not a check (installs the linter; \`make golangci-lint\` runs it below)" ;;

    # The release tags live on the PUBLISHED repository; this private source
    # remote carries exactly one, v0.1.0, because releases are tagged at
    # FILTERED commits absent from this history. `check-release-record` needs
    # them and is offline-by-design, so CI fetches them into its EPHEMERAL
    # checkout. Provisioning of a fact, not a check — and it has no local
    # counterpart because a developer checkout already has every tag, imported
    # by the publisher on promotion. That asymmetry is exactly why this was
    # green on every laptop and red only on CI.
    *"git fetch --tags"* | *"tags now visible:"*)
      echo "provisioning (the published release tags a source clone never receives), not a check" ;;

    # Group 2 close (dogfood, the rest) — a2a-validate-reusable.yml commands
    # that are real on the SPACE-PATH (a2a-ref != "") or v3-pr-mode branches,
    # neither of which a2a-validate-dogfood.yml's call
    # (a2a-ref: "", mode: v3-full-repo) ever reaches. The dogfood EXECUTES
    # step above reproduces the branch that DOES run; these are dead code on
    # that path, not covered by faking their execution.
    "break" \
    | *"cosign verify-blob"* \
    | *'if [ -n "${A2A_AUTHOR:-}" ]; then'* \
    | *'if [ -z "$A2A_BASE" ]; then'* \
    | *'if [ "$downloaded" -ne 1 ]; then'* \
    | *'install -m 0755 "$RUNNER_TEMP/$asset" "$bin/a2a"'* \
    | *'sleep $((attempt * 5))'* \
    | *'if curl -fsSL -o "$RUNNER_TEMP/$asset"'*)
      echo "only reachable when a2a-ref is set (the space release-asset path) or mode=v3-pr; a2a-validate-dogfood.yml always calls with a2a-ref=\"\" and mode=v3-full-repo, so this branch is dead code on the path the dogfood EXECUTES step reproduces" ;;
    *'jq -r '*'while IFS=$'"'"'\t'"'"' read -r code path severity artifact_id message; do'*)
      echo "GitHub-annotation projection of the report for the PR UI; the report's own violations and the validator's exit status — what this check actually tests — are already checked by the dogfood EXECUTES step above, and there is no GitHub annotation API to write to locally" ;;

    # classify-guard.yml's PUBLIC-only private-path backstop. The lead's first
    # draft of this excuse said `make classify-check` covers it; the implementing
    # agent refused to write that, and was right on two independent grounds —
    # recorded here because the wrong version is the plausible one.
    #
    # (1) The step is gated `if: github.repository == 'ydnikolaev/a2ahub'`. This
    #     checkout is the PRIVATE source; the step never runs here at all, and
    #     `workflow-lint` actively asserts that gating exists.
    # (2) scripts/classify-guard.sh reaches the same eight patterns but calls
    #     `note` — non-fatal — because in the private dev repo those paths are
    #     SUPPOSED to be tracked. The backstop calls `exit 1` because in the
    #     published projection they must be ABSENT. Opposite repositories,
    #     opposite required outcomes: the local gate checks the CONVERSE
    #     invariant, not this one.
    *"git ls-files | grep -E "*|*'if [ -n "$priv" ]'*)
      echo "runs only against the published projection (if: github.repository == 'ydnikolaev/a2ahub'), which this checkout is not; scripts/classify-guard.sh TOLERATES these same paths here by design, so it checks the converse invariant rather than this one" ;;

    *) return 1 ;;
  esac
}

# EXECUTED — the local equivalent of each CI command, in CI's own order.
#
# Every step is TIMED and the elapsed seconds are printed on its own result
# line. Not decoration: AC2 asks for a wall-clock comparison between the
# composed gate and a full parity run, and job-timeouts.tsv's measured-median
# discipline says report what a phase cost rather than what it was expected to.
# A step whose cost nobody records is a step nobody can argue about removing —
# which is how three ceiling runs accumulated in one runbook.
# EVERY MEMBER LEAVES A SECONDS ROW (release-speed P7 T1). One row per run_step
# goes to the stage sink of the side it runs on — the same stages.jsonl
# scripts/verify.sh's stages_sink names, bound out of the container with the rest
# of its verify root — as gate "step:<label>", mode "release-check". It is NEVER
# telemetry.jsonl: telemetry_report counts every "gate" row there as a verify.sh
# phase, and a step is not one (it would turn the receipt's verify_phases into a
# lie again). Overridable ONLY so --teeth can read a constructed sink.
VERIFY_STAGES="${A2A_VERIFY_STAGES:-$ROOT/.a2a/cache/verify/stages.jsonl}"

# _json_string <text> — the text as the inside of a JSON string. Labels carry
# spaces, quotes and backslashes (the dogfood member's label has quotes).
_json_string() { local s="$1"; s="${s//\\/\\\\}"; s="${s//\"/\\\"}"; printf '%s' "$s"; }

# _claim_stage_sink <dir> — a step row is the FIRST thing to touch the verify root
# on a fresh checkout. Writing it there with no ownership marker made verify.sh
# refuse the directory as foreign; a checkout that had ever run verify.sh hid that.
# So the row claims the root the way verify.sh would. A non-empty root with no marker really is foreign: no
# row lands in it, and verify.sh reports it. A sink elsewhere (--teeth) owns itself.
_claim_stage_sink() {
  local dir="$1" existing
  [ "$dir" = "$ROOT/.a2a/cache/verify" ] || return 0
  [ ! -f "$dir/.a2ahub-verify-cache-v1" ] || return 0
  mkdir -p "$dir" || return 1
  existing="$(find "$dir" -mindepth 1 -maxdepth 1 -print -quit)"
  [ -z "$existing" ] || return 1
  verify_cache_marker "$(cd "$ROOT" && pwd -P)" >"$dir/.a2ahub-verify-cache-v1"
}

# _step_row <label> <verdict> <seconds> — best effort by design: a row that
# cannot be written must not turn a passing member red, and the telemetry the
# receipt counts is untouched either way.
_step_row() {
  local tree
  tree="$(git -C "$ROOT" rev-parse 'HEAD^{tree}' 2>/dev/null || true)"
  { _claim_stage_sink "$(dirname "$VERIFY_STAGES")" \
    && mkdir -p "$(dirname "$VERIFY_STAGES")" \
    && printf '{"gate":"step:%s","verdict":"%s","duration_ms":%s,"mode":"release-check","at":"%s","tree":"%s"}\n' \
      "$(_json_string "$1")" "$2" "$(($3 * 1000))" "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" "$tree" >>"$VERIFY_STAGES"; } \
    || true # reason: the row is evidence, never a verdict
}

run_step() { # $1 = label, $2... = command
  local label="$1"; shift
  local start end rc=0
  start="$(date +%s)"
  printf '\n=== ci-parity: %s ===\n' "$label"
  "$@" || rc=$?
  end="$(date +%s)"
  if [ "$rc" -eq 0 ]; then
    _step_row "$label" pass "$((end - start))"
    printf 'ci-parity: %s OK (%ss)\n' "$label" "$((end - start))"
    return 0
  fi
  _step_row "$label" fail "$((end - start))"
  printf 'ci-parity: %s FAILED (%ss)\n' "$label" "$((end - start))" >&2
  return "$rc"
}

# extract_commands reads every `run:` value out of the given workflow YAML
# files — a plain single-line `run: cmd` AND a literal block's (`run: |`)
# BODY, line by line — and prints one command per output line, unsorted and
# unfiltered by excuse. It is the SECOND fix to this class of bug in this
# function. The first is the comment two paragraphs below this one: getting
# the EXECUTES markers' leading '#' wrong once made every command look
# uncovered. This one is the mirror image — `grep -h 'run: ' | sed 's/.*run: //'`
# left a bare `|` for a literal block, the next filter dropped the pipe, and
# the block's BODY never contained the substring `run: ` at all, so it was
# never read. Measured 2026-08-21: 27 literal blocks — `release.yml` alone had
# 8, and the audit had never read one line of the workflow that cuts the
# release. Same class of bug both times: the extractor's own shape decided
# what was "coverage", not the workflow's.
#
# A folded block (`run: >`) is REFUSED LOUDLY (distinct stderr line, distinct
# exit code) rather than silently producing zero commands — a shape this
# reader does not understand must never look like "nothing to report" (T4).
# None exist in this repo today; the refusal exists so the day one is added,
# the audit says so instead of going quietly blind a third time.
#
# A line ending in a single trailing backslash inside a block is joined to the
# next content line (shell-style continuation) so a wrapped invocation is one
# command, not an arg fragment nobody could ever excuse. Comment lines
# (leading '#') and blank lines inside a block are ignored, per its own body
# — they are not commands (T5).
#
# THE UNIT IS A COMMAND, NOT A PHYSICAL LINE (P1 refinement, 2026-08-21). The
# first cut of this widening emitted every physical block line as a candidate
# "command" — `;;`, `*)`, `}`, jq-filter continuation lines, pure variable
# assignments — none of which are commands, and the audit drowned the real
# findings (macos-notifier scripts, an excused `sha256sum --check --strict`)
# in 170 lines of shell syntax. Two mechanisms now sit between a raw block
# line and an emitted candidate:
#
#   1. CONTINUATION MERGING. A command can span several physical lines three
#      ways: a trailing backslash (already handled), a trailing pipeline
#      operator (`|`, `&&`) with the rest of the pipeline on the next line, or
#      an UNCLOSED QUOTE — a `run: |` block can carry a multi-line single- or
#      double-quoted argument (a jq filter, a GraphQL query body) whose
#      interior lines contain no shell syntax of their own at all. quote_scan
#      tracks quote state (', ") across lines the same way a shell reader
#      would — respecting backslash-escaping inside "..." and NOT inside
#      '...' — so all three continuation forms collapse into ONE buffered
#      command before it is ever classified. This is what turns
#      a2a-validate-reusable.yml's 9-line `jq -r '...' "$report" | while ...`
#      pipeline (and feedback-intake.yml's multi-line `gh api graphql -f
#      query='...'`) from 9 bogus "commands" into the one real one CI runs.
#   2. CLASSIFICATION. classify_and_emit() then decides whether the merged
#      line BEGINS a command at all, dropping: pure control-flow keywords and
#      delimiters (fi/done/esac/else/then/do/{/}/(/)), a case label alone
#      (`<pattern>)` with nothing after it), a line that opens with a stray
#      operator or delimiter (a defence-in-depth net for anything the merge
#      step did not already fold in), a bare `case EXPR in` / `for VAR in
#      LIST` header with no embedded command substitution, a bare function-
#      definition header (`name() {`), a `}` that closes a group and carries
#      only a redirect, and a pure variable-assignment sequence with no
#      invocation anywhere in its value. `if`/`elif`/`while`/`until` headers
#      are KEPT whole — the header's own condition is a command (a `[ ... ]`
#      test, a `git rev-parse`, a `read`) — and so is any assignment whose
#      value contains `$(...)` or a backtick (`VERSION="${VERSION#v}"
#      some/script.sh`, `count=$(grep ... )`, `rendered="$(mktemp)"`): the
#      assignment does not change the fact that a program runs.
#
# Bias: KEEP over DROP whenever a line does not cleanly match one of the
# enumerated drop shapes above (e.g. `SHA256SUMS|*.cosign.bundle) continue
# ;;` — a case label with a real `continue` after it — is kept whole rather
# than surgically split) — a filter that quietly drops a real command is
# strictly worse than the noise it replaces.
extract_commands() { # $@ = workflow yaml file paths
  local f rc
  for f in "$@"; do
    rc=0
    awk '
      function trim(s) { gsub(/^[ \t]+|[ \t]+$/, "", s); return s }

      # quote_scan advances quote state `q` ("" | SQ | DQ) across string s,
      # the same finite-state walk a shell reader does: inside "..." a
      # backslash escapes the next char; inside '"'"'...'"'"' nothing is
      # special, not even backslash; outside quotes a backslash escapes the
      # next char and either quote character opens its own state.
      function quote_scan(s, q,    i, n, c) {
        n = length(s)
        for (i = 1; i <= n; i++) {
          c = substr(s, i, 1)
          if (q == "") {
            if (c == BS) { i++; continue }
            if (c == SQ || c == DQ) q = c
          } else if (q == SQ) {
            if (c == SQ) q = ""
          } else {
            if (c == BS) { i++; continue }
            if (c == DQ) q = ""
          }
        }
        return q
      }

      # is_pure_assign_seg: one semicolon-delimited segment, already trimmed.
      # An assignment whose value contains a command substitution (`$(...)`
      # or a backtick) still runs a program — KEEP. Otherwise pure only when
      # the value is a single quoted/array/bare token with nothing after it.
      function is_pure_assign_seg(seg,    eqpos, val, first, last) {
        if (seg !~ /^[A-Za-z_][A-Za-z0-9_]*(\[[^]]*\])?\+?=/) return 0
        eqpos = index(seg, "=")
        val = substr(seg, eqpos + 1)
        if (index(val, "$(") > 0 || index(val, "`") > 0) return 0
        if (val == "") return 1
        first = substr(val, 1, 1)
        last = substr(val, length(val), 1)
        if (first == DQ && last == DQ) return 1
        if (first == SQ && last == SQ) return 1
        if (first == "(" && last == ")") return 1
        if (val !~ /[ \t]/) return 1
        return 0
      }

      function is_pure_assignment_line(s,    n, i, seg, parts) {
        n = split(s, parts, ";")
        for (i = 1; i <= n; i++) {
          seg = trim(parts[i])
          if (seg == "") continue
          if (!is_pure_assign_seg(seg)) return 0
        }
        return 1
      }

      # classify_and_emit: the UNIT is a command, not a physical line — see
      # the header above this function for the full reasoning.
      function classify_and_emit(s,    core, c1, c2) {
        core = s
        sub(/[ \t]*;;[ \t]*$/, "", core)
        core = trim(core)
        if (core == "") return
        if (core ~ /^(if|elif|while|until)[ \t]/) { emit(s); return }
        if (core in dropkw) return
        if (core ~ /^[^ \t]+\)$/) return
        # Defence-in-depth for a continuation fragment the merge step above
        # did not fold in — but ONLY the shapes no real command can ever
        # legitimately start with. A single or double quote is deliberately
        # NOT in this set: `"$bin/a2a" "${args[@]}" >"$report"`
        # (a2a-validate-reusable.yml) is a real, ordinary command that quotes
        # its own executable path — dropping it once because the quoted-path
        # idiom shares a first character with a multi-line quoted jq-filter
        # continuation is exactly "a filter that quietly drops a real
        # command", so this list stays to pipe, close-paren, semicolon, and
        # double-ampersand — none of which any real command starts with,
        # unlike a quoted path or a subshell group.
        c1 = substr(core, 1, 1)
        c2 = substr(core, 1, 2)
        if (c1 == "|" || c1 == ")" || c1 == ";" || c2 == "&&") return
        if (core ~ /^case[ \t].*[ \t]in$/) return
        if (core ~ /^for[ \t]+[A-Za-z_][A-Za-z0-9_]*[ \t]+in([ \t]|$)/ && index(core, "$(") == 0 && index(core, "`") == 0) return
        if (core ~ /^[A-Za-z_][A-Za-z0-9_]*\(\)[ \t]*\{([ \t]*#.*)?$/) return
        if (core ~ /^\}[ \t]*(>>|>|<)[^ \t]+$/) return
        if (is_pure_assignment_line(core)) return
        emit(s)
      }

      function emit(s,    t) { t = trim(s); if (t != "") print t }

      BEGIN {
        inblock = 0; runindent = -1; buf = ""; qchar = ""
        BS = sprintf("%c", 92); SQ = sprintf("%c", 39); DQ = sprintf("%c", 34)
        dropkw["fi"]=1; dropkw["done"]=1; dropkw["esac"]=1; dropkw["else"]=1
        dropkw["then"]=1; dropkw["do"]=1; dropkw["{"]=1; dropkw["}"]=1
        dropkw["("]=1; dropkw[")"]=1
      }
      {
        line = $0
        lead = line
        sub(/^[ \t]*/, "", lead)
        indent = length(line) - length(lead)
        content = lead
        sub(/[ \t]+$/, "", content)

        if (inblock) {
          if (content == "") next
          if (indent > runindent) {
            if (buf == "" && qchar == "" && content ~ /^#/) next

            # The quote a line ENDS in decides everything below — including
            # whether a trailing backslash on THIS line is a real
            # continuation marker or still just quoted data. A quote can
            # close and a fresh backslash-continuation start on the SAME
            # line (feedback-intake.yml: a closing brace-quote-backslash
            # closes the graphql query and continues onto the next -f flag),
            # so qnew must be computed on the untouched line before any
            # backslash is stripped.
            raw = content
            qnew = quote_scan(raw, qchar)

            hasBS = 0
            frag = raw
            if (qnew == "" && raw ~ /\\$/) {
              hasBS = 1
              sub(/\\$/, "", frag)
              frag = trim(frag)
            }
            buf = (buf == "" ? frag : buf " " frag)

            if (qnew != "") { qchar = qnew; next }
            if (hasBS) { qchar = ""; next }
            if (raw ~ /\|$/ || raw ~ /&&$/) { qchar = ""; next }

            qchar = ""
            classify_and_emit(buf)
            buf = ""
            next
          }
          inblock = 0
          qchar = ""
          if (buf != "") { classify_and_emit(buf); buf = "" }
          # fall through: this line is not part of the block — re-examine it
          # as an ordinary top-level line below.
        }

        if (match(content, /^(- )?run:[ \t]*/)) {
          val = substr(content, RLENGTH + 1)
          val = trim(val)
          if (val == "|") { inblock = 1; runindent = indent; buf = ""; qchar = ""; next }
          if (val ~ /^[|>]/) {
            print FILENAME ":" FNR ": " content > "/dev/stderr"
            exit 3
          }
          if (val != "") classify_and_emit(val)
          next
        }
      }
      END { if (buf != "") classify_and_emit(buf) }
    ' "$f" || rc=$?
    if [ "$rc" -ne 0 ]; then
      if [ "$rc" -eq 3 ]; then
        printf 'ci-parity: UNSUPPORTED — folded run block (run: >) above; extraction refuses rather than silently skipping it\n' >&2
      fi
      return "$rc"
    fi
  done
}

# is_workflow_call: true (exit 0) iff $1's TOP-LEVEL `on:` block declares
# `workflow_call` as a trigger key — the mark of a REUSABLE workflow (one
# invoked only via a caller's `uses:`, never by a repo event of its own).
# Scoped to the `on:` block specifically (stops at the next top-level key) so
# a file that merely MENTIONS "workflow_call" in a comment or a `description:`
# string does not false-positive.
is_workflow_call() { # $1 = workflow yaml file path
  awk '
    /^on:[ \t]*$/ { inon=1; next }
    inon && /^[^ \t#]/ { inon=0 }
    inon && /^[ \t]+workflow_call:?[ \t]*$/ { found=1 }
    END { exit !found }
  ' "$1"
}

# is_called_locally: true iff some OTHER workflow file in the same directory
# invokes $1 (matched by basename) from a `uses:` line — the shape a LOCAL
# `uses: ./.github/workflows/<file>` caller takes. This is deliberately NOT
# folded into is_workflow_call: a workflow can declare `workflow_call` and
# still be exercised by this repo's own CI when a sibling calls it locally
# (a2a-validate-dogfood.yml calls a2a-validate-reusable.yml on every PR) — a
# filter keyed on the trigger alone would drop 21 commands CI genuinely runs,
# which is exactly the "gate reports less than it knows" failure this epic
# exists to fix. Only a reusable workflow with NO local caller is a shipped
# product this repo never runs — see the OUT OF SCOPE announcement below.
is_called_locally() { # $1 = workflow yaml file path, $2... = candidate callers
  local target base other
  target="$1"; shift
  base="$(basename "$target")"
  for other in "$@"; do
    [ "$other" = "$target" ] && continue
    if grep -qF "$base" <<<"$(grep -E '^[ \t]*uses:' "$other" 2>/dev/null)"; then
      return 0
    fi
  done
  return 1
}

# out_of_scope_workflows: prints, one per line, the workflows under $1 that
# are reusable (workflow_call) AND uncalled by any sibling in the same
# directory — i.e. shipped for OTHER repositories' CI to invoke, never run
# by this one. Derived from the corpus itself every run; see is_workflow_call
# and is_called_locally above for why both conditions are required.
out_of_scope_workflows() { # $1 = workflow dir, $2... = all workflow files
  local dir="$1"; shift
  local f
  for f in "$@"; do
    if is_workflow_call "$f" && ! is_called_locally "$f" "$@"; then
      basename "$f"
    fi
  done
}

# executes_haystack is the coverage claim: the EXECUTES block of this file,
# WITHOUT its comment lines.
#
# Stripping them is a correctness fix, not tidiness. The block is 220 lines of
# which 138 are prose explaining what each step covers and why, and the
# coverage test is a substring grep — so a command merely NAMED in a comment
# registered as "run by the composed gate". A claim that this gate is the SSOT
# for what CI runs, satisfied by a sentence ABOUT running something, is the
# same defect as an over-broad excuse glob in the opposite direction: there a
# command wore another step's reason, here a command wore a description of
# itself.
executes_haystack() {
  sed -n '/^# EXECUTES_BEGIN/,/^# EXECUTES_END/p' "$ROOT/scripts/ci-parity.sh" \
    | grep -v '^[[:space:]]*#'
}

audit() {
  local dir="${1:-.github/workflows}"
  local cmds executes missing=0
  local -a files=()
  files=("$dir"/*.yml)
  if [ ! -e "${files[0]}" ]; then
    printf 'ci-parity: EMPTY CORPUS — no workflow files matched %s/*.yml; refusing rather than reporting a clean run\n' "$dir" >&2
    return 1
  fi

  # OUT-OF-SCOPE ANNOUNCEMENT — printed on every run, including the zero
  # case, so a tooth can assert the count rather than merely a line's
  # presence (P1 final). A workflow excluded here is a decision made by the
  # corpus itself (workflow_call + no local caller), never a hand-kept list.
  local -a excluded=() inscope=()
  local x f base is_excl
  while IFS= read -r x; do
    [ -n "$x" ] && excluded+=("$x")
  done < <(out_of_scope_workflows "$dir" "${files[@]}")
  for f in "${files[@]}"; do
    base="$(basename "$f")"
    is_excl=0
    for x in "${excluded[@]+"${excluded[@]}"}"; do
      [ "$base" = "$x" ] && is_excl=1 && break
    done
    if [ "$is_excl" -eq 0 ]; then
      inscope+=("$f")
    fi
  done
  if [ "${#excluded[@]}" -gt 0 ]; then
    local excl_paths=() excl_cmd_count
    for x in "${excluded[@]}"; do excl_paths+=("$dir/$x"); done
    if ! excl_cmd_count="$(extract_commands "${excl_paths[@]}" | sort -u | wc -l | tr -d ' ')"; then
      return 1
    fi
    printf 'ci-parity: OUT OF SCOPE — %s command(s) in %d reusable workflow(s) (%s). This repository never runs them: they are shipped and executed by OTHER repositories'"'"' CI (space workflows call them by release-tag-pinned path). Their structural coverage: scripts/check-notify-workflow.sh, scripts/check-notify-secrets.sh — neither executes their run: commands'"'"' behaviour.\n' \
      "$excl_cmd_count" "${#excluded[@]}" "$(IFS=,; echo "${excluded[*]}")"
  else
    printf 'ci-parity: OUT OF SCOPE — 0 command(s) in 0 reusable workflow(s) (none). Every reusable workflow under %s is called locally by a sibling.\n' "$dir"
  fi

  # The coverage claim is the EXECUTES block itself, read from this file — not
  # a second list. The markers carry a leading '#', and getting that wrong once
  # made every command look uncovered, which is the same class of bug this
  # script exists to catch. (extract_commands' own header records the SECOND
  # instance of that class, in the extraction half instead of the markers.)
  # COMMENT LINES ARE STRIPPED, and that is a correctness fix rather than
  # tidiness. The block is 220 lines of which about half are prose explaining
  # what each step covers and why — so a command merely NAMED in a comment
  # registered as "run by the composed gate". A claim that this gate is the
  # SSOT for what CI runs, satisfied by a sentence about running it, is the
  # same defect as the excuse globs narrowed above, in the opposite direction:
  # there a command wore another step's reason, here a command wears a
  # description of itself.
  executes="$(executes_haystack)"
  if ! cmds="$(extract_commands "${inscope[@]}" | sort -u)"; then
    return 1
  fi
  while IFS= read -r c; do
    [ -n "$c" ] || continue
    # A here-string, not a pipe: under pipefail grep's first-match exit can
    # kill printf mid-write, and a covered command then reads as UNCOVERED.
    if grep -qF -- "$c" <<<"$executes"; then
      continue
    fi
    local why
    if why="$(excused_reason "$c")"; then
      printf 'ci-parity: excused — %s (%s)\n' "$c" "$why"
      continue
    fi
    printf 'ci-parity: UNCOVERED — no local step runs %s\n' "$c" >&2
    missing=$((missing + 1))
  done <<< "$cmds"
  if [ "$missing" -gt 0 ]; then
    printf '\nci-parity: %d CI command(s) run nowhere locally.\n' "$missing" >&2
    printf 'Add a step to EXECUTES below, or an entry to excused_reason() with its reason.\n' >&2
    return 1
  fi
  printf '\nci-parity: every CI command is executed locally or excused with a reason.\n'
}

# audit_composed — the workflow half plus AC3's half.
#
# AC3's half is reached by `--audit`, so `ci-parity-audit-check` runs it: that target
# is a REPO_GATES member, which means `make ceiling-check`, the derived lane AND the
# projection each execute it. A gate nothing runs is this epic's own subject —
# `make harness-check` was reached by no local flow for a week and a tooth
# stopped biting. `--audit-runbook` exists beside it for iterating on this half
# alone, never as its only executor.
#
# IT IS DELIBERATELY NOT PART OF `--suite`, i.e. it does NOT run inside the
# container. Two reasons, and the second is the load-bearing one. It reads a
# private markdown file, which is not a userland-sensitive read — the container
# buys nothing by re-parsing it, unlike the workflow extractor, whose awk
# genuinely behaves differently under mawk. And putting an awk program that has
# only ever been exercised under BSD awk at the FRONT of a twenty-minute
# container suite would mean a mawk difference reds the release gate at minute
# zero with "no step named a make target" — a message that cannot tell the
# operator whether the runbook or the parser is at fault. Three executors on the
# host are enough; a fourth in the one userland the author could not test is a
# liability, not coverage.
audit_composed() {
  audit "${1:-}" || return $?
  # A PRIVATE path: a public checkout has no docs/runbooks/release-public.md (docs/ is
  # stripped at publish), and audit_runbook reports gate_unmeasured on a missing
  # file rather than a clean pass — right for a gate, wrong for a public
  # checkout that legitimately does not carry the input. So the presence check
  # comes first, the same shape `make projection-check` and `harness-teeth-test` already
  # use for stripped inputs.
  if [ -f "$RELEASE_RUNBOOK" ]; then
    audit_runbook "$RELEASE_RUNBOOK" || return $?
  else
    printf 'ci-parity: runbook audit skipped — %s absent (public checkout; the release runbook is private and stripped at publish).\n' "$RELEASE_RUNBOOK"
  fi
}

# EXECUTES_BEGIN
# Each run_step's FIRST argument is the CI command VERBATIM — that is what the
# audit greps for, so a label and its coverage claim cannot drift apart. The
# remaining arguments are how this repo invokes the same thing locally, which
# sometimes differs (npm needs --prefix web; the strict lane needs an explicit
# file set because nothing changed against HEAD locally).

# a2a_validate_dogfood_step reproduces a2a-validate-reusable.yml's `validate`
# job on the EXACT path a2a-validate-dogfood.yml exercises on every PR
# (uses: ./.github/workflows/a2a-validate-reusable.yml, with: mode:
# v3-full-repo, space-path: space-template, a2a-ref: "" — build ./cmd/a2a from
# this checkout rather than downloading a release). The body below is that
# job's own `a2a validate --ci` run: block, kept to the lines that actually
# execute on THIS path — the v3-pr-only arg wiring (base/author), the
# release-asset download+cosign-verify branch, and the GitHub-annotation
# projection are dead code when a2a-ref="" and mode=v3-full-repo, so they are
# NOT reproduced here (that would be inventing a step that does not really run
# what CI runs) — excused_reason() excuses each of them individually, naming
# why the dogfood path never reaches it.
#
# Body is `(...)`, a SUBSHELL, not `{...}` — run_step invokes this in ci-
# parity.sh's OWN shell (`if "$@"; then`), so a bare `{...}` function whose
# body ends in `exit "$status"` (the reusable workflow's own last line, kept
# verbatim for the audit's substring match) would exit ci-parity.sh itself
# instead of just this step — silently skipping every EXECUTES entry after
# it on `--run`, and leaking this step's `cd`/`set +e`/`set -e` into the
# caller's shell either way. The subshell contains all three.
a2a_validate_dogfood_step() (
  set -euo pipefail
  A2A_MODE="v3-full-repo"
  SPACE_PATH="$ROOT/space-template"
  cd "$SPACE_PATH"
  report="$(mktemp)"
  args=(validate --ci --mode="$A2A_MODE")
  if [ "$A2A_MODE" = "v3-pr" ]; then
    :
  fi
  bin="$(mktemp -d)"
  mkdir -p "$bin"
  A2A_REF=""
  if [ -n "$A2A_REF" ]; then
    :
  else
    GOBIN="$bin" go install "$ROOT/cmd/a2a"
  fi
  set +e
  "$bin/a2a" "${args[@]}" >"$report"
  status=$?
  set -e
  cat "$report"
  if jq -e . "$report" >/dev/null 2>&1; then
    :
  fi
  exit "$status"
)

# suite_members — THE USERLAND-PORTABLE SUITE. Everything CI runs that is not
# tied to a macOS toolchain, in CI's own order. This is what the CONTAINER
# executes, and it is the composed release gate's primary phase.
#
# THREE CHANGES LANDED HERE ON 2026-08-21 (release-loop-2026-08 P4). Each
# removes a duplicate or closes a hole; none of them narrows what is judged.
#
#  1. THE STRICT LANE TARGET LEFT. Its coverage argument is written out in full
#     in excused_reason() above — every phase it can derive is run by the
#     members around it, so it was re-paying an entire ceiling, once per
#     userland. Two members below are what keep that true rather than
#     convenient. (Its name is deliberately NOT spelled in full anywhere between
#     EXECUTES_BEGIN and EXECUTES_END: this block IS the coverage claim, greps
#     are substring greps, and a command named in a comment about why it is
#     absent would silently claim the very coverage the excuse is there to
#     argue. That is the same class as the marker bug this file's extractor
#     header records, one level up.)
#  2. `make lane-list` JOINED, because it is what the lane was silently
#     contributing (the derivation refusal). `make projection-check` is a member
#     again (R-1 / D-041, release-speed P6; it left in fast-loop P4 when the
#     public candidate's CI was the judge): that gate catches the
#     `harness-teeth-test` Error 127 class, and under R-1 the local release-check
#     is the ONE judge, so it must run before the push. `make projection-check` runs
#     the template rehearsal first, fail-fast, so a separate
#     `check-projection --template-only` member would run it twice.
#  3. `npm run check` became `npm run check:quality`, its own superset
#     (`check && check:a11y && check:lighthouse`). Accessibility and Lighthouse
#     were in the ship gate BY ACCIDENT until today: no workflow runs
#     check:quality, and its only path was `make web-quality-check`, which the lane
#     selects only when the diff happens to touch web/**. Gate membership
#     depended on what was in HEAD~1. The coverage claim for CI's own
#     `npm run check` is this sentence plus the label below — the audit greps
#     this whole block, comments included, and `check:quality` runs
#     `npm run check` as its literal first step.
#
#     RELEASE-SPEED P7 SPLIT IT BY WHERE EACH HALF CAN BE MEASURED: the
#     container's `npm run check` member below is its first half, and the host
#     runs `check:quality:host`, so the host no longer re-runs the unit tests
#     and the dist assertions the container already judged. RELEASE-SPEED P10
#     MOVED THE PLAYWRIGHT HALF IN: the container's `npm run check:a11y` member
#     runs every spec under web/tests, and `check:quality:host` is now the build
#     and Lighthouse only, so no spec runs twice. It is `npm --prefix web run check:quality:host`
#     rather than `make web-quality-check`
#     on purpose: that target is presence-gated on web/node_modules and prints
#     "skip" when it is absent. A silent skip is the correct behaviour for a
#     COMMIT lane on a laptop that never installed Node, and the wrong one for
#     a ship gate — the one place a skipped suite must be a refusal.
suite_members() {
  run_step "bash scripts/ci-changes.sh"                bash scripts/ci-changes.sh
  run_step "bash scripts/ci-skill-drift.sh"            bash scripts/ci-skill-drift.sh
  run_step "bash scripts/dashboard-template-drift.sh"  bash scripts/dashboard-template-drift.sh
  run_step "make ceiling-check"                        env A2A_FEEDBACK_CORPUS_ROOT="$(git rev-parse --show-toplevel)" make ceiling-check
  run_step "make harness-check"                        make harness-check
  # A root, shallow or merge HEAD makes `git diff HEAD~1` empty, the derivation
  # then judges NOTHING, and the step greens. verify.sh already implements the
  # refusal (A2A_VERIFY_REQUIRE_NONEMPTY); the ship gate simply never asked for
  # it. The 2>/dev/null went with it — a swallowed git error is how the empty
  # set arrives unannounced.
  run_step "make lane-list"                                 env A2A_VERIFY_REQUIRE_NONEMPTY=true LANE_FILES="${LANE_FILES:-$(git diff --name-only HEAD~1 | tr '\n' ' ')}" make lane-list
  # The projection is a member again (R-1 / D-041, release-speed P6): the local
  # release-check is the one judge and promotion reads no CI verdict. `make
  # projection-check` runs the template pin/floor rehearsal first, fail-fast, then CI's
  # own `check` inside a public projection, so no separate rehearsal member.
  run_step "make projection-check"                           make projection-check
  # THE ONLY MEMBER HERE THAT CI DOES NOT RUN, and it is deliberate.
  #
  # Every other member mirrors a CI command; this one exists because CI itself
  # cannot answer the question. CI runs the suite ONCE, so a test failing one
  # run in three passes it two times in three — which is exactly how two
  # timing-sensitive tests reached the v0.25.0 tag on 2026-08-22 and were then
  # found by accident, on CI, after the tag. `ci-parity-check` and `ci-parity-check-docker`
  # could not have caught either: they prove the environment matches, correctly,
  # and no amount of environment fidelity answers "does this test always pass?".
  #
  # It costs roughly the Go tier twice over. A release is worth it; a commit is
  # not, which is why `flaky-scan` is NEVER in the derived lane.
  run_step "make flaky-scan"                           make flaky-scan
  run_step "npm run check:unit"                        npm --prefix web run check:unit
  run_step "npm run check"                             npm --prefix web run check
  # EVERY PLAYWRIGHT SPEC, ONCE, HERE (release-speed P10). `check:a11y` is a bare
  # `playwright test` over web/tests, so a new spec file is judged without anyone
  # adding a line. It used to name only the visual contract while the host ran the
  # whole directory again, so those 38 tests ran twice per release.
  #
  # CI=true, and the container already sets it (ci-parity.Dockerfile ENV CI=true);
  # `--run` reaches this member on a darwin host, which does not. playwright.config
  # keys three things on it:
  #   reuseExistingServer: !CI  — a STALE preview server on its port is reused, so
  #                               the visual contract judges an old web/dist
  #   forbidOnly:          CI   — a stray `test.only` greens the whole suite
  #   retries:             CI?1:0
  run_step "npm run check:a11y"                        env CI=true npm --prefix web run check:a11y
  run_step "gitleaks dir"                              gitleaks_dir_member
  run_step "gitleaks git"                              gitleaks_git_member
  run_step "a2a-validate-reusable.yml validate --ci (a2ahub dogfood: a2a-ref=\"\", mode=v3-full-repo)" \
    a2a_validate_dogfood_step
}

# macos_delta — THE ONLY THING A DARWIN HOST CAN PROVE THAT THE CONTAINER
# CANNOT, and until 2026-08-21 the only part of CI that NOTHING ran.
#
# The job set is DERIVED, never listed: macos_jobs() below greps `runs-on:` and
# reports every job that asks for a macOS runner. Today that resolves to exactly
# two — `macos-notifier` in ci.yml and in release.yml — and if a third appears,
# the derivation says so instead of a hand-kept list going quietly stale. That
# is this epic's whole subject, applied to itself.
#
# The commands below are ci.yml's macos-15 job verbatim, with its own `env:`
# block reproduced: VERSION=0.0.0 and SIGNING_MODE=adhoc, so nothing here needs
# a signing identity, and OUTPUT_DIR pointed at a temp dir so the run leaves
# nothing in the tree it is judging.
#
# ABSENT TOOLCHAIN IS gate_unmeasured, NOT A SKIP AND NOT A FAIL. "There is no
# Swift here" is a fact about the measurement; "the notifier does not build" is
# a fact about the product. A composed ship gate that let the first wear the
# second's clothes — in either direction — would be worse than three separate
# targets, because it would look complete.
#
# THE DEVELOPER DIRECTORY IS PART OF THAT ENV. The CI job builds under full Xcode.
# Under the Command Line Tools the compiler is never handed the swift-testing macro
# plugin, so `swift test` stops with "plugin for module 'TestingMacros' not found"
# while the same tree passes under Xcode (measured 2026-10-30, Swift 6.4, 14 tests).
# That is a fact about this host's toolchain, not the notifier, hence UNMEASURED.
notifier_developer_dir() { # $1 = where a full Xcode lives
  local active="${DEVELOPER_DIR:-$(xcode-select -p 2>/dev/null || true)}"
  case "$active" in
    "" | */CommandLineTools*)
      [ -d "$1" ] || return 1
      active="$1"
      ;;
  esac
  printf '%s\n' "$active"
}

macos_delta() {
  if [ "$(uname -s)" != "Darwin" ]; then
    gate_unmeasured "the macos-15 delta needs a darwin host; this is $(uname -s). The container half of the release gate CANNOT stand in for it — ci.yml's and release.yml's macos-15 jobs build and package a Swift companion, and no Linux image runs them. Run \`bash scripts/ci-parity.sh --macos-delta\` on a macOS machine before shipping."
    return "$GATE_EXIT_UNMEASURED"
  fi
  if ! command -v swift >/dev/null 2>&1; then
    gate_unmeasured "the macos-15 delta needs a Swift toolchain and \`swift\` is not on PATH (install Xcode or the Command Line Tools). Nothing was measured about integrations/macos-notifier; this is NOT a claim that it builds."
    return "$GATE_EXIT_UNMEASURED"
  fi

  local developer_dir
  if ! developer_dir="$(notifier_developer_dir /Applications/Xcode.app/Contents/Developer)"; then
    gate_unmeasured "the macos-15 delta builds under full Xcode, as ci.yml's job does, and this host has only the Command Line Tools, which compile without the swift-testing macro plugin. Install Xcode or set DEVELOPER_DIR. The macOS companion is NOT verified by this run."
    return "$GATE_EXIT_UNMEASURED"
  fi

  local outdir rc=0
  outdir="$(mktemp -d "${TMPDIR:-/tmp}/a2a-notifier.XXXXXX")"

  # A SUBSHELL, so the three exports below do not outlive this phase. It is the
  # last phase of `execute_all` today, which is exactly the argument that makes
  # a leak invisible until somebody adds a fourth — and release_gate ALREADY
  # runs `git rev-parse`, the telemetry read and the receipt write after it,
  # with VERSION=0.0.0 exported into all of them. Same reasoning, same fix, as
  # a2a_validate_dogfood_step's own subshell body above.
  (
    # ci.yml's macos-15 job sets these three in the step's own `env:` block. The
    # values are that job's, not invented here: a different VERSION or a real
    # SIGNING_MODE would be testing something CI does not run.
    export VERSION=0.0.0 SIGNING_MODE=adhoc OUTPUT_DIR="$outdir" DEVELOPER_DIR="$developer_dir"
    # Explicit, because errexit is NOT in force here: this subshell is the left side
    # of the list below, and run_step calls a member the same way. Bash ignores
    # errexit inside such a body, even after an inner set -e, so a failed test.sh
    # followed by a passing package-release.sh used to return 0.
    member_rc=0
    run_step "swift --version"                                        swift --version || member_rc=1
    run_step "integrations/macos-notifier/scripts/test.sh"            bash integrations/macos-notifier/scripts/test.sh || member_rc=1
    run_step "integrations/macos-notifier/scripts/package-release.sh" bash integrations/macos-notifier/scripts/package-release.sh || member_rc=1
    exit "$member_rc"
  ) || rc=$?
  rm -rf "$outdir"
  return "$rc"
}

# host_only — WHAT ONLY A DEVELOPER HOST CAN MEASURE.
#
# The partition is NOT "userland sensitivity", which is undecidable and would
# have needed a hand-kept column. It is MEASURABILITY: run each thing where it
# can actually be measured, and say so where it cannot.
#
# `npm run check:quality:host` (build + Lighthouse; a11y too until
# release-speed P10 moved every Playwright spec into the container) was, as
# `check:quality`, a container member until
# 2026-08-21, when the composed gate ran it there for the first time. Every
# route came back `performance 0 [0/0/0] (min 80)` with every metric `n/a` —
# which is what an unloaded page looks like, not a bad one. The same command on
# this host: performance 96-99, accessibility 100, best-practices 100, SEO 100,
# on every route. A threshold compared against an unmeasured zero is a verdict
# nobody earned. The cause was recorded here as a missing browser stack, and that
# was wrong: it was the container's shared-memory size, fixed 2026-10-30 in
# ci-parity-docker.sh, and the image now measures Lighthouse. Lighthouse stays on
# the host because that move was not P10's to make, not because it must.
#
# The container keeps `npm run check` — unit tests, the build, and the dist
# assertions — and, since P10, `npm run check:a11y`: every Playwright spec,
# once. The host builds web/dist for itself because Lighthouse previews it, and
# the container's dist lives in its own volume.
host_only() {
  # CI=true, as in the container (ci-parity.Dockerfile ENV CI=true), so the build
  # the host's Lighthouse previews is made under the same environment as the
  # container's. Playwright's CI keys now ride on the container member
  # (suite_members); no Playwright test runs here.
  #
  # Every member runs and each status is kept: release_phase_two calls this through
  # run_step, where errexit does not apply, so a bare sequence returned only the
  # LAST member's status. A red outranks an UNMEASURED: "this failed" stays true
  # whatever could not be measured beside it.
  local quality_rc=0 delta_rc=0
  # LIGHTHOUSE TAKES THE HOST'S PINNED BROWSER. `devkit browser run` sets CHROME;
  # Playwright's own download is never installed on a developer host, and a
  # version bump leaves it absent. Without devkit the member runs as it is.
  local -a quality=(env CI=true npm --prefix web run check:quality:host)
  if command -v devkit >/dev/null 2>&1; then
    quality=(devkit browser run --timeout 1800 -- "${quality[@]}")
  fi
  run_step "npm run check:quality:host"                "${quality[@]}" || quality_rc=1
  macos_delta || delta_rc=$?
  [ "$quality_rc" -eq 0 ] || return "$quality_rc"
  return "$delta_rc"
}

# release_phase_two — phase 2 of the ship gate and what its status means. The status
# is captured with `||`. It used to be read as the first line inside an
# `if ! run_step`, where $? is the NEGATED status, always 0: phase 2 could print
# FAILED and still earn a receipt. Teeth T37 judges this function.
release_phase_two() {
  local rc=0
  run_step "release gate phase 2 — host-only: check:quality:host + the macos-15 delta" host_only || rc=$?
  if [ "$rc" -eq "$GATE_EXIT_UNMEASURED" ]; then
    printf 'ci-parity: phase 2 was UNMEASURED (see above) — the composed gate makes no claim about the macOS companion.\n' >&2
  elif [ "$rc" -ne 0 ]; then
    gate_fail "phase 2 failed: a host-only member did not pass; its FAILED line is above."
  fi
  return "$rc"
}

# The two secret scans, as functions so `--carry-suite` runs the SAME commands
# the full suite does rather than a second spelling of them (release-speed P8).
# The command text stays in this block, which is what the CI audit greps.
gitleaks_dir_member() { gitleaks dir --config .gitleaks.toml --redact --verbose .; }
gitleaks_git_member() { gitleaks git --config .gitleaks.toml --redact --verbose .; }

execute_all() {
  suite_members
  host_only
}
# EXECUTES_END

# --- the macOS partition, DERIVED ---------------------------------------
#
# macos_jobs prints one `<file>:<job>:<runs-on>` line per job whose `runs-on:`
# asks for a macOS runner. The partition between "what the container can judge"
# and "what only a darwin host can" is the ONE axis this repo can derive from
# the workflows themselves, and the spec's original proposal — partition by
# userland sensitivity — is not: that would be a hand-maintained column on the
# EXECUTES list, the exact anti-pattern §5's own checkbox forbids.
#
# Matched on the PREFIX `macos`, not the literal `macos-15`, so a bump to
# macos-16 does not silently empty this set. A `runs-on:` naming a matrix
# expression (`${{ matrix.os }}`) resolves to no runner here and is reported as
# UNRESOLVED rather than counted as ubuntu — a shape this reader does not
# understand must never look like "nothing to report", the same rule the folded
# `run: >` block follows.
macos_jobs() { # $1 = workflow dir
  local dir="${1:-.github/workflows}" f
  for f in "$dir"/*.yml; do
    [ -e "$f" ] || continue
    awk -v file="$f" '
      function trim(s) { gsub(/^[ \t]+|[ \t]+$/, "", s); return s }
      /^jobs:[ \t]*$/ { injobs = 1; next }
      injobs && /^[^ \t#]/ { injobs = 0 }
      injobs && /^  [A-Za-z_][A-Za-z0-9_-]*:[ \t]*$/ {
        job = trim($0); sub(/:$/, "", job); next
      }
      injobs && job != "" && /^[ \t]+runs-on:[ \t]*/ {
        line = $0
        sub(/^[ \t]+runs-on:[ \t]*/, "", line)
        line = trim(line)
        if (line ~ /\$\{\{/) {
          print file ":" job ":UNRESOLVED " line
        } else if (tolower(line) ~ /^\[?"?'"'"'?macos/) {
          print file ":" job ":" line
        }
      }
    ' "$f"
  done
}

# --- phase accounting: COUNT PHASES, NOT BANNERS ------------------------
#
# AC1 as drafted counts `make ceiling-check` banners in a transcript. That measures the
# wrong quantity and would have reported the old composition clean: the strict
# lane re-ran the ceiling's phases WITHOUT printing a banner, which is exactly
# how a whole duplicate ceiling hid inside a suite for weeks.
#
# scripts/verify.sh already appends one JSONL line per phase — gate, verdict,
# duration, mode — to .a2a/cache/verify/telemetry.jsonl. Counting the lines a
# run appends therefore answers "how many phases did this actually execute",
# per mode, and gives AC2's wall clock for free. Two callers bracket a run with
# telemetry_cutoff / telemetry_report.
#
# lane-reads-opaque: telemetry_report reads "$VERIFY_TELEMETRY", a path built
#   from ROOT and pointing inside .a2a/cache/, which is this repo's gitignored
#   local runtime state and never a repository input. It is scripts/verify.sh's
#   own output file; nothing in the tracked corpus can flip a verdict through
#   it.
# Overridable ONLY so --teeth can point the reader at a constructed fixture: a
# duplicate-phase refusal that can never be exercised is a refusal nobody has
# seen fail, and this one guards the composition's whole reason to exist.
VERIFY_TELEMETRY="${A2A_VERIFY_TELEMETRY:-$ROOT/.a2a/cache/verify/telemetry.jsonl}"

# telemetry_cutoff — the instant a run starts, as a compact UTC stamp
# (20261030T034907Z) that sorts as a string and carries no colon, so it can ride
# in a "<path>:<cutoff>" pair.
#
# THE WINDOW IS A TIME, NOT A LINE NUMBER. It used to be `wc -l` of the file,
# read back with `tail -n +offset`. verify.sh trims that file to TELEMETRY_LIMIT
# lines on every exit, so once a file reached the limit the offset stayed at the
# limit while the run's records pushed old ones out, and `tail` past the end
# returned nothing: zero phases, UNMEASURED, no receipt, with nothing about the
# tree having changed. Measured twice: v0.25.6 (2026-08-28), and v0.27.1
# (2026-10-30) with the container file at exactly 2000 lines. Every record
# carries its own "at", so a time window is immune to trimming by construction.
telemetry_cutoff() { date -u +%Y%m%dT%H%M%SZ; }

# _records_since <file> <cutoff> — the file's records whose "at" is at or after
# the cutoff. A cutoff of 0 sorts below every stamp and reads the whole file,
# which is what --phases 0 has always meant. A record with no "at" is counted
# only under 0: it cannot be placed in time, and a stale one counted as this
# run's would be a repeat the run never made.
_records_since() {
  awk -v cut="$2" '
    cut == "0" { print; next }
    match($0, /"at":"[^"]*"/) {
      at = substr($0, RSTART + 6, RLENGTH - 7)
      gsub(/[-:]/, "", at)
      if (at >= cut) print
    }' "$1"
}

# telemetry_report — print what the phases between $1 and now actually were,
# and REFUSE a repeat.
#
# THE INVARIANT, and it is an invariant rather than a count: within ONE composed
# run, no (gate, mode) pair may appear twice. "The ceiling ran exactly once" is
# a state that a future member could legitimately change; "no gate was paid for
# twice in the same mode" is what the composition is FOR, and it stays true
# however the member list grows. A repeat names both occurrences.
# $3 (optional) — a SECOND telemetry file and its own cutoff, as
# "<path>:<cutoff>". The container writes its phases into a bound-out file the
# host cannot otherwise see; a report that read only the host's would say zero
# after a suite that executed forty. Both are folded into one set, so the
# no-phase-ran-twice invariant holds ACROSS the boundary rather than inside
# each side of it.
telemetry_report() { # $1 = cutoff recorded before the run (telemetry_cutoff); $2 = a label
  local cutoff="$1" label="$2" new="" dupes total extra_file="${3:-}"
  extra_file="${extra_file%:*}"
  # The host file alone may be absent: a fresh checkout whose verify.sh only ever
  # ran in the container has none, and the container's file still holds every phase.
  if [ ! -f "$VERIFY_TELEMETRY" ] && [ ! -f "$extra_file" ]; then
    gate_unmeasured "$label: scripts/verify.sh wrote no telemetry at $VERIFY_TELEMETRY, so the phase count is unknown. This is NOT a claim that fewer phases ran — it is a claim that nobody counted."
    return "$GATE_EXIT_UNMEASURED"
  fi
  [ ! -f "$VERIFY_TELEMETRY" ] || new="$(_records_since "$VERIFY_TELEMETRY" "$cutoff")"
  if [ -n "${3:-}" ]; then
    local extra_path="${3%:*}" extra_cut="${3##*:}"
    if [ -f "$extra_path" ]; then
      local extra
      extra="$(_records_since "$extra_path" "$extra_cut" 2>/dev/null || true)"
      [ -n "$extra" ] && new="$(printf '%s\n%s' "$new" "$extra")"
    fi
  fi
  # A `run:<mode>` row records one whole verify.sh invocation, not a phase: it
  # paid for nothing the phase rows beside it did not, and `make lane-list` runs twice
  # by design at under a second each. Counted, those rows redden the invariant
  # below and inflate the receipt's verify_phases. They reached this report only
  # once the container began writing them (2026-10-30), as `make deliver-install` needs.
  new="$(grep -v '"gate":"run:' <<<"$new" || true)"
  total="$(printf '%s' "$new" | grep -c '"gate"' || true)"
  if [ "$total" -eq 0 ]; then
    gate_unmeasured "$label: zero phases were recorded between the start of this run and now. A suite that executed no measurable phase must not report a phase count of 0 as if that were a clean result."
    return "$GATE_EXIT_UNMEASURED"
  fi

  # THE ONE COUNT, and it is deliberately not recomputed anywhere else.
  # write_receipt used to count again from "$VERIFY_TELEMETRY" alone — the host
  # file — and so wrote `verify_phases: 0` into the receipt after a run that had
  # executed 71, because every one of those 71 was written by the container into
  # a file the host cannot see. A receipt is the artifact the publisher trusts;
  # one that announces a number nothing measured is the defect this whole gate
  # exists to remove, wearing the gate's own clothes. Measured on the ship
  # gate's sixth run, 2026-08-21 — the first green one.
  COMPOSED_PHASE_COUNT="$total"

  printf '\nci-parity: %s executed %s verify phase(s):\n' "$label" "$total"
  printf '%s\n' "$new" \
    | sed -n 's/.*"gate":"\([^"]*\)".*"mode":"\([^"]*\)".*/  \2 \1/p' \
    | sort | uniq -c | sort -rn | sed 's/^/  /'

  # mode=test is EXCLUDED, and this is a limit of the RECORD rather than an
  # exemption of convenience. `verify.sh test ./pkg/...` is per-target by
  # construction — one invocation per package — but append_telemetry writes the
  # gate name without the target, so 24 scoped runs over 24 different packages
  # are indistinguishable from one gate paid 24 times. Measured on the ship
  # gate's fifth run, 2026-08-21: exactly that, all passing, all different
  # durations.
  #
  # The exclusion is derived from the MODE, never from a list of gate names, and
  # it disappears the day telemetry records the target: at that point the pairs
  # differ on their own and no rule is needed. Every other mode stays in — the
  # composition's whole reason to exist is that `make ceiling-check` is not paid twice.
  dupes="$(printf '%s\n' "$new" \
    | grep -v '"mode":"test"' \
    | sed -n 's/.*"gate":"\([^"]*\)".*"mode":"\([^"]*\)".*/\2 \1/p' \
    | sort | uniq -d)"
  if [ -n "$dupes" ]; then
    gate_fail "$label: a phase ran TWICE inside one composed run — the composition is paying for the same evidence more than once, which is the defect this gate exists to remove. Wanted: every (mode, gate) pair exactly once. Got these repeats:"
    printf '%s\n' "$dupes" | sed 's/^/    /' >&2
    return 1
  fi
  printf 'ci-parity: %s — no phase ran twice.\n' "$label"
}

# --- AC3's teeth: the runbook may not name a command nothing runs -------
#
# AC3 says release-public.md's three ceiling steps collapse to one and that the
# convention names it. That is a DOCS criterion guarding against accretion —
# and accretion is exactly how steps 5, 5a and 5b arrived, each added by
# somebody who had read the document first. Prose cannot refuse. This can.
#
# Every `make <target>` and `bash scripts/<name>.sh` NAMED AS A STEP in the
# runbook's Phases 1-3 must either be something the composed gate executes, or
# carry a written excuse below. The unit is the STEP OPENING LINE (`5.`, `5a.`,
# `13.`), not the prose: the surrounding paragraphs legitimately mention
# `make lane-list`, `make logic-e2e` and half a dozen others while explaining WHEN
# to reach for them, and a rule that refused those would be refusing the
# document for being helpful.
#
# The `### Deferring the provider tier` subsection is deliberately outside the
# scan: its numbered list is a set of CONDITIONS, not release steps, and its
# numbering restarts at 1.
RELEASE_RUNBOOK="docs/runbooks/release-public.md"

# release_step_commands prints one command per line, as named in a step opener.
release_step_commands() { # $1 = runbook path
  awk '
    /^### / {
      inphase = ($0 ~ /^### Phase [123] /)
    }
    !inphase { next }
    /^[ \t]*[0-9]+[a-z]?\.[ \t]/ {
      line = $0
      while (match(line, /make [a-z][a-z0-9-]*/)) {
        print substr(line, RSTART, RLENGTH)
        line = substr(line, RSTART + RLENGTH)
      }
      line = $0
      while (match(line, /bash scripts\/[A-Za-z0-9_.-]+\.sh/)) {
        print substr(line, RSTART, RLENGTH)
        line = substr(line, RSTART + RLENGTH)
      }
    }
  ' "$1" | sort -u
}

# release_step_member — exit 0 and print WHY when the named command is one the
# composed release gate accounts for.
#
# MEMBERSHIP IS DERIVED FROM suite_members(), NOT RESTATED HERE, and that is
# what gives spec §6's tooth T2 ("a suite removed from the composition → RED")
# its teeth for free: delete a member from the suite and the runbook
# step that names it stops being a member on the same edit, so the audit reds
# naming it. A hand-kept membership table would instead have gone on asserting
# coverage for a member that no longer ran — the identical failure to the
# EXECUTES markers this file already carries two scars from.
#
# Only the ENTRY POINTS are enumerated below, because they are compositions of
# members rather than members themselves. Adding a row here is a decision
# visible in a diff — the property steps 5, 5a and 5b never had.
release_step_member() { # $1 = command
  # A here-string, not a pipe into `grep -q`: under `set -o pipefail` an early
  # -q exit can leave the producer with SIGPIPE and turn a MATCH into a
  # nonzero pipeline status. It happens to work at fourteen members because
  # the whole list is written before grep exits — which is a race, not a rule,
  # and the failure it would eventually produce ("this member is not a member")
  # is indistinguishable from the real refusal.
  local members
  members="$(list_members)"
  if grep -qxF -- "$1" <<<"$members"; then
    echo "an EXECUTES member of the composed suite, run in the container phase"
    return 0
  fi
  case "$1" in
    "make release-check")
      echo "the composed gate itself" ;;
    "make ci-parity-check-docker")
      echo "the composed gate's container phase — the full suite, in the userland every non-notifier CI job runs" ;;
    "make ci-parity-check")
      echo "the same suite on the host, plus the macos-15 delta; every gate it runs is a composed-gate member" ;;
    *) return 1 ;;
  esac
}

# release_step_excused — exit 0 and print WHY when a step legitimately names a
# command the composed gate does NOT run. Keyed to the command's NATURE, never
# to a step number: the runbook's steps are about to be renumbered, and an
# excuse that pinned "step 6" would expire on the rewrite that this gate exists
# to permit.
release_step_excused() { # $1 = command
  case "$1" in
    "make release-preflight-check")
      echo "judges the RELEASE COORDINATES, not the tree — needs the network to assert the version is free on the release remote and that the template's pins resolve to published tags. A tree-judging composition cannot contain it and must not imply it ran" ;;
    "make live-e2e"|"make live-e2e-evidence-check")
      echo "the provider tier: real GitHub, real credentials, hours. Declared NEVER to the lane deriver for the same reason, and gated on a published candidate that does not exist when the composed gate runs" ;;
    "make release-postflight-check"|"make space-template-ratchet")
      echo "runs AFTER the tag exists; there is no tag when the composed gate judges the tree" ;;
    *) return 1 ;;
  esac
}

audit_runbook() { # $1 = runbook path (default: the release runbook)
  local book="${1:-$RELEASE_RUNBOOK}" cmd why missing=0 seen=0
  if [ ! -f "$book" ]; then
    gate_unmeasured "the release runbook is not at $book, so no step could be read. This is NOT a clean runbook; it is an unread one."
    return "$GATE_EXIT_UNMEASURED"
  fi
  while IFS= read -r cmd; do
    [ -n "$cmd" ] || continue
    seen=$((seen + 1))
    if why="$(release_step_member "$cmd")"; then
      printf 'ci-parity: runbook step runs %s — %s\n' "$cmd" "$why"
      continue
    fi
    if why="$(release_step_excused "$cmd")"; then
      printf 'ci-parity: runbook step excused — %s (%s)\n' "$cmd" "$why"
      continue
    fi
    printf 'ci-parity: UNCOMPOSED — %s is named as a step in %s Phases 1-3, and the composed release gate runs nothing that covers it\n' "$cmd" "$book" >&2
    missing=$((missing + 1))
  done < <(release_step_commands "$book")

  if [ "$seen" -eq 0 ]; then
    gate_unmeasured "no step in $book Phases 1-3 named a \`make\` target or a \`bash scripts/*.sh\` command. Either the phase headings changed shape or the extraction is broken; a runbook with zero commands is not a runbook this gate has judged."
    return "$GATE_EXIT_UNMEASURED"
  fi
  if [ "$missing" -gt 0 ]; then
    printf '\nci-parity: %d release step(s) name a command the composed gate does not run.\n' "$missing" >&2
    printf 'Either make it a member of the composition, or add it to release_step_excused() with the reason it cannot be one.\n' >&2
    printf 'A release runbook that grows a fourth suite beside the composed one is the accretion this gate exists to refuse (spec 04 AC3).\n' >&2
    return 1
  fi
  printf '\nci-parity: every command named as a release step is run by the composed gate or excused with a reason (%d step command(s)).\n' "$seen"
}

# --- the composition ----------------------------------------------------
#
# CONTAINER-PRIMARY, and the inversion is the point. The spec's §T body proposes
# host-full / container-delta; §11's pre-implementation audit found that
# backwards on three independent grounds, all verified on the code:
#
#   * ci.yml's `check` job is `runs-on: ubuntu-latest`. A darwin host ceiling is
#     parity with NOTHING in CI except the two macOS jobs.
#   * The container SYNCS AND CLEANS, so it judges the TRACKED tree — what
#     actually publishes — where the host judges a working tree with generated,
#     gitignored files present. That difference has already shipped a live
#     defect (ci.yml's web job, first clean-runner run).
#   * release-public.md's own amendment ALREADY tells the operator to run the container
#     and treat the host runs as satisfied by it. The draft's savings table was
#     computed against a three-run baseline nobody is told to run any more.
#
# So: the container runs the full suite; the host runs only what the container
# cannot reach. Docker becomes a hard requirement for cutting a release. That is
# the correct trade, and it is stated rather than discovered — see the refusal
# text below, which names the container's own value instead of degrading to a
# host-only pass. A `--no-docker` flag is deliberately absent: a bare flag
# becomes a permanent silent downgrade, and the escape hatch this repo already
# uses for exactly this shape is a dated, written, COUNTED record that refuses
# at the third unremediated use (scripts/check-provider-tier-deferral.sh).
RECEIPT_DIR="$ROOT/.a2a/release-gate"
# Set by telemetry_report, read by write_receipt. Empty means nobody counted.
COMPOSED_PHASE_COUNT=""

# list_members — the composition's member list, READ OUT OF suite_members()
# rather than restated. A dry run that printed a second, hand-kept copy of the
# member list would be rehearsing a fiction, and this file already carries the
# scar of a coverage claim drifting from the thing it claimed (the EXECUTES
# markers, twice). Same mechanism, same reason: the source of truth is the code
# that runs.
list_members() { _list_run_steps suite_members; }

# _list_run_steps <function> — the labels of the run_step calls in that function's
# body, read from this file. list_members and carry_members are its two callers.
_list_run_steps() {
  sed -n "/^$1() {/,/^}/p" "$ROOT/scripts/ci-parity.sh" | awk '
    # The label is the FIRST double-quoted argument, and it may contain
    # backslash-escaped quotes of its own (the dogfood step carries
    # a2a-ref=\"\"). A [^"]* match would truncate there and print a member
    # name that is not the one that runs — so the quote is walked, escapes
    # respected, exactly the way the workflow extractor above walks its own.
    /^  run_step "/ {
      s = substr($0, index($0, "\"") + 1)
      out = ""
      for (i = 1; i <= length(s); i++) {
        c = substr(s, i, 1)
        if (c == "\\") { out = out substr(s, i + 1, 1); i++; continue }
        if (c == "\"") break
        out = out c
      }
      print out
    }
  '
}


# ── PHASE 0 — THE FAST STATIC PASS ───────────────────────────────────────────
#
# WHY, with the bill attached. Two of 2026-08-22's ship-gate runs were spent
# discovering facts that cost nothing to check. One tree carried
# `released: unreleased` past runbook step 1 and was refused by
# release-preflight at step 6, AFTER the composed gate had run for 24 minutes;
# another regenerated the demo-JSON golden before stamping the release date
# rather than after, and the ten-byte drift was found by the container. Neither
# fact needs a container, a network or a minute. Both cost one.
#
# THE MEMBERSHIP RULE, and it is not "every cheap gate". This pass judges THE
# CUT COMMIT — the edits runbook Phase 1 steps 1-4 make immediately before the
# ship gate, which no commit lane has ever judged against the release's own
# semantics. Everything else in the tree was judged when it landed.
#
# Members come in two tiers, and the tiers carry DIFFERENT risk. They run
# CHEAPEST FIRST — Tier B, then Tier A — for a reason stated at the call site:
# Tier B is also the "is this a cut at all?" question, so it refuses alone in
# under a second, while Tier A's four independent findings are collected
# together rather than one twenty-second round trip at a time.
#
#   TIER A — already inside the container's own `make ceiling-check`, moved earlier.
#     Zero new refusals. Skipping this pass cannot make such a member green; it
#     only means paying ~24 minutes for the identical finding. That is what
#     makes a Tier A member safe by construction, and it is the answer to
#     US-3's worry: a pass that only reorders refusals cannot teach an operator
#     to bypass it, because there is nothing on the other side of the bypass.
#
#   TIER B — moved forward from `release-preflight-check` (step 6), which is
#     network-gated as a whole while these three assertions are pure local
#     reads. These ARE new refusals at step 5, so each must be argued
#     satisfiable by step 5, and each is:
#       * the notes carry a real, quoted date  <- runbook Phase 1 step 1
#       * every a2a-ref default names the cut  <- runbook Phase 1 step 2
#       * the template floor is not ahead      <- runbook Phase 1 step 4
#     They are REUSED, not reimplemented: `release-preflight.sh` carries a
#     BASH_SOURCE guard precisely so its assertions can be borrowed, and
#     `check-release-record.sh` already borrows `_ref_default_of` the same way.
#
# WHAT THIS PASS CANNOT DO, stated because the spec asks for it in teeth
# rather than in prose. It has exactly two exits: refuse (non-zero, no
# receipt), or fall through to phase 1 unchanged. There is no path by which it
# returns success on its own, and none by which it reaches `write_receipt`.
# T23 asserts that structurally, against this function's own source, so an
# edit that moves the container above it or lets a refusal fall through reds.
#
# WHERE IT SITS, and why not first. The Docker probe stays ahead of it: an
# unreachable daemon is UNMEASURED, which gate-lib says dominates a mixed run,
# and T18 exercises `--release` over a PATH carrying neither `docker` nor `go`.
# The dirty-tree refusal stays ahead of it too, and that ordering is load
# bearing rather than incidental: after it, the working tree IS the tree the
# receipt will name, so every file this pass reads is a file the container
# will read. It is also why `release-notes-freshness-check` is a member at all —
# the "uncommitted notes file" state that gate correctly refuses cannot reach
# here, because a tree carrying one is refused two checks earlier.
#
# NOT run by `--dry-run`. A rehearsal executes nothing (T17); the plan names
# this phase and its members, and that is all a rehearsal may do.

# fast_pass_version — the version being cut, DERIVED rather than passed in.
#
# The newest authored notes file is the same source `internal/notes`'
# TestReusableRefDefaultMatchesTheNewestAuthoredVersion uses, so the two
# cannot disagree about which release is in flight. An operator-supplied
# version could; `make release-check` deliberately takes no argument.
fast_pass_version() { # $1 = repo root -> "X.Y.Z", or empty
  local f base
  for f in "$1"/releasenotes/*.yaml; do
    [ -f "$f" ] || continue
    base="${f##*/}"; base="${base%.yaml}"
    case "$base" in
      [0-9]*.[0-9]*.[0-9]*) ;;
      *) continue ;;
    esac
    case "$base" in
      *[!0-9.]*) continue ;;
    esac
    printf '%s\n' "$base"
  done | sort -V | tail -1
}

# _fp_run runs a member with the JUDGED TREE as its working directory. Several
# of the Tier A gates read relative paths (`find releasenotes`), so a fixture
# root is only judgeable if the cwd moves with it — which is exactly what the
# teeth need.
#
# THE SCRIPTS THEMSELVES ARE ALWAYS THIS CHECKOUT'S ($ROOT), never the judged
# tree's. Logic from here, data from there: a tooth pointing this at a fixture
# is then exercising the REAL gate against fabricated content, rather than a
# copy of the gate the tooth itself wrote — which would prove nothing about
# what a release run does.
_fp_run() { # $1 = root, $2... = command
  local root="$1"; shift
  ( cd "$root" || exit 1; "$@" )
}

# fast_pass_step — one member, timed, and its refusal NAMES THE RUNBOOK STEP
# that satisfies it (AC-2). "Which of eighteen steps am I mid-way through" is
# the question an operator actually has when a release gate reds.
fast_pass_step() { # $1 = label, $2 = the runbook step that satisfies it, $3... = command
  local label="$1" where="$2"; shift 2
  local start end rc=0
  start="$(date +%s)"
  "$@" || rc=$?
  end="$(date +%s)"
  if [ "$rc" -eq 0 ]; then
    printf 'ci-parity: fast pass — %s OK (%ss)\n' "$label" "$((end - start))"
    return 0
  fi
  gate_fail "release fast pass: $label — see the lines above for the finding. Satisfied by: $where. Refused in $((end - start))s, before the container started; the container would have reported the same thing about twenty-four minutes from now."
  return 1
}

FAST_PASS_PLAN='phase 0 (fast static pass, ~20s) — the cut commit itself, cheapest member first:
  the notes carry a real, quoted date, not the sentinel      (release-preflight, borrowed)
  every a2a-ref default names the version being cut          (release-preflight, borrowed)
  the space-template write floor is not ahead of it          (release-preflight, borrowed)
  the release record and the world agree                     (check-release-record)
  the notes corpus covers every later product commit         (check-release-notes-freshness)
  the demo-JSON golden matches the notes corpus it embeds    (internal/cli golden)
  a provider-tier deferral record covers the version cut     (check-provider-tier-deferral)'

fast_pass() { # $1 = repo root (default $ROOT) -> 0 pass, 1 refuse
  local root="${1:-$ROOT}" version rc=0
  version="$(fast_pass_version "$root")"
  if [ -z "$version" ]; then
    gate_fail "release fast pass: $root/releasenotes carries no semver <version>.yaml, so the version being cut cannot be named and no member below can be asked. Satisfied by: docs/runbooks/release-public.md Phase 1 step 1."
    return 1
  fi
  printf '\n=== ci-parity: fast pass — the cut commit for v%s ===\n' "$version"

  # ── TIER B FIRST, and the order is the acceptance criterion ────────────────
  #
  # Borrowed from release-preflight (step 6), which is network-gated as a whole
  # while these three assertions are pure local reads costing well under a
  # second. They are also the "is this a cut at all?" question: a tree still
  # wearing the pre-tag sentinel has not finished step 1, so asking the four
  # members below what they think of it would be judging a release candidate
  # that does not exist yet. This trio therefore REFUSES IMMEDIATELY rather
  # than collecting company — which is what makes the sentinel case, the one
  # that cost twenty-four minutes on 2026-08-22, a sub-second refusal.
  #
  # In a SUBSHELL: release-preflight sets `set -euo pipefail` and four globals
  # of its own at source time, and this script is not the place to find out
  # which of them collide. The guard at the bottom of that file is what makes
  # sourcing it safe; the subshell is what makes it local.
  if ! (
    set +e
    # PARAMETER EXPANSION, not `$(dirname ...)`: classify-guard resolves exactly
    # two literal forms and refuses anything else, because a PUBLIC file that
    # sources a path the boundary check cannot read is how a private dependency
    # ships invisibly. All four Tier A gates below and this one are ALLOW_FILES
    # — checked, not remembered; `check-release-record.sh`,
    # `check-release-notes-freshness.sh`, `check-provider-tier-deferral.sh` and
    # `release-preflight.sh` each carry their own "must stay PUBLIC" refusal in
    # classify-guard, so `make projection-check` sees the same phase 0 this tree does.
    # shellcheck source=release-preflight.sh
    . "${BASH_SOURCE[0]%/*}/release-preflight.sh"
    prc=0
    assert_notes_carry_a_date "$root" "v$version" || prc=1
    assert_ref_default_matches "$root" "v$version" || prc=1
    assert_floor_not_ahead     "$root" "v$version" || prc=1
    exit "$prc"
  ); then
    gate_fail "release fast pass: a static release-preflight assertion refused — see the lines above. Satisfied by: docs/runbooks/release-public.md Phase 1 step 1 (the released: date), step 2 (the a2a-ref defaults) and step 4 (leave the template floor and pins alone). All three are pure local reads borrowed from step 6's gate, so none of this needed the network — and meeting them at step 6 instead costs the whole composed run again."
    printf 'ci-parity: FAST PASS REFUSED — the four remaining members were NOT asked: this tree has not finished Phase 1, so there is no release candidate for them to judge. The container was never started and no receipt was written for %s.\n' \
      "$(git -C "$root" rev-parse HEAD 2>/dev/null || echo 'this tree')" >&2
    return 1
  fi
  printf 'ci-parity: fast pass — the three static release-preflight assertions OK\n'

  # ── TIER A — already inside the container; asked here first, at no new risk ─
  #
  # ALL FOUR RUN even after one refuses. They are independent findings about a
  # tree that IS a candidate, and three twenty-second round trips to collect
  # them one at a time is the same impatience this epic was cut against, one
  # order of magnitude down.
  fast_pass_step "the release record and the world agree" \
    "docs/runbooks/release-public.md Phase 1 steps 1-4 (the released: date, the a2a-ref default, the untouched template floor and pins)" \
    _fp_run "$root" bash "$ROOT/scripts/check-release-record.sh" || rc=1

  fast_pass_step "the notes corpus covers every product commit after it" \
    "docs/runbooks/release-public.md Phase 1 step 1 (author releasenotes/$version.yaml)" \
    _fp_run "$root" env ROOT="$root" bash "$ROOT/scripts/check-release-notes-freshness.sh" || rc=1

  # The 2026-08-22 loss, by name. The golden embeds the release-notes corpus,
  # so it moves TWICE per release — once when the notes file is added and
  # again when `released:` stops being provisional. Regenerating after only
  # the first leaves a drift nothing local catches, and the container found it.
  fast_pass_step "the demo-JSON golden matches the notes corpus it embeds" \
    "docs/runbooks/release-public.md Phase 1 step 1, its LAST edit (regenerate the golden AFTER stamping the date)" \
    _fp_run "$root" go test ./internal/cli/ \
      -run 'TestHtmlCommandDemoJSONMatchesIndentedCompatibilityGolden' || rc=1

  # LAST because it is the only expensive member: ~15s, almost all of it one
  # repo-wide `find` for live-e2e evidence directories. Worth its price here —
  # a release cut without a signed deferral record is refused by `make ceiling-check`
  # inside the container anyway, twenty-four minutes later.
  fast_pass_step "a provider-tier deferral record covers v$version, or live evidence does" \
    "docs/runbooks/release-public.md §\"Deferring the provider tier\", condition 1" \
    _fp_run "$root" bash "$ROOT/scripts/check-provider-tier-deferral.sh" || rc=1

  if [ "$rc" -ne 0 ]; then
    printf 'ci-parity: FAST PASS REFUSED — the container was never started and no receipt was written for %s.\n' \
      "$(git -C "$root" rev-parse HEAD 2>/dev/null || echo 'this tree')" >&2
    return 1
  fi
  printf 'ci-parity: fast pass green — nothing static stands between this tree and a release.\n'
  return 0
}

# --- PHASE 2 BESIDE PHASE 1 (release-speed P10) ---------------------------
#
# The host phase reads nothing the container produces: the container judges its
# own synced, `git clean`ed copy in a volume. So release_gate starts phase 2 in
# the background just before phase 1 and waits for it after, which takes the
# host's ~6 minutes off the wall clock. Its stdout and stderr go to a temp file
# that is printed WHOLE after phase 1 ends, so the transcript reads in phase
# order rather than interleaved.
#
# What crosses the background boundary, checked rather than assumed: the STATUS,
# through `wait`; the step rows, which run_step appends to the stage sink as
# single O_APPEND lines; nothing else. run_step, host_only and macos_delta set
# only locals. gate_fail's _GATE_ERRORS increment is lost in the subshell, and
# nothing here reads it (this file never calls gate_summary). COMPOSED_PHASE_COUNT
# is set by telemetry_report in the foreground, after the wait.
#
# Ctrl-C does not reach it on its own: a non-interactive bash starts an async
# job with SIGINT ignored, and npm, node, chromium and swift inherit that. So the
# trap TERMs the whole descendant tree, stopping each parent first so it cannot
# start its next member between its child's death and its own.
_PHASE_TWO_PID=""
_PHASE_TWO_LOG=""

_phase_two_kill_tree() { # $1 = pid
  local pid="$1" child
  kill -STOP "$pid" 2>/dev/null || return 0
  for child in $(pgrep -P "$pid" 2>/dev/null || true); do
    _phase_two_kill_tree "$child"
  done
  kill -TERM "$pid" 2>/dev/null || true
  kill -CONT "$pid" 2>/dev/null || true
}

# _phase_two_stop — the trap body: idempotent, so INT/TERM and then EXIT may both
# run it. A phase still running is killed and what it printed so far is shown.
#
# The file is read and REMOVED before anything is written: on a real Ctrl-C the
# `tee` that release_logged pipes into dies too, and a write to that dead pipe
# ends this shell (SIGPIPE, or errexit) — after which nothing would remove it.
_phase_two_stop() {
  local was_running=0 so_far=""
  if [ -n "$_PHASE_TWO_PID" ]; then
    was_running=1
    _phase_two_kill_tree "$_PHASE_TWO_PID"
    wait "$_PHASE_TWO_PID" 2>/dev/null || true
    _PHASE_TWO_PID=""
  fi
  if [ -n "$_PHASE_TWO_LOG" ]; then
    [ "$was_running" -eq 0 ] || so_far="$(cat "$_PHASE_TWO_LOG" 2>/dev/null || true)"
    rm -f "$_PHASE_TWO_LOG"
    _PHASE_TWO_LOG=""
  fi
  if [ -n "$so_far" ]; then
    printf '\nci-parity: phase 2 was STOPPED before it finished; its output so far:\n%s\n' "$so_far" >&2 || true
  fi
}

# _phase_two_start — launch release_phase_two in the background. The body runs as
# the left side of `||`, so errexit is off inside it exactly as it was when
# release_gate called `release_phase_two || macos_rc=$?` in the foreground.
_phase_two_start() {
  _PHASE_TWO_LOG="$(mktemp "${TMPDIR:-/tmp}/ci-parity-phase2.XXXXXX")"
  trap '_phase_two_stop; exit 130' INT
  trap '_phase_two_stop; exit 143' TERM
  trap '_phase_two_stop' EXIT
  ( p2_rc=0; release_phase_two || p2_rc=$?; exit "$p2_rc" ) >"$_PHASE_TWO_LOG" 2>&1 &
  _PHASE_TWO_PID=$!
}

# _phase_two_finish — wait for it, print its output whole, clean up; returns its
# status, which is release_phase_two's own.
_phase_two_finish() {
  local rc=0
  wait "$_PHASE_TWO_PID" || rc=$?
  _PHASE_TWO_PID=""
  printf '\n=== ci-parity: phase 2 ran beside phase 1; its output, whole ===\n'
  cat "$_PHASE_TWO_LOG"
  rm -f "$_PHASE_TWO_LOG"
  _PHASE_TWO_LOG=""
  trap - INT TERM EXIT
  return "$rc"
}

release_gate() { # $1 = --dry-run | (empty)
  local dry=0
  case "${1:-}" in
    "") ;;
    --dry-run) dry=1 ;;
    *) printf 'usage: %s --release [--dry-run]\n' "$0" >&2; return 2 ;;
  esac

  local head_before head_after dirty started ended
  started="$(date +%s)"
  head_before="$(git -C "$ROOT" rev-parse HEAD)"

  # A RECEIPT NAMES A SHA. If the working tree is not that SHA, the receipt is a
  # claim about a tree that was never judged — which is precisely the 2026-08-21
  # failure this deliverable exists to close, one step earlier in the pipeline.
  # docs/runbooks/publish-to-public.sh's assert_private_source_ready refuses the
  # same thing at the same strength; this is the producer half of that rule.
  dirty="$(git -C "$ROOT" status --porcelain=v1 --untracked-files=all)"

  printf '\n=== release gate — the tree at %s ===\n' "$head_before"
  printf '%s\n' "$FAST_PASS_PLAN"
  printf 'phase 1 (container, GNU userland) — the full suite:\n'
  list_members | sed 's/^/  /'
  printf 'phase 2 (host, darwin, beside phase 1; its output is printed whole after phase 1 ends) — npm run check:quality:host (build + Lighthouse) and the macos-15 delta, derived from runs-on:\n'
  macos_jobs .github/workflows | sed 's/^/  /'
  printf 'receipt: %s/%s.json\n' "$RECEIPT_DIR" "$head_before"

  # THE REHEARSAL RUNS ON A DIRTY TREE; THE REAL ONE DOES NOT. A ship gate
  # nobody can rehearse is its own problem — and a rehearsal that refused
  # exactly when a developer has edits open would be a rehearsal nobody could
  # ever perform. So the dry run REPORTS the refusal the real run would make,
  # by name, and exits 0; only the real run enforces it.
  if [ "$dry" -eq 1 ]; then
    if [ -n "$dirty" ]; then
      printf '\nci-parity: this tree is DIRTY (%s path(s)). A real run would REFUSE here — see below — because a receipt naming %s would describe a tree that does not exist.\n' \
        "$(printf '%s\n' "$dirty" | wc -l | tr -d ' ')" "$head_before"
    fi
    printf '\nci-parity: DRY RUN — nothing was executed and NO RECEIPT WAS WRITTEN. A rehearsal must never leave evidence a publisher would accept.\n'
    return 0
  fi

  # THE UNMEASURABLE PRECONDITION IS REPORTED BEFORE THE MEANINGLESS ONE, which
  # is gate-lib's own rule one level up ("UNMEASURED DOMINATES A MIXED RUN...
  # what the exit code answers is 'can I trust this verdict as complete?'").
  # Both checks below are instantaneous, so the order costs nothing and decides
  # which single thing the operator is sent to fix first: a gate that cannot run
  # at all outranks a tree that is not yet publishable.
  #
  # "DOCKER IS DOWN" AND "THE TREE IS BROKEN" ARE OPPOSITE INSTRUCTIONS.
  # ci-parity-docker.sh already dies hard on a missing daemon, and its message is
  # the right one — but its exit status is 1, indistinguishable from a gate that
  # ran and refused. This probe is deliberately the same pair of checks that
  # script makes, run BEFORE the phase, so an unreachable daemon reports
  # gate_unmeasured (exit 3) while a container that started and then judged the
  # tree reports gate_fail.
  #
  # There is deliberately NO --no-docker escape hatch. A bare flag becomes a
  # permanent silent downgrade; the shape this repo already uses for a justified
  # skip is a dated, written, COUNTED record that refuses at the third
  # unremediated use (scripts/check-provider-tier-deferral.sh).
  if ! command -v docker >/dev/null 2>&1 || ! docker info >/dev/null 2>&1; then
    gate_unmeasured "the container phase could not START: Docker is not on PATH or its daemon is unreachable. NOTHING was measured — this is not a host-only pass, and the host cannot stand in. The container is the PRIMARY judge on two axes at once: GNU userland, where every non-notifier CI job actually runs (it found a rule that had been entirely inert in CI while its teeth passed on every laptop), and the TRACKED tree, because it syncs and cleans while the host judges a working tree carrying generated, gitignored files. Start Docker and re-run; there is no flag that skips this."
    return "$GATE_EXIT_UNMEASURED"
  fi

  # A RECEIPT NAMES A SHA. If the working tree is not that SHA, the receipt is a
  # claim about a tree that was never judged — which is precisely the 2026-08-21
  # failure this deliverable exists to close, one step earlier in the pipeline.
  if [ -n "$dirty" ]; then
    gate_fail "the working tree has staged, worktree or untracked changes, so a receipt for $head_before would name a tree that does not exist. Commit or clean first; a ship verdict must be about something a publisher can push."
    printf '%s\n' "$dirty" | sed -n '1,20p' | sed 's/^/    /' >&2
    return 1
  fi

  # PHASE 0 — the fast static pass. Deliberately the LAST thing before the
  # container and the FIRST thing that costs more than a second, so a static
  # mistake in the cut commit is refused now rather than at minute twenty-four.
  # It cannot pass this function on its own: the only two outcomes are the
  # refusal below and falling through to phase 1 unchanged (T23 holds that).
  if ! fast_pass "$ROOT"; then
    return 1
  fi

  local cutoff rc=0 container_rc=0 macos_rc=0
  # The container writes its phase telemetry into a directory bound out by
  # ci-parity-docker.sh (see its comment): verify.sh derives VERIFY_ROOT from
  # ROOT, which is /work in there. Read THAT file for phase 1 — the host's own
  # telemetry records nothing the container did.
  local container_telemetry="$ROOT/.a2a/cache/parity-container/telemetry.jsonl"
  cutoff="$(telemetry_cutoff)"

  # PHASE 2 — the host, the only part of CI nothing else can reach. STARTED
  # HERE, beside phase 1, and read after it (release-speed P10; see
  # _phase_two_start). Every refusal above has already returned, so no path can
  # leave it running; a signal or an errexit abort stops it through the trap.
  _phase_two_start

  # PHASE 1 — the container. Its daemon was proved reachable above, so a
  # non-zero status from here is the tree's, not the harness's.
  if ! run_step "release gate phase 1 — container suite" \
      bash "$ROOT/scripts/ci-parity-docker.sh" bash scripts/ci-parity.sh --suite; then
    container_rc=1
    gate_fail "the container phase RAN and did not pass. It is the primary judge, not a second opinion, and there is no host-only verdict to fall back to."
  fi

  # Phase 2's status, exactly as release_phase_two returned it, and its output
  # printed whole after phase 1's.
  _phase_two_finish || macos_rc=$?

  # AC4/T3 — a verdict may not outlive the SHA it judged.
  head_after="$(git -C "$ROOT" rev-parse HEAD)"
  if [ "$head_after" != "$head_before" ]; then
    gate_fail "the tree moved under this run. Judged: $head_before. HEAD is now: $head_after. Nothing was proven about $head_after and no receipt was written; re-run the composed gate on the tree you intend to publish."
    return 1
  fi

  telemetry_report "$cutoff" "the composed run" "$container_telemetry:$cutoff" || rc=$?

  ended="$(date +%s)"
  if [ "$container_rc" -ne 0 ] || [ "$macos_rc" -ne 0 ] || [ "$rc" -ne 0 ]; then
    printf '\nci-parity: RELEASE GATE RED — no receipt written for %s.\n' "$head_before" >&2
    if [ "$macos_rc" -eq "$GATE_EXIT_UNMEASURED" ] && [ "$container_rc" -eq 0 ] && [ "$rc" -eq 0 ]; then
      return "$GATE_EXIT_UNMEASURED"
    fi
    return 1
  fi

  write_receipt "$head_before" "$((ended - started))" "$COMPOSED_PHASE_COUNT"
}

# write_receipt — THE PRODUCER HALF. The consumer half lives in
# docs/runbooks/publish-to-public.sh, whose assert_private_source_ready already
# refuses a dirty tree and a HEAD that is not exactly the pushed branch, and is
# therefore the one place that already knows about SHAs. Producer witnesses,
# consumer refuses, and no fourth place learns what a SHA is.
#
# Under .a2a/, which is gitignored: a receipt written into the tracked tree
# would dirty the very tree the publisher asserts clean, so the artifact would
# refuse the publish it exists to authorise.
write_receipt() { # $1 = sha, $2 = wall seconds, $3 = the composed phase count
  local sha="$1" wall="$2" phases="$3"
  # This function does not count, and that is the point: the number it records
  # is the one telemetry_report printed, folded across host AND container. A
  # second counter here is how the receipt came to claim 0 over a run of 71.
  # A NUMERIC test, not an arithmetic one. `[ "$phases" -eq 0 ]` exits 2 on a
  # non-integer, so the `||` chain went false, the refusal was skipped, and the
  # receipt was written as `"verify_phases": abc,` — invalid JSON that the
  # publisher's own `grep '"verdict": "pass"'` accepts without noticing.
  case "$phases" in
    ''|*[!0-9]*|0) _receipt_countless=1 ;;
    *) _receipt_countless=0 ;;
  esac
  if [ "$_receipt_countless" -eq 1 ]; then
    gate_unmeasured "the composed run passed but no phase count reached the receipt, so nothing can be written about what the pass covered. No receipt written for $sha."
    return "$GATE_EXIT_UNMEASURED"
  fi
  mkdir -p "$RECEIPT_DIR"
  cat > "$RECEIPT_DIR/$sha.json" <<JSON
{
  "schema": "a2ahub.release-gate.receipt/v1",
  "sha": "$sha",
  "verdict": "pass",
  "at": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "wall_seconds": $wall,
  "verify_phases": $phases,
  "phases": [
    { "name": "container-suite", "userland": "gnu/linux", "verdict": "pass" },
    { "name": "macos-15-delta", "userland": "darwin", "verdict": "pass" }
  ]
}
JSON
  printf '\nci-parity: RELEASE GATE GREEN for %s (%ss, %s verify phase(s)).\n' "$sha" "$wall" "$phases"
  printf 'receipt: %s\n' "$RECEIPT_DIR/$sha.json"
}

# THE TRANSCRIPT IS KEPT (release-speed P7 T1). A red release-check used to
# leave only a scrollback: `TestT3Scripts` failed once and no subtest name
# survived (docs/backlog.md). The whole output of a real run is teed to
# <log dir>/<sha>.log, beside the receipt (gitignored under .a2a/), and a RED
# run keeps its transcript too — a red run is exactly the one somebody reads.
# The log dir is the receipt dir unless A2A_RELEASE_LOG_DIR moves it, which
# exists so --teeth can run the refusal paths without evicting a real release's
# transcript.
RELEASE_LOG_DIR="${A2A_RELEASE_LOG_DIR:-$RECEIPT_DIR}"
RELEASE_LOG_KEEP=5

# keep_newest_logs <dir> <n> — delete every *.log in <dir> but the newest <n>.
# Only *.log: the receipts beside them are evidence a publisher reads and are
# never touched here.
keep_newest_logs() {
  local dir="$1" keep="$2" f i=0
  [ -d "$dir" ] || return 0
  # ls -t: newest first, on BSD and GNU alike. Names are <sha>.log, no spaces.
  for f in $(ls -t "$dir"/*.log 2>/dev/null || true); do
    i=$((i + 1))
    [ "$i" -le "$keep" ] || rm -f -- "$f"
  done
}

# release_logged <dir> <sha> <command...> — run the command with its stdout AND
# stderr teed to <dir>/<sha>.log, rotate, and return the COMMAND's status (the
# pipe's own would be tee's).
release_logged() {
  local dir="$1" sha="$2" rc=0
  shift 2
  mkdir -p "$dir"
  # set +e around the pipe: PIPESTATUS must be read, not killed by errexit.
  # The command re-enables errexit in its own subshell: a pipeline member
  # inherits the +e set here, and release_gate was written under `set -e`.
  set +e
  ( set -e; "$@" ) 2>&1 | tee "$dir/$sha.log"
  rc="${PIPESTATUS[0]}"
  set -e
  keep_newest_logs "$dir" "$RELEASE_LOG_KEEP"
  return "$rc"
}

# --- THE CARRY (release-speed P8) ----------------------------------------
#
# A docs, feedback or checklist commit after a green release-check changes no
# byte the public ever sees, and used to cost another 1443-1878 s ship gate (4 of
# 22 receipt-to-receipt gaps in 9 weeks). `--carry` writes
# .a2a/release-gate/<HEAD>.carry.json instead, and the publisher accepts it only
# after RECOMPUTING the identity.
#
# IT IS NOT THE REFUSED CACHE (release-cost-2026-08 README:84-113). That cache
# skipped a phase whose DECLARED inputs were unchanged and so trusted 37 opaque
# declarations. This reads no declaration. It keys on the whole shipped tree: the
# git tree of a commit minus the strip set THAT commit lists, equal to the
# receipted ancestor's. And it re-runs, on HEAD, every question the private delta
# can move: all repo gates (`make validators-check`, which holds the history
# readers - release-notes-freshness, release-note-detect,
# feature-lint - that a tree comparison cannot see), the raced Go suite with the
# private files present, the gates' own teeth, both secret scans and the dogfood
# validate. NOT re-run: the projection, the logic tier and the macOS and web
# suites - every input of those ships, and so is byte-identical.
#
# THE TREE COMES FROM scripts/lib/projection-tree.sh, the one implementation of
# "a commit's tree minus its own strip set"; the publisher's identity proof and
# the consumer of this receipt are its other readers. A public checkout holds no
# receipts, so a carry there refuses with "nothing to carry".
CARRY_SCHEMA="a2ahub.release-gate.carry/v1"
CARRY_BASE=""
CARRY_TREE=""

# _receipt_phases <file> — the receipt's "verify_phases", empty when absent or
# not a number. The publisher reads it with the same expression.
_receipt_phases() {
  sed -n 's/.*"verify_phases"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p' "$1" | sed -n '1p'
}

# carry_plan <repo> <receipt dir> — steps 1 and 2 of the carry: find the base and
# prove the projection trees equal. Prints `base <sha> tree <tree>` on success;
# on a refusal, says why on stderr and returns 1 (UNMEASURED if the primitive is
# not here). Pure git reads - nothing is run and nothing is written.
carry_plan() {
  local repo="$1" rdir="$2"
  (
    set -euo pipefail
    cd "$repo"
    head="$(git rev-parse HEAD)"
    base=""
    # The NEAREST ancestor with a FULL, passing, counted receipt. `<sha>.json`
    # only: a carry is `<sha>.carry.json`, so a carry can never be a base - the
    # walk passes over it without looking.
    for sha in $(git rev-list --skip=1 "$head"); do
      f="$rdir/$sha.json"
      [ -f "$f" ] || continue
      grep -q '"verdict": "pass"' "$f" || continue
      n="$(_receipt_phases "$f")"
      [ -n "$n" ] && [ "$n" != 0 ] || continue
      base="$sha"
      break
    done
    if [ -z "$base" ]; then
      gate_fail "no ancestor of $head has a full, passing receipt over a counted run in $rdir, so there is nothing to carry. Run \`make release-check\`."
      exit 1
    fi
    head_tree="$(candidate_projection_tree "$head")" || exit 1
    base_tree="$(candidate_projection_tree "$base")" || exit 1
    if [ "$head_tree" != "$base_tree" ]; then
      gate_fail "$head ships different bytes than its receipted ancestor $base; a carry judges only a delta that changes no shipped byte. Differing shipped paths:"
      git diff-tree -r --name-only "$base_tree" "$head_tree" | sed 's/^/    /' >&2
      echo "Run \`make release-check\`." >&2
      exit 1
    fi
    printf 'base %s tree %s\n' "$base" "$base_tree"
  )
}

# carry_suite_members — step 3, run in the container. The commands are the full
# suite's own (suite_members' gitleaks members and dogfood function), reused.
carry_suite_members() {
  run_step "make validators-check"                     make validators-check
  run_step "make coverage-test"                             make coverage-test
  run_step "make harness-check"                        make harness-check
  run_step "gitleaks dir"                              gitleaks_dir_member
  run_step "gitleaks git"                              gitleaks_git_member
  run_step "a2a validate --ci (a2ahub dogfood)"        a2a_validate_dogfood_step
}

carry_members() { _list_run_steps carry_suite_members; }

# write_carry_receipt <sha> <base> <base_tree> <wall seconds> <phase count> -
# the schema is exactly spec 08 T2 item 4. Same guard as write_receipt: a count
# that is not a positive integer is refused, not written as invalid JSON.
write_carry_receipt() {
  local sha="$1" base="$2" tree="$3" wall="$4" phases="$5" members="" label
  case "$phases" in
    ''|*[!0-9]*|0)
      gate_unmeasured "the carry passed but no phase count reached the receipt, so nothing can be written about what it covered. No receipt written for $sha."
      return "$GATE_EXIT_UNMEASURED" ;;
  esac
  while IFS= read -r label; do
    [ -n "$label" ] || continue
    members="${members:+$members, }\"$(_json_string "$label")\""
  done < <(carry_members)
  mkdir -p "$RECEIPT_DIR"
  cat > "$RECEIPT_DIR/$sha.carry.json" <<JSON
{
  "schema": "$CARRY_SCHEMA",
  "verdict": "pass",
  "base": "$base",
  "base_tree": "$tree",
  "members": [$members],
  "verify_phases": $phases,
  "wall_seconds": $wall
}
JSON
  printf '\nci-parity: CARRY GREEN for %s (%ss, %s verify phase(s)), carrying %s.\n' "$sha" "$wall" "$phases" "$base"
  printf 'receipt: %s\n' "$RECEIPT_DIR/$sha.carry.json"
}

release_carry() {
  local head head_after dirty started ended plan cutoff rc=0 container_rc=0
  started="$(date +%s)"
  head="$(git -C "$ROOT" rev-parse HEAD)"
  printf '\n=== release carry - the tree at %s ===\n' "$head"

  dirty="$(git -C "$ROOT" status --porcelain=v1 --untracked-files=all)"
  if [ -n "$dirty" ]; then
    gate_fail "the working tree has staged, worktree or untracked changes, so a carry for $head would describe a tree that does not exist. Commit or clean first."
    printf '%s\n' "$dirty" | sed -n '1,20p' | sed 's/^/    /' >&2
    return 1
  fi
  # The identity refusal is a pure git read and decides which command the
  # operator needs, so it comes before the Docker probe.
  plan="$(carry_plan "$ROOT" "$RECEIPT_DIR")" || return $?
  CARRY_BASE="${plan#base }"; CARRY_BASE="${CARRY_BASE%% *}"
  CARRY_TREE="${plan##* tree }"
  printf 'ci-parity: carrying the full receipt of %s (projection tree %s).\n' "$CARRY_BASE" "$CARRY_TREE"
  printf 'members (container):\n'
  carry_members | sed 's/^/  /'

  if ! command -v docker >/dev/null 2>&1 || ! docker info >/dev/null 2>&1; then
    gate_unmeasured "the carry's container phase could not START: Docker is not on PATH or its daemon is unreachable. NOTHING was measured; start Docker and re-run."
    return "$GATE_EXIT_UNMEASURED"
  fi

  local container_telemetry="$ROOT/.a2a/cache/parity-container/telemetry.jsonl"
  cutoff="$(telemetry_cutoff)"
  if ! run_step "release carry - container suite" \
      bash "$ROOT/scripts/ci-parity-docker.sh" bash scripts/ci-parity.sh --carry-suite; then
    container_rc=1
    gate_fail "the carry's container phase RAN and did not pass; no receipt is written."
  fi

  head_after="$(git -C "$ROOT" rev-parse HEAD)"
  if [ "$head_after" != "$head" ]; then
    gate_fail "the tree moved under this run. Judged: $head. HEAD is now: $head_after. No receipt was written."
    return 1
  fi
  telemetry_report "$cutoff" "the carry run" "$container_telemetry:$cutoff" || rc=$?
  ended="$(date +%s)"
  if [ "$container_rc" -ne 0 ] || [ "$rc" -ne 0 ]; then
    printf '\nci-parity: CARRY RED - no receipt written for %s.\n' "$head" >&2
    [ "$container_rc" -eq 0 ] && [ "$rc" -eq "$GATE_EXIT_UNMEASURED" ] && return "$GATE_EXIT_UNMEASURED"
    return 1
  fi
  write_carry_receipt "$head" "$CARRY_BASE" "$CARRY_TREE" "$((ended - started))" "$COMPOSED_PHASE_COUNT"
}

# --- --teeth -----------------------------------------------------------
#
# Spec 01-audit-sees-what-ci-runs.md §6, T1..T6. T1 runs against the REAL
# workflow corpus and is EXPECTED to red, naming a command the old extractor
# could never see — that is the phase's own finding, not a bug in the tooth.
# T2..T6 use synthetic single-file fixtures under a fresh temp dir so a
# folded block, a comment-laced body, and an empty corpus can each be
# constructed on demand, and every case re-invokes the REAL CLI entry point
# (`bash scripts/ci-parity.sh --audit <dir>`) as a fresh subprocess rather
# than calling the shell functions in-process, so what is proved is what a
# caller actually runs.

teeth_fail=0

run_audit_dir() { # $1 = workflow directory; sets AUDIT_OUT / AUDIT_RC
  local rc=0
  AUDIT_OUT="$(bash "$ROOT/scripts/ci-parity.sh" --audit "$1" 2>&1)" || rc=$?
  AUDIT_RC="$rc"
}

teeth_fixture_dir() { # $1 = workflow.yml content; prints the fresh temp dir
  local dir
  dir="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  printf '%s\n' "$1" > "$dir/workflow.yml"
  printf '%s' "$dir"
}

run_teeth() {
  # T1 — the real corpus. Expected RED, naming a command that lives ONLY
  # inside a literal block (release.yml's own release-notes guard) — the old
  # The ORIGINAL extraction never read this line: it stripped through
  # "run: ", which leaves a bare pipe for a literal block, and discarded that.
  # (The pipeline is described rather than quoted here on purpose — a shell
  # snippet inside a comment is parsed by the lane classifier as a real read,
  # and this one made it resolve six English words as file arguments.)
  # The marker is the guard's own `[ ! -f ... ]` test, not the `notes=`
  # assignment two lines above it: P1's refinement (2026-08-21) correctly
  # drops a pure assignment as non-command noise, so the assignment itself no
  # longer proves anything about literal-block reading — the `if` header
  # right below it, in the SAME block, still does.
  #
  # AMENDED 2026-08-21, when P1's triage landed. T1 used to assert the real
  # corpus RED, which was true while the finding was outstanding and became
  # false the moment it was triaged. "The corpus is red" is a STATE, not an
  # invariant; a tooth that pins a state expires. What must hold forever is
  # that the extraction READS a command living only inside a literal block —
  # so that is what T1 asserts now, whether the corpus is green or red.
  run_audit_dir "$ROOT/.github/workflows"
  if ! grep -qF 'if [ ! -f "$notes" ]; then' <<<"$AUDIT_OUT"; then
    printf 'ci-parity --teeth: FAIL — T1: a command that lives ONLY inside a literal run: block (release.yml release-notes guard) is invisible to the audit; extraction is not reading block bodies\n%s\n' "$AUDIT_OUT" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T1 — the real corpus is read to the bottom of its literal blocks (a release.yml block-only command is extracted and accounted for)\n'
  fi

  # T2 — a synthetic workflow whose literal block carries an unexcused
  # command. Must RED, naming that exact command.
  local marker="teeth-marker-block-91fbe2 --flag"
  local d2 d3 d4 d5 d6
  d2="$(teeth_fixture_dir "$(cat <<EOF
name: teeth-fixture
on: push
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - name: run something
        run: |
          echo hello
          $marker
EOF
  )")"
  run_audit_dir "$d2"
  if [ "$AUDIT_RC" -eq 0 ] || ! grep -qF "$marker" <<<"$AUDIT_OUT"; then
    printf 'ci-parity --teeth: FAIL — T2: a literal-block command must RED naming itself; got rc=%s\n%s\n' "$AUDIT_RC" "$AUDIT_OUT" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T2 — a literal-block command REDS naming itself\n'
  fi
  rm -rf "$d2"

  # T3 — the SAME command, moved to single-line `run:` form. Shape must not
  # change the verdict.
  d3="$(teeth_fixture_dir "$(cat <<EOF
name: teeth-fixture
on: push
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - name: run something
        run: $marker
EOF
  )")"
  run_audit_dir "$d3"
  if [ "$AUDIT_RC" -eq 0 ] || ! grep -qF "$marker" <<<"$AUDIT_OUT"; then
    printf 'ci-parity --teeth: FAIL — T3: the same command in single-line form must RED identically; got rc=%s\n%s\n' "$AUDIT_RC" "$AUDIT_OUT" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T3 — single-line form REDS identically to the block form\n'
  fi
  rm -rf "$d3"

  # T4 — a folded block (`run: >`). Must be REFUSED LOUDLY, never silently
  # skipped (which would look exactly like "nothing to report").
  d4="$(teeth_fixture_dir "$(cat <<'EOF'
name: teeth-fixture
on: push
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - name: folded
        run: >
          echo "folded block, unsupported"
EOF
  )")"
  run_audit_dir "$d4"
  if [ "$AUDIT_RC" -eq 0 ] || ! grep -qF 'UNSUPPORTED' <<<"$AUDIT_OUT"; then
    printf 'ci-parity --teeth: FAIL — T4: a folded run block must be refused loudly, not silently skipped; got rc=%s\n%s\n' "$AUDIT_RC" "$AUDIT_OUT" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T4 — a folded run block is refused loudly, not silently skipped\n'
  fi
  rm -rf "$d4"

  # T5 — a literal block whose body mixes comments and blank lines among real
  # commands. Every executable line counts; comments and blanks do not.
  d5="$(teeth_fixture_dir "$(cat <<'EOF'
name: teeth-fixture
on: push
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - name: multi
        run: |
          # a leading comment, not a command
          set -euo pipefail

          # another comment after a blank line
          teeth-marker-t5-alpha --one

          teeth-marker-t5-beta --two
EOF
  )")"
  run_audit_dir "$d5"
  if [ "$AUDIT_RC" -eq 0 ] \
    || ! grep -qF 'teeth-marker-t5-alpha --one' <<<"$AUDIT_OUT" \
    || ! grep -qF 'teeth-marker-t5-beta --two' <<<"$AUDIT_OUT"; then
    printf 'ci-parity --teeth: FAIL — T5: not every executable line in the block was counted; got rc=%s\n%s\n' "$AUDIT_RC" "$AUDIT_OUT" >&2
    teeth_fail=1
  elif grep -qF 'a leading comment' <<<"$AUDIT_OUT" \
    || grep -qF 'another comment' <<<"$AUDIT_OUT"; then
    printf 'ci-parity --teeth: FAIL — T5: a comment line inside the block was treated as a command\n%s\n' "$AUDIT_OUT" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T5 — every executable line counted, comments and blanks ignored\n'
  fi
  rm -rf "$d5"

  # T6 — zero workflow files. An empty corpus is a broken read, not a clean
  # repo, and must RED distinctly rather than reporting "every CI command is
  # executed locally or excused" over nothing.
  d6="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  run_audit_dir "$d6"
  if [ "$AUDIT_RC" -eq 0 ] || ! grep -qF 'EMPTY CORPUS' <<<"$AUDIT_OUT"; then
    printf 'ci-parity --teeth: FAIL — T6: zero workflow files must RED with an EMPTY CORPUS refusal, not a clean pass; got rc=%s\n%s\n' "$AUDIT_RC" "$AUDIT_OUT" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T6 — an empty workflow corpus REDS with an explicit refusal\n'
  fi
  rm -rf "$d6"

  # T7 — THE TOOTH THAT MATTERS MOST (P1 refinement, 2026-08-21). The
  # classifier added to tell noise (`;;`, `*)`, `fi`, `}`, a case label,
  # jq-filter continuation lines) apart from real commands must not, in
  # earning that, drop a real one — that would be a gate green while blind,
  # which is this epic's own subject. Four shapes must all survive
  # extraction from the SAME block: a bare script invocation, an
  # assignment-PREFIXED invocation (the value does not make it pure — the
  # command after it still runs), a command inside an `if` header (the
  # condition IS the command), and a command on the line AFTER a case label
  # (the label itself is dropped; what follows it is not).
  d7="$(teeth_fixture_dir "$(cat <<'EOF'
name: teeth-fixture
on: push
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - name: real commands survive the noise filter
        run: |
          scripts/teeth-marker-t7-bare.sh
          VERSION="x" scripts/teeth-marker-t7-prefixed.sh
          if teeth-marker-t7-ifcond; then
            echo body
          fi
          case "$kind" in
            teeth-marker-t7-label)
              teeth-marker-t7-afterlabel --run
              ;;
          esac
EOF
  )")"
  run_audit_dir "$d7"
  if [ "$AUDIT_RC" -eq 0 ] \
    || ! grep -qF 'teeth-marker-t7-bare.sh' <<<"$AUDIT_OUT" \
    || ! grep -qF 'VERSION="x" scripts/teeth-marker-t7-prefixed.sh' <<<"$AUDIT_OUT" \
    || ! grep -qF 'if teeth-marker-t7-ifcond; then' <<<"$AUDIT_OUT" \
    || ! grep -qF 'teeth-marker-t7-afterlabel --run' <<<"$AUDIT_OUT"; then
    printf 'ci-parity --teeth: FAIL — T7: the noise filter dropped a real command; got rc=%s\n%s\n' "$AUDIT_RC" "$AUDIT_OUT" >&2
    teeth_fail=1
  elif grep -qF 'no local step runs ;;' <<<"$AUDIT_OUT" \
    || grep -qF 'no local step runs fi' <<<"$AUDIT_OUT" \
    || grep -qF 'no local step runs teeth-marker-t7-label)' <<<"$AUDIT_OUT"; then
    printf 'ci-parity --teeth: FAIL — T7: a bare delimiter or a case label alone surfaced as a command\n%s\n' "$AUDIT_OUT" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T7 — a bare invocation, an assignment-prefixed one, an if-header condition, and a command after a case label all survive; the surrounding ;;/label/fi do not\n'
  fi
  rm -rf "$d7"

  # T8 — a reusable workflow (workflow_call) with NO local caller must be
  # excluded from scope: its own marker command must NOT appear as UNCOVERED,
  # and the OUT OF SCOPE announcement must name it and count its commands. A
  # sibling ORDINARY workflow's own marker still reds — proves the exclusion
  # is scoped to the reusable file, not a blanket "audit found nothing" pass
  # (P1 final, Task 1).
  local d8 marker8_reusable marker8_ordinary
  marker8_reusable="teeth-marker-t8-reusable-91a2 --flag"
  marker8_ordinary="teeth-marker-t8-ordinary-77c3 --flag"
  d8="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  cat > "$d8/reusable-uncalled.yml" <<EOF
name: teeth-fixture-reusable-uncalled
on:
  workflow_call:
    inputs:
      example:
        required: false
        type: string
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - name: run something
        run: $marker8_reusable
EOF
  cat > "$d8/ordinary.yml" <<EOF
name: teeth-fixture-ordinary
on: push
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - name: run something
        run: $marker8_ordinary
EOF
  run_audit_dir "$d8"
  if [ "$AUDIT_RC" -eq 0 ] \
    || grep -qF "no local step runs $marker8_reusable" <<<"$AUDIT_OUT" \
    || ! grep -qF "no local step runs $marker8_ordinary" <<<"$AUDIT_OUT" \
    || ! grep -qF 'OUT OF SCOPE — 1 command(s) in 1 reusable workflow(s) (reusable-uncalled.yml)' <<<"$AUDIT_OUT"; then
    printf 'ci-parity --teeth: FAIL — T8: an uncalled reusable workflow must be excluded from scope (named in the OUT OF SCOPE line, its command never UNCOVERED) while a sibling ordinary workflow still reds; got rc=%s\n%s\n' "$AUDIT_RC" "$AUDIT_OUT" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T8 — an uncalled reusable workflow is excluded from scope and named with its command count; a sibling ordinary workflow still reds\n'
  fi
  rm -rf "$d8"

  # T9 — the mirror of T8, and the one this epic exists to prove: a reusable
  # workflow CALLED LOCALLY by a sibling (`uses: ./reusable-called.yml`, the
  # exact shape a2a-validate-dogfood.yml uses on a2a-validate-reusable.yml)
  # is NOT excluded — this repo's own CI runs it, so its marker command must
  # still RED as UNCOVERED. `workflow_call` alone is not the whole rule;
  # dropping this half would silently un-audit 21 real commands (P1 final).
  local d9 marker9
  marker9="teeth-marker-t9-called-55e1 --flag"
  d9="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  cat > "$d9/reusable-called.yml" <<EOF
name: teeth-fixture-reusable-called
on:
  workflow_call:
    inputs:
      example:
        required: false
        type: string
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - name: run something
        run: $marker9
EOF
  cat > "$d9/caller.yml" <<EOF
name: teeth-fixture-caller
on: push
jobs:
  call-it:
    uses: ./reusable-called.yml
EOF
  run_audit_dir "$d9"
  if [ "$AUDIT_RC" -eq 0 ] \
    || ! grep -qF "no local step runs $marker9" <<<"$AUDIT_OUT" \
    || ! grep -qF 'OUT OF SCOPE — 0 command(s) in 0 reusable workflow(s)' <<<"$AUDIT_OUT"; then
    printf 'ci-parity --teeth: FAIL — T9: a reusable workflow CALLED LOCALLY by a sibling must stay IN SCOPE (its command still UNCOVERED, zero workflows excluded); got rc=%s\n%s\n' "$AUDIT_RC" "$AUDIT_OUT" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T9 — a reusable workflow called locally by a sibling stays in scope; its command still reds\n'
  fi
  rm -rf "$d9"

  # T10 — THE RUBBER-STAMP GUARD (P1 close, 2026-08-21). excused_reason()
  # grew a dozen new glob patterns this wave (release.yml, feedback-intake.yml,
  # macos-notifier, shell scaffolding, the dogfood path) — exactly the kind of
  # widening that could, one over-broad `*` too many, start excusing commands
  # it was never meant to see, and the audit would go from "proves parity" to
  # "prints a lot of green text". A command with NO excuse and NO local step
  # must still RED after this wave's additions, same as before it.
  local d10 marker10
  marker10="teeth-marker-t10-rubberstamp-c4e91 --flag"
  d10="$(teeth_fixture_dir "$(cat <<EOF
name: teeth-fixture
on: push
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - name: run something
        run: $marker10
EOF
  )")"
  run_audit_dir "$d10"
  if [ "$AUDIT_RC" -eq 0 ] || ! grep -qF "no local step runs $marker10" <<<"$AUDIT_OUT"; then
    printf 'ci-parity --teeth: FAIL — T10: an unexcused, unexecuted command must still RED after this wave'"'"'s excused_reason() additions; got rc=%s\n%s\n' "$AUDIT_RC" "$AUDIT_OUT" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T10 — an unexcused command still reds; this wave'"'"'s new excuses did not turn the audit into a rubber stamp\n'
  fi
  rm -rf "$d10"

  # ── release-loop-2026-08 P4, the composed ship gate. ──────────────────
  #
  # Every case below pins an INVARIANT, never a state. Wave 1 of this epic
  # shipped a tooth asserting "the real corpus is currently red" and it expired
  # the moment the finding was triaged; T1 above carries the amendment. So:
  # nothing here counts members, names a step number, or asserts today's
  # workflow inventory.

  # T11 — THE PARTITION IS DERIVED. The host/container split is the one axis
  # this repo can read out of the workflows themselves, and the epic exists to
  # delete hand-kept lists. A macOS job must be reported, an ubuntu sibling must
  # not, and a `runs-on:` this reader cannot resolve must be announced as
  # UNRESOLVED rather than silently counted as neither — a shape not understood
  # must never look like "nothing to report" (the same rule T4 pins for folded
  # run blocks).
  local d11 out11
  d11="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  cat > "$d11/mac.yml" <<'EOF'
name: teeth-fixture-mac
on: push
jobs:
  needs-a-mac:
    runs-on: macos-99
    steps:
      - run: swift --version
  needs-no-mac:
    runs-on: ubuntu-latest
    steps:
      - run: echo hello
  cannot-tell:
    runs-on: ${{ matrix.os }}
    steps:
      - run: echo hello
EOF
  out11="$(bash "$ROOT/scripts/ci-parity.sh" --macos-jobs "$d11" 2>&1)"
  if ! grep -qF 'needs-a-mac:macos-99' <<<"$out11" \
    || grep -qF 'needs-no-mac' <<<"$out11" \
    || ! grep -qF 'cannot-tell:UNRESOLVED' <<<"$out11"; then
    printf 'ci-parity --teeth: FAIL — T11: the macOS partition must be DERIVED from runs-on: — a macos-prefixed runner reported (including a future major), an ubuntu sibling not, and an unresolvable runs-on announced rather than silently dropped\n%s\n' "$out11" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T11 — the host/container partition is derived from runs-on:, tolerates a macOS major bump, and announces a runs-on it cannot resolve\n'
  fi
  rm -rf "$d11"

  # T12 — AN ABSENT TOOLCHAIN IS UNMEASURED, NOT A FAILURE AND NOT A SKIP.
  # "There is no Swift here" is a fact about the measurement; "the notifier does
  # not build" is a fact about the product. A composed ship gate that let either
  # wear the other's clothes would be worse than three separate targets, because
  # it would look complete. Asserted in BOTH directions and on the exit code,
  # which is what a caller branches on: 3, never 1.
  local d12 out12 rc12=0 t
  d12="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  # A PATH with everything the script needs EXCEPT swift. `swift` is absent by
  # omission rather than by a stub that fails, so what is exercised is the
  # `command -v` guard a machine without Xcode would hit, not a fake failure.
  for t in uname mktemp rm date sed git awk grep wc sort tail head cat ls tr cp mkdir dirname basename; do
    if [ -x "/usr/bin/$t" ]; then ln -sf "/usr/bin/$t" "$d12/$t"
    elif [ -x "/bin/$t" ]; then ln -sf "/bin/$t" "$d12/$t"; fi
  done
  out12="$(env PATH="$d12" /bin/bash "$ROOT/scripts/ci-parity.sh" --macos-delta 2>&1)" || rc12=$?
  if [ "$rc12" -ne "$GATE_EXIT_UNMEASURED" ] \
    || ! grep -qF 'UNMEASURED' <<<"$out12" \
    || grep -qF 'FAIL' <<<"$out12"; then
    printf 'ci-parity --teeth: FAIL — T12: a missing Swift toolchain must report UNMEASURED and exit %s, never FAIL and never a silent skip; got rc=%s\n%s\n' "$GATE_EXIT_UNMEASURED" "$rc12" "$out12" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T12 — an unreachable macOS toolchain is UNMEASURED (exit %s), textually distinct from a product failure\n' "$GATE_EXIT_UNMEASURED"
  fi
  rm -rf "$d12"

  # T13 — AC3 HAS TEETH. A release step naming a command the composition does
  # not run is REFUSED, by name. This is the whole point of the docs criterion:
  # steps 5, 5a and 5b each arrived from somebody who had read the document
  # first, so prose could not have stopped any of them. The fixture uses the
  # runbook's own heading shapes; the assertion is about the RULE, not about
  # which targets happen to be members today.
  local d13 out13 rc13=0
  d13="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  cat > "$d13/runbook.md" <<'EOF'
### Phase 1 — prepare

1. **`make ceiling-check`** — a real member, must be accepted.
2. **`make teeth-marker-t13-accreted`** — a fourth suite nobody composed.

### Phase 4 — after the tag

3. **`make teeth-marker-t13-out-of-phase`** — outside Phases 1-3, never judged.
EOF
  out13="$(bash "$ROOT/scripts/ci-parity.sh" --audit-runbook "$d13/runbook.md" 2>&1)" || rc13=$?
  if [ "$rc13" -eq 0 ] \
    || ! grep -qF 'UNCOMPOSED — make teeth-marker-t13-accreted' <<<"$out13" \
    || grep -qF 'teeth-marker-t13-out-of-phase' <<<"$out13"; then
    printf 'ci-parity --teeth: FAIL — T13: a release step naming an uncomposed command must RED naming it, and a step outside Phases 1-3 must not be judged; got rc=%s\n%s\n' "$rc13" "$out13" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T13 — a runbook step naming a command the composition does not run is refused by name; Phase 4 is out of scope\n'
  fi

  # T14 — THE MEMBERSHIP CLAIM CANNOT DRIFT FROM THE THING THAT RUNS, which is
  # spec §6's tooth T2 ("a suite removed from the composition → RED") mechanized:
  # membership is read out of suite_members(), so a member deleted from the
  # composition stops satisfying the runbook step that names it, on the same
  # edit. Proved here by asking about a command that is NOT in the suite and
  # NOT an entry point — the same answer a deleted member would produce.
  local out14 rc14=0
  cat > "$d13/removed.md" <<'EOF'
### Phase 1 — prepare

1. **`make teeth-marker-t14-was-a-member`** — a step whose member is gone.
EOF
  out14="$(bash "$ROOT/scripts/ci-parity.sh" --audit-runbook "$d13/removed.md" 2>&1)" || rc14=$?
  if [ "$rc14" -eq 0 ] || ! grep -qF 'the composed release gate runs nothing that covers it' <<<"$out14"; then
    printf 'ci-parity --teeth: FAIL — T14: a command absent from suite_members() must not satisfy a release step; membership is derived, so removing a member must red the step naming it. Got rc=%s\n%s\n' "$rc14" "$out14" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T14 — membership is derived from the suite that runs, so a removed member reds the step that names it\n'
  fi

  # T15 — AN EMPTY READ IS UNMEASURED, NOT A CLEAN RUNBOOK. Zero extracted
  # commands means the headings changed shape or the extractor broke; reporting
  # "every step is composed" over nothing is the false green this whole file
  # exists to refuse (T6 pins the same rule for an empty workflow corpus).
  local out15 rc15=0
  printf '### Phase 1 — prepare\n\n1. Author the notes.\n' > "$d13/empty.md"
  out15="$(bash "$ROOT/scripts/ci-parity.sh" --audit-runbook "$d13/empty.md" 2>&1)" || rc15=$?
  if [ "$rc15" -eq 0 ] || ! grep -qF 'UNMEASURED' <<<"$out15"; then
    printf 'ci-parity --teeth: FAIL — T15: a runbook from which zero step commands were extracted must report UNMEASURED, not a clean pass; got rc=%s\n%s\n' "$rc15" "$out15" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T15 — a runbook read that extracted nothing is UNMEASURED, never a clean pass\n'
  fi
  rm -rf "$d13"

  # T16 — PHASES ARE COUNTED, AND A PHASE PAID FOR TWICE IS REFUSED BY NAME.
  # AC1 as drafted counted `make ceiling-check` BANNERS; the strict lane re-ran the
  # ceiling's phases without printing one, which is how a whole duplicate
  # ceiling hid inside a suite. The invariant is not "the ceiling ran exactly
  # once" — a future member could legitimately change that count — it is that
  # no (mode, gate) pair is paid for twice in one composed run.
  local d16 out16 rc16=0
  d16="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  cat > "$d16/clean.jsonl" <<'EOF'
{"gate":"go-test","verdict":"pass","duration_ms":1,"mode":"full","at":"2026-08-21T00:00:00Z"}
{"gate":"logic-e2e","verdict":"pass","duration_ms":1,"mode":"full","at":"2026-08-21T00:00:01Z"}
{"gate":"harness-teeth","verdict":"pass","duration_ms":1,"mode":"harness","at":"2026-08-21T00:00:02Z"}
EOF
  cp "$d16/clean.jsonl" "$d16/dupe.jsonl"
  printf '{"gate":"logic-e2e","verdict":"pass","duration_ms":1,"mode":"full","at":"2026-08-21T00:00:03Z"}\n' >> "$d16/dupe.jsonl"

  out16="$(env A2A_VERIFY_TELEMETRY="$d16/clean.jsonl" bash "$ROOT/scripts/ci-parity.sh" --phases 0 "the fixture" 2>&1)" || rc16=$?
  if [ "$rc16" -ne 0 ] || ! grep -qF 'no phase ran twice' <<<"$out16"; then
    printf 'ci-parity --teeth: FAIL — T16a: a run in which every phase appears once must pass and say so; got rc=%s\n%s\n' "$rc16" "$out16" >&2
    teeth_fail=1
  fi
  rc16=0
  out16="$(env A2A_VERIFY_TELEMETRY="$d16/dupe.jsonl" bash "$ROOT/scripts/ci-parity.sh" --phases 0 "the fixture" 2>&1)" || rc16=$?
  if [ "$rc16" -eq 0 ] || ! grep -qF 'full logic-e2e' <<<"$out16" \
    || ! grep -qF 'ran TWICE inside one composed run' <<<"$out16"; then
    printf 'ci-parity --teeth: FAIL — T16b: a phase executed twice in one composed run must RED naming the repeated (mode, gate) pair; got rc=%s\n%s\n' "$rc16" "$out16" >&2
    teeth_fail=1
  fi
  rc16=0
  out16="$(env A2A_VERIFY_TELEMETRY="$d16/absent.jsonl" bash "$ROOT/scripts/ci-parity.sh" --phases 0 "the fixture" 2>&1)" || rc16=$?
  if [ "$rc16" -ne "$GATE_EXIT_UNMEASURED" ] || ! grep -qF 'UNMEASURED' <<<"$out16"; then
    printf 'ci-parity --teeth: FAIL — T16c: absent telemetry must be UNMEASURED (exit %s), never a phase count of zero reported as clean; got rc=%s\n%s\n' "$GATE_EXIT_UNMEASURED" "$rc16" "$out16" >&2
    teeth_fail=1
  fi
  # T16d — a run record is not a phase: two of them neither red nor count.
  cp "$d16/clean.jsonl" "$d16/runs.jsonl"
  printf '{"gate":"run:lane","verdict":"pass","duration_ms":1,"mode":"lane","at":"2026-08-21T00:00:03Z"}\n' >> "$d16/runs.jsonl"
  printf '{"gate":"run:lane","verdict":"pass","duration_ms":1,"mode":"lane","at":"2026-08-21T00:00:04Z"}\n' >> "$d16/runs.jsonl"
  rc16=0
  out16="$(env A2A_VERIFY_TELEMETRY="$d16/runs.jsonl" bash "$ROOT/scripts/ci-parity.sh" --phases 0 "the fixture" 2>&1)" || rc16=$?
  if [ "$rc16" -ne 0 ] || ! grep -qF 'executed 3 verify phase(s)' <<<"$out16"; then
    printf 'ci-parity --teeth: FAIL — T16d: a run record must neither red the repeat check nor count as a phase; got rc=%s\n%s\n' "$rc16" "$out16" >&2
    teeth_fail=1
  fi
  if [ "$teeth_fail" -eq 0 ]; then
    printf 'ci-parity --teeth: T16 — phases are counted from verify.sh telemetry; a repeat reds naming it, and absent telemetry is UNMEASURED rather than zero\n'
  fi
  rm -rf "$d16"

  # T17 — A REHEARSAL LEAVES NO EVIDENCE. `--release --dry-run` exists so a ship
  # gate can be rehearsed at all; a rehearsal that wrote a receipt would hand
  # the publisher an authorisation for a run that never happened.
  local out17 rc17=0 receipts_before receipts_after
  receipts_before="$( (ls -1 "$RECEIPT_DIR" 2>/dev/null || true) | wc -l | tr -d ' ')"
  out17="$(bash "$ROOT/scripts/ci-parity.sh" --release --dry-run 2>&1)" || rc17=$?
  receipts_after="$( (ls -1 "$RECEIPT_DIR" 2>/dev/null || true) | wc -l | tr -d ' ')"
  if [ "$rc17" -ne 0 ] \
    || [ "$receipts_before" != "$receipts_after" ] \
    || ! grep -qF 'NO RECEIPT WAS WRITTEN' <<<"$out17"; then
    printf 'ci-parity --teeth: FAIL — T17: a dry run must execute nothing, write no receipt, and say so; got rc=%s receipts %s->%s\n%s\n' "$rc17" "$receipts_before" "$receipts_after" "$out17" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T17 — a rehearsal writes no receipt; the ship gate can be practised without producing evidence a publisher would accept\n'
  fi

  # T18 — THE TOOTH SPEC §6 CALLS THE IMPORTANT ONE. A composed gate that
  # silently degraded to the host suite when Docker is down would be a WORSE
  # instrument than three separate targets, because it would look complete. It
  # must red — and it must red as UNMEASURED, because "the daemon is unreachable"
  # is a fact about the measurement, not about the tree. Exercised through a
  # PATH with no `docker` on it, which is what a machine without Docker Desktop
  # actually looks like; the receipt count is asserted too, since the whole
  # danger is an authorisation written for a run that never happened.
  local d18 out18 rc18=0 before18 after18 t18
  d18="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  for t18 in bash uname mktemp rm date sed git awk grep wc sort tail head cat ls tr cp mkdir dirname basename swift tee; do
    if [ -x "/usr/bin/$t18" ]; then ln -sf "/usr/bin/$t18" "$d18/$t18"
    elif [ -x "/bin/$t18" ]; then ln -sf "/bin/$t18" "$d18/$t18"; fi
  done
  before18="$( (ls -1 "$RECEIPT_DIR" 2>/dev/null || true) | wc -l | tr -d ' ')"
  # A2A_RELEASE_LOG_DIR: this refusal is a real `--release`, so it is teed to a
  # transcript; pointing that at the fixture keeps a tooth from evicting a real
  # release's kept logs.
  out18="$(env PATH="$d18" A2A_RELEASE_LOG_DIR="$d18/logs" /bin/bash "$ROOT/scripts/ci-parity.sh" --release 2>&1)" || rc18=$?
  after18="$( (ls -1 "$RECEIPT_DIR" 2>/dev/null || true) | wc -l | tr -d ' ')"
  if [ "$rc18" -ne "$GATE_EXIT_UNMEASURED" ] \
    || ! grep -qF 'UNMEASURED' <<<"$out18" \
    || ! grep -qF 'could not START' <<<"$out18" \
    || [ "$before18" != "$after18" ]; then
    printf 'ci-parity --teeth: FAIL — T18: an unreachable Docker daemon must red as UNMEASURED (exit %s) naming the container'"'"'s own value, and must write no receipt; got rc=%s receipts %s->%s\n%s\n' \
      "$GATE_EXIT_UNMEASURED" "$rc18" "$before18" "$after18" "$out18" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T18 — Docker unreachable is UNMEASURED, never a silent host-only pass, and leaves no receipt\n'
  fi
  rm -rf "$d18"

  # T19 — THE RECEIPT CARRIES THE COMPOSED COUNT, NOT THE HALF THE HOST CAN SEE.
  # The ship gate's sixth run, 2026-08-21, was the first green one, and its
  # receipt read `"verdict": "pass", "verify_phases": 0` over a run that had
  # executed 71. write_receipt counted a second time, from the host telemetry
  # alone, and every one of those 71 lines had been written by the container
  # into a file bound out of the image. Nothing was wrong with the RUN; the
  # ARTIFACT the publisher trusts announced a number nobody had measured — this
  # gate's own subject, wearing this gate's clothes.
  #
  # Paired on purpose. (a) proves the merged reading is what gets reported;
  # (b) proves (a) is not vacuous — the very same host file, read without the
  # container's, is UNMEASURED rather than a tidy zero, so 3 can only have come
  # from across the boundary. (c) is structural and says so: it guards the
  # regression itself, a second counter reappearing inside the writer.
  local d19 out19 rc19=0 body19
  d19="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  : > "$d19/host.jsonl"
  cat > "$d19/container.jsonl" <<'EOF'
{"gate":"go-test","verdict":"pass","duration_ms":1,"mode":"full","at":"2026-08-21T00:00:00Z"}
{"gate":"logic-e2e","verdict":"pass","duration_ms":1,"mode":"full","at":"2026-08-21T00:00:01Z"}
{"gate":"gitleaks","verdict":"pass","duration_ms":1,"mode":"full","at":"2026-08-21T00:00:02Z"}
EOF
  out19="$(env A2A_VERIFY_TELEMETRY="$d19/host.jsonl" bash "$ROOT/scripts/ci-parity.sh" \
    --phases 0 "the fixture" "$d19/container.jsonl:0" 2>&1)" || rc19=$?
  if [ "$rc19" -ne 0 ] || ! grep -qF 'executed 3 verify phase(s)' <<<"$out19"; then
    printf 'ci-parity --teeth: FAIL — T19a: phases written only by the container must still be counted; wanted 3, got rc=%s\n%s\n' "$rc19" "$out19" >&2
    teeth_fail=1
  fi
  rc19=0
  out19="$(env A2A_VERIFY_TELEMETRY="$d19/host.jsonl" bash "$ROOT/scripts/ci-parity.sh" \
    --phases 0 "the fixture" 2>&1)" || rc19=$?
  if [ "$rc19" -ne "$GATE_EXIT_UNMEASURED" ] || ! grep -qF 'UNMEASURED' <<<"$out19"; then
    printf 'ci-parity --teeth: FAIL — T19b: the same host file read alone must be UNMEASURED, which is what proves T19a counted across the boundary; got rc=%s\n%s\n' "$rc19" "$out19" >&2
    teeth_fail=1
  fi
  # T19e - a fresh checkout has no host file at all, and the container's still counts.
  rc19=0
  out19="$(env A2A_VERIFY_TELEMETRY="$d19/absent.jsonl" bash "$ROOT/scripts/ci-parity.sh" \
    --phases 0 "the fixture" "$d19/container.jsonl:0" 2>&1)" || rc19=$?
  if [ "$rc19" -ne 0 ] || ! grep -qF 'executed 3 verify phase(s)' <<<"$out19"; then
    printf 'ci-parity --teeth: FAIL - T19e: an absent host file must not hide the container phases; wanted 3, got rc=%s\n%s\n' "$rc19" "$out19" >&2
    teeth_fail=1
  fi
  # CODE only. A structural assertion that reads the prose above the code will
  # trip on the comment explaining the very shape it forbids — which is exactly
  # what T19d did on its first run, against the comment naming `-eq 0` as the
  # thing not to do.
  body19="$(awk '/^write_receipt\(\) \{/,/^\}/' "$ROOT/scripts/ci-parity.sh" | grep -v '^[[:space:]]*#')"
  if grep -q 'VERIFY_TELEMETRY' <<<"$body19"; then
    printf 'ci-parity --teeth: FAIL — T19c: write_receipt reads the telemetry again. The count has ONE producer (telemetry_report) and is passed in; a second reading here is exactly how the receipt came to claim 0 over 71.\n' >&2
    teeth_fail=1
  fi
  # T19d, also structural and said so: `[ "$n" -eq 0 ]` exits 2 on a
  # non-integer, so an arithmetic guard lets a non-numeric count through and
  # writes `"verify_phases": abc,` — invalid JSON the publisher's own
  # `grep '"verdict": "pass"'` still accepts. The guard must be a NUMERIC test.
  if grep -qE '\$phases" -eq 0|\$3" -eq 0' <<<"$body19"; then
    printf 'ci-parity --teeth: FAIL — T19d: the receipt count is guarded arithmetically. `[ "$n" -eq 0 ]` exits 2 on a non-integer and the refusal is skipped; use a numeric case pattern so a non-numeric count refuses instead of producing invalid JSON.\n' >&2
    teeth_fail=1
  fi
  if [ "$teeth_fail" -eq 0 ]; then
    printf 'ci-parity --teeth: T19 — the receipt records the composed count; a container-only run counts 3, the host file alone is UNMEASURED, the writer does not count again, and the count is guarded numerically rather than arithmetically\n'
  fi
  rm -rf "$d19"

  # --- T20: AN EXCUSE MUST NAME WHAT IT EXCUSES. -------------------------
  #
  # The gitleaks arm used to end in three bare globs — *"curl"*, *"tar "*,
  # *"sha256sum"* — so ANY command containing those substrings was excused
  # under a reason naming gitleaks. The golangci-lint installer, which no
  # local step runs, was reported as "installs the pinned gitleaks binary".
  # This audit is the declared SSOT for what CI runs and it was answering with
  # a claim it had not checked.
  #
  # Both directions, because a one-sided tooth cannot tell a narrow arm from a
  # deleted one: a real gitleaks command must still BE excused.
  local gl_reason foreign_reason
  gl_reason="$(excused_reason 'gitleaks version' || true)"
  case "$gl_reason" in
    *"pinned gitleaks binary"*) ;;
    *)
      printf 'ci-parity --teeth: FAIL — T20: narrowing removed the gitleaks excuse itself; a real gitleaks install command is now UNCOVERED (got %q)\n' "$gl_reason" >&2
      teeth_fail=1 ;;
  esac
  for foreign in \
    'curl -fsSL https://example.invalid/some-other-tool.tgz -o t.tgz' \
    'tar -xzf some-other-tool.tgz' \
    'sha256sum --check --strict other.txt'
  do
    foreign_reason="$(excused_reason "$foreign" || true)"
    case "$foreign_reason" in
      *"pinned gitleaks binary"*)
        printf 'ci-parity --teeth: FAIL — T20: %q is excused as a gitleaks install. An excuse that matches a command it does not name is how a step nothing runs reports as covered.\n' "$foreign" >&2
        teeth_fail=1 ;;
    esac
  done

  # --- T21: A COMMENT IS NOT COVERAGE. -----------------------------------
  #
  # Coverage is a substring grep against the EXECUTES block, and that block is
  # 220 lines of which 138 are prose. A command merely NAMED in a comment
  # registered as run. The haystack must therefore carry no comment lines —
  # and must still carry the real ones, or the tooth would pass against an
  # empty string.
  local haystack
  haystack="$(executes_haystack)"
  if [ -z "$haystack" ]; then
    printf 'ci-parity --teeth: FAIL — T21: the coverage haystack is EMPTY; every command would read as uncovered\n' >&2
    teeth_fail=1
  fi
  if grep -qE '^[[:space:]]*#' <<<"$haystack"; then
    printf 'ci-parity --teeth: FAIL — T21: the coverage haystack still contains comment lines; a command named in prose counts as executed\n' >&2
    teeth_fail=1
  fi
  if ! grep -q 'run_step' <<<"$haystack"; then
    printf 'ci-parity --teeth: FAIL — T21: the coverage haystack carries no run_step line; stripping comments removed the claim itself\n' >&2
    teeth_fail=1
  fi


  # ── T22-T25 — PHASE 0, THE FAST STATIC PASS (release-cost-2026-08 P1) ──────
  #
  # A fixture root exists so these can be watched failing without breaking the
  # real repository. Logic comes from THIS checkout; only the content is
  # fabricated — a tooth that ran a copy of the gate it wrote itself would
  # prove nothing about what a release does.
  local fpd
  fpd="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-fastpass.XXXXXX")"
  mkdir -p "$fpd/releasenotes" "$fpd/.github/workflows" "$fpd/space-template"
  printf 'on:\n  workflow_call:\n    inputs:\n      a2a-ref:\n        type: string\n        default: "v0.99.0"\n' \
    >"$fpd/.github/workflows/a2a-validate-reusable.yml"
  printf 'min_binary_version: "0.98.0"\n' >"$fpd/space-template/space.yaml"

  # T22 — THE SENTINEL IS REFUSED BEFORE ANYTHING EXPENSIVE STARTS, and this is
  # the exact tree that cost a whole composed run on 2026-08-22: notes authored
  # ahead of the tag, the provisional `released: unreleased` never corrected at
  # step 1, discovered by release-preflight at step 6 after the container had
  # already judged 24 minutes' worth of a tree that could not ship.
  # The refusal must NAME THE RUNBOOK STEP (AC-2) and must say the container
  # was never started — an operator reading "FAIL" alone cannot tell whether
  # the expensive half ran.
  local out22 rc22=0
  printf 'schema: release-notes/v1\nversion: "0.99.0"\nreleased: unreleased\nheadline: fixture\n' \
    >"$fpd/releasenotes/0.99.0.yaml"
  out22="$(bash "$ROOT/scripts/ci-parity.sh" --fast-pass "$fpd" 2>&1)" || rc22=$?
  if [ "$rc22" -eq 0 ] \
    || ! grep -qF "released: unreleased" <<<"$out22" \
    || ! grep -qF "docs/runbooks/release-public.md Phase 1 step 1" <<<"$out22" \
    || ! grep -qiF "the container was never started" <<<"$out22"; then
    printf 'ci-parity --teeth: FAIL — T22: a tree carrying the pre-tag sentinel must be refused by the fast pass, naming the runbook step and saying the container never ran; got rc=%s\n%s\n' "$rc22" "$out22" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T22 — the pre-tag sentinel is refused in phase 0, naming runbook step 1, with the container never started\n'
  fi

  # T23 — AND T22 IS NOT VACUOUS. The same fixture with a real, quoted date
  # gets PAST the three static assertions. Without this, "refused" could mean
  # "any fixture is refused" and the sentinel would have nothing to do with it.
  local out23 rc23=0
  printf 'schema: release-notes/v1\nversion: "0.99.0"\nreleased: "2026-08-23"\nheadline: fixture\n' \
    >"$fpd/releasenotes/0.99.0.yaml"
  out23="$(bash "$ROOT/scripts/ci-parity.sh" --fast-pass "$fpd" 2>&1)" || rc23=$?
  if grep -qF "released: unreleased" <<<"$out23" \
    || ! grep -qF "the three static release-preflight assertions OK" <<<"$out23"; then
    printf 'ci-parity --teeth: FAIL — T23: a dated fixture must pass the three static assertions, or T22 proved nothing about the sentinel; got rc=%s\n%s\n' "$rc23" "$out23" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T23 — the same fixture with a real date passes the static trio, so T22 is about the sentinel and not about being a fixture\n'
  fi

  # T24 — THE VERSION BEING CUT IS DERIVED BY SEMVER, NOT BY STRING ORDER.
  # This repository has already paid for that distinction once, at v0.19.10:
  # a lookup that sorted lexically read `0.19.9` as newer than `0.19.10`. The
  # fast pass names the version in every message it prints and asks every
  # member about it, so getting this wrong would judge the wrong release while
  # looking entirely healthy.
  local out24 got24
  printf 'schema: release-notes/v1\nversion: "0.99.9"\nreleased: unreleased\nheadline: fixture\n' \
    >"$fpd/releasenotes/0.99.9.yaml"
  printf 'schema: release-notes/v1\nversion: "0.99.10"\nreleased: unreleased\nheadline: fixture\n' \
    >"$fpd/releasenotes/0.99.10.yaml"
  out24="$(bash "$ROOT/scripts/ci-parity.sh" --fast-pass "$fpd" 2>&1)" || true
  got24="$(printf '%s\n' "$out24" | sed -n 's/.*the cut commit for v\([0-9.]*\).*/\1/p' | sed -n '1p')"
  if [ "$got24" != "0.99.10" ]; then
    printf 'ci-parity --teeth: FAIL — T24: the version being cut must be the highest by semver; wanted 0.99.10, got %s\n%s\n' "${got24:-<none>}" "$out24" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T24 — the version being cut is derived by semver order, so 0.99.10 outranks 0.99.9\n'
  fi
  rm -rf "$fpd"

  # T25 — THE PASS CANNOT TURN A RED VERDICT GREEN, AND THIS IS THE TOOTH THAT
  # SAYS SO (spec 01 AC-4, epic AC-6).
  #
  # Spec §6 asked for a tooth proving the fast pass is "a PREFIX, never a
  # substitute". That framing does not survive contact with the ground and the
  # honest tooth is a different one — see the spec's §11 amendment. The pass is
  # a SUPERSET of the container on three axes (the release-preflight trio,
  # which the container never runs) and a subset on the rest, so containment
  # cannot be asserted in either direction.
  #
  # What IS assertable, and is the property that actually matters, is
  # structural: inside `release_gate`, `fast_pass` is called BEFORE the
  # container step, and its ONLY failure arm returns. It therefore has exactly
  # two outcomes — refuse, or fall through to phase 1 unchanged — and no path
  # by which it reaches `write_receipt` or makes this function succeed on its
  # own. Read out of the function's own source, so an edit that reorders the
  # phases or lets the refusal fall through reds here.
  #
  # THE DIRTY-TREE CHECK IS READ TOO, and it is not decoration. Two members —
  # `release-notes-freshness-check` and `check-release-record` — can be correctly red
  # on a tree whose notes file is authored but not yet committed, and the spec
  # rejected both as members for exactly that reason. They are members here
  # because that state cannot REACH this pass: `release_gate` refuses a dirty
  # tree two checks earlier, so by the time phase 0 runs, the working tree is
  # the tree the receipt will name. Move the dirty check below the fast pass
  # and the spec's original objection becomes true again — so this tooth reds.
  local body25 line_dirty line_fast line_container line_receipt
  body25="$(awk '/^release_gate\(\)/{f=1} f{print} f && /^}/{exit}' "$ROOT/scripts/ci-parity.sh")"
  line_dirty="$(printf '%s\n' "$body25" | grep -n 'the working tree has staged, worktree or untracked changes' | sed -n '1p' | cut -d: -f1)"
  line_fast="$(printf '%s\n' "$body25" | grep -n 'if ! fast_pass "\$ROOT"; then' | sed -n '1p' | cut -d: -f1)"
  line_container="$(printf '%s\n' "$body25" | grep -n 'release gate phase 1 — container suite' | sed -n '1p' | cut -d: -f1)"
  line_receipt="$(printf '%s\n' "$body25" | grep -n 'write_receipt' | sed -n '1p' | cut -d: -f1)"
  if [ -z "$line_dirty" ] || [ -z "$line_fast" ] || [ -z "$line_container" ] || [ -z "$line_receipt" ]; then
    printf 'ci-parity --teeth: FAIL — T25: release_gate no longer contains one of the four anchors this tooth reads (dirty=%s fast_pass=%s container=%s write_receipt=%s); the ordering guarantee is unproven\n' \
      "${line_dirty:-<none>}" "${line_fast:-<none>}" "${line_container:-<none>}" "${line_receipt:-<none>}" >&2
    teeth_fail=1
  elif [ "$line_dirty" -ge "$line_fast" ]; then
    printf 'ci-parity --teeth: FAIL — T25: the dirty-tree refusal must come BEFORE the fast pass, or two of its members judge a working tree the receipt will never name; got dirty at %s, fast_pass at %s\n' \
      "$line_dirty" "$line_fast" >&2
    teeth_fail=1
  elif [ "$line_fast" -ge "$line_container" ] || [ "$line_fast" -ge "$line_receipt" ]; then
    printf 'ci-parity --teeth: FAIL — T25: the fast pass must be dispatched BEFORE the container and before any receipt is written; got fast_pass at %s, container at %s, write_receipt at %s\n' \
      "$line_fast" "$line_container" "$line_receipt" >&2
    teeth_fail=1
  elif ! grep -qE '^[[:space:]]*return 1[[:space:]]*$' <<<"$(awk -v n="$line_fast" 'NR==n+1' <<<"$body25")"; then
    printf 'ci-parity --teeth: FAIL — T25: the fast pass'"'"'s failure arm must RETURN; anything else lets a refused tree fall through into the container and on to a receipt\n' >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T25 — dirty-tree refusal, then the fast pass, then the container: the pass judges the tree the receipt will name, and its refusal returns rather than falling through\n'
  fi
  # T26 — THE PROJECTION IS A MEMBER AGAIN (R-1 / D-041, release-speed P6).
  # The local release-check is the one judge; promotion reads no CI verdict. Two
  # halves, because each alone misses a defect: the member list must carry
  # `make projection-check` exactly once and no separate `check-projection
  # --template-only` (#once-per-gate: `make projection-check` runs the rehearsal
  # first), and the runbook audit must accept a step naming `make projection-check`
  # while still refusing an unknown release step (the guard against a loosened
  # audit).
  local members26 out26 rc26=0 d26
  members26="$(list_members)"
  if ! grep -qE '(^|[[:space:]])make projection-check$' <<<"$members26"; then
    printf 'ci-parity --teeth: FAIL — T26: the suite must run make projection-check (R-1 / D-041: the local release-check is the one judge); members were:\n%s\n' "$members26" >&2
    teeth_fail=1
  elif grep -qF 'check-projection --template-only' <<<"$members26"; then
    printf 'ci-parity --teeth: FAIL — T26: a separate check-projection --template-only member runs the rehearsal twice (R-1 / D-041; make projection-check runs it first)\n' >&2
    teeth_fail=1
  else
    d26="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
    cat > "$d26/projection.md" <<'T26EOF'
### Phase 1 — prepare

1. **`make projection-check`** — a step the composed gate executes.
T26EOF
    cat > "$d26/unknown.md" <<'T26EOF'
### Phase 1 — prepare

1. **`make no-such-release-gate`** — a step no member covers.
T26EOF
    out26="$(bash "$ROOT/scripts/ci-parity.sh" --audit-runbook "$d26/projection.md" 2>&1)" || rc26=$?
    local outu26 rcu26=0
    outu26="$(bash "$ROOT/scripts/ci-parity.sh" --audit-runbook "$d26/unknown.md" 2>&1)" || rcu26=$?
    rm -rf "$d26"
    if [ "$rc26" -ne 0 ] || ! grep -qF 'an EXECUTES member of the composed suite' <<<"$out26"; then
      printf 'ci-parity --teeth: FAIL — T26: a runbook step naming make projection-check must pass as an EXECUTES member (R-1 / D-041). Got rc=%s\n%s\n' "$rc26" "$out26" >&2
      teeth_fail=1
    elif [ "$rcu26" -eq 0 ] || ! grep -qF 'the composed release gate runs nothing that covers it' <<<"$outu26"; then
      printf 'ci-parity --teeth: FAIL — T26: a step naming make no-such-release-gate must still red; the audit was loosened. Got rc=%s\n%s\n' "$rcu26" "$outu26" >&2
      teeth_fail=1
    else
      printf 'ci-parity --teeth: T26 — the suite carries make projection-check once (R-1 / D-041), a step naming it passes as an EXECUTES member, and an unknown step is still refused by name\n'
    fi
  fi

  # T27 — THE PHASE WINDOW SURVIVES THE TRIM. A file whose oldest lines were
  # pushed out after the run started must still report the run's own records.
  # The fixture is the saturated shape itself: three old records, a cutoff,
  # two new ones, then trimmed back to three lines the way verify.sh trims at
  # TELEMETRY_LIMIT. A line-offset window (3) reads past the end and counts
  # zero; the time window counts 2. One old record survives the trim and must
  # NOT be counted, which is what keeps the window from reading everything.
  local d27 out27 rc27=0
  d27="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  cat > "$d27/full.jsonl" <<'EOF'
{"gate":"go-test","verdict":"pass","duration_ms":1,"mode":"full","at":"2026-08-21T00:00:00Z"}
{"gate":"logic-e2e","verdict":"pass","duration_ms":1,"mode":"full","at":"2026-08-21T00:00:01Z"}
{"gate":"go-test","verdict":"pass","duration_ms":1,"mode":"lane","at":"2026-08-21T00:00:02Z"}
{"gate":"go-test","verdict":"pass","duration_ms":1,"mode":"full","at":"2026-08-23T00:00:00Z"}
{"gate":"logic-e2e","verdict":"pass","duration_ms":1,"mode":"full","at":"2026-08-23T00:00:01Z"}
EOF
  tail -n 3 "$d27/full.jsonl" > "$d27/trimmed.jsonl"
  out27="$(env A2A_VERIFY_TELEMETRY="$d27/trimmed.jsonl" bash "$ROOT/scripts/ci-parity.sh" \
    --phases 20260822T000000Z "the fixture" 2>&1)" || rc27=$?
  rm -rf "$d27"
  if [ "$rc27" -ne 0 ] || ! grep -qF 'executed 2 verify phase(s)' <<<"$out27"; then
    printf 'ci-parity --teeth: FAIL — T27: a run whose file was trimmed after it started must count its own 2 records and not the surviving older one; got rc=%s\n%s\n' "$rc27" "$out27" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T27 — the phase window is a time, so a trimmed telemetry file still counts the run that trimmed it\n'
  fi

  # T28 — EVERY MEMBER LEAVES A ROW, AND A ROW IS NEVER A PHASE (release-speed
  # P7 T1). run_step appends `step:<label>` to the stage sink: pass and fail
  # both, a label with spaces and quotes stays ONE JSON string, and the
  # telemetry file the receipt counts is not touched.
  local d28 rc28=0 rows28 ok28=1
  d28="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  : > "$d28/telemetry.jsonl"
  (
    VERIFY_STAGES="$d28/stages.jsonl"
    run_step 'a member with "quotes" and spaces' true >/dev/null
    run_step 'a failing member' false >/dev/null 2>&1 || true
  ) || rc28=$?
  rows28="$(cat "$d28/stages.jsonl" 2>/dev/null || true)"
  [ "$rc28" -eq 0 ] || ok28=0
  [ "$(printf '%s\n' "$rows28" | grep -c .)" -eq 2 ] || ok28=0
  grep -qF '"gate":"step:a member with \"quotes\" and spaces","verdict":"pass"' <<<"$(sed -n 1p <<<"$rows28")" || ok28=0
  grep -qF '"gate":"step:a failing member","verdict":"fail"' <<<"$(sed -n 2p <<<"$rows28")" || ok28=0
  grep -vqF '"mode":"release-check"' <<<"$rows28" && ok28=0
  grep -qF '"duration_ms":' <<<"$rows28" || ok28=0
  [ ! -s "$d28/telemetry.jsonl" ] || ok28=0
  rm -rf "$d28"
  if [ "$ok28" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL — T28: run_step must append one step:<label> row per member (pass and fail, quotes escaped, mode release-check) to the stage sink and never to telemetry; got rc=%s rows:\n%s\n' "$rc28" "$rows28" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T28 — each member leaves a step: row (pass or fail) in the stage sink, never a counted phase\n'
  fi

  # T29 — THE TRANSCRIPT IS KEPT, ROTATED AT 5, AND A RED RUN KEEPS ITS OWN.
  # Six logs plus the one this run writes: the two oldest go, the receipt beside
  # them is untouched, and the failing command's status is what comes back.
  local d29 rc29=0 n29 i29 ok29=1
  d29="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  for i29 in 1 2 3 4 5 6; do
    : > "$d29/old$i29.log"
    touch -t "20200101000$i29" "$d29/old$i29.log"
  done
  echo '{}' > "$d29/old1.json"
  _t29_red() { echo "transcript line one"; echo "a stderr line" >&2; return 7; }
  release_logged "$d29" newsha _t29_red >/dev/null || rc29=$?
  n29="$(ls -1 "$d29"/*.log | wc -l | tr -d ' ')"
  [ "$rc29" -eq 7 ] || ok29=0
  [ "$n29" -eq 5 ] || ok29=0
  [ -f "$d29/newsha.log" ] || ok29=0
  grep -qF 'transcript line one' "$d29/newsha.log" 2>/dev/null || ok29=0
  grep -qF 'a stderr line' "$d29/newsha.log" 2>/dev/null || ok29=0
  [ ! -e "$d29/old1.log" ] && [ ! -e "$d29/old2.log" ] || ok29=0
  [ -e "$d29/old3.log" ] || ok29=0
  [ -f "$d29/old1.json" ] || ok29=0
  # errexit survives the tee: release_gate was written under `set -e`, and a
  # pipeline member would otherwise inherit the +e that reads PIPESTATUS.
  local rc29e=0
  _t29_errexit() { false; echo "ran past a failure"; }
  # NOT under `||`: bash ignores `set -e` for everything a `||` list runs, a
  # nested `set -e` included, so that form could never see the difference.
  set +e
  ( release_logged "$d29" errsha _t29_errexit >/dev/null )
  rc29e=$?
  set -e
  [ "$rc29e" -ne 0 ] || ok29=0
  ! grep -qF 'ran past a failure' "$d29/errsha.log" 2>/dev/null || ok29=0
  rm -rf "$d29"
  unset -f _t29_red _t29_errexit
  if [ "$ok29" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL — T29: release_logged must keep a red run'"'"'s transcript (stdout and stderr), return the command'"'"'s own status (7), keep the newest 5 logs only, leave receipts alone and keep errexit on inside the tee; got rc=%s logs=%s errexit-rc=%s\n' "$rc29" "$n29" "$rc29e" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T29 — the transcript is kept (red runs too), rotated at 5, receipts untouched\n'
  fi

  # T30 — `make vuln-scan` IS NOT A MEMBER, AND ITS ONE EXCUSE IS WHAT KEEPS THE
  # AUDIT GREEN (release-speed P7 T4). govulncheck.yml runs it, so the audit
  # asks; release-preflight (runbook step 6) answers. The real corpus must audit
  # clean, the member list must not name it, and the excuse must name step 6.
  local out30 rc30=0 ok30=1 members30
  out30="$(bash "$ROOT/scripts/ci-parity.sh" --audit 2>&1)" || rc30=$?
  [ "$rc30" -eq 0 ] || ok30=0
  grep -qF 'excused — make vuln-scan' <<<"$out30" || ok30=0
  members30="$(list_members)"
  case "$members30" in *'make vuln-scan'*) ok30=0 ;; esac
  grep -qF 'release-preflight' <<<"$(excused_reason 'make vuln-scan')" || ok30=0
  if [ "$ok30" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL — T30: make vuln-scan must be absent from suite_members and excused by name (release-preflight) while the audit stays green; got rc=%s\n%s\n' "$rc30" "$out30" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T30 — make vuln-scan (a release-preflight step) is not a member, and the audit says so by name\n'
  fi

  # T31..T36 - THE CARRY (release-speed P8). Every case drives the real CLI
  # (`--carry-plan`) over a throwaway repository and receipt directory, so what is
  # proved is what `make release-carry-check` runs first.
  local d31 base31 out31 rc31 ok31 head31 here31
  d31="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  here31="$ROOT/scripts/ci-parity.sh"
  mkdir -p "$d31/repo/scripts/lib" "$d31/repo/internal/widget" "$d31/repo/releasenotes" "$d31/repo/docs" "$d31/rcpt"
  git -C "$d31/repo" init -q -b main
  git -C "$d31/repo" config user.email teethexample.invalid
  git -C "$d31/repo" config user.name "carry teeth"
  printf '%s\n' 'docs/' > "$d31/repo/scripts/lib/strip-set.txt"
  printf '%s\n' 'package widget' > "$d31/repo/internal/widget/widget.go"
  printf '%s\n' 'version: "0.1.0"' > "$d31/repo/releasenotes/0.1.0.yaml"
  printf '%s\n' 'private' > "$d31/repo/docs/notes.md"
  git -C "$d31/repo" add -A
  git -C "$d31/repo" commit -q -m 'chore: seed release'
  base31="$(git -C "$d31/repo" rev-parse HEAD)"
  printf '{ "sha": "%s", "verdict": "pass", "verify_phases": 71 }\n' "$base31" > "$d31/rcpt/$base31.json"
  _t31() { # runs the CLI; sets out31/rc31
    rc31=0
    out31="$(bash "$here31" --carry-plan "$d31/repo" "$d31/rcpt" 2>&1)" || rc31=$?
  }

  # T31 - a docs-only delta carries, and the base is the receipted ancestor.
  printf '%s\n' 'more private' >> "$d31/repo/docs/notes.md"
  git -C "$d31/repo" commit -q -am 'docs: private-only delta'
  _t31
  ok31=1
  [ "$rc31" -eq 0 ] || ok31=0
  grep -qF "base $base31 tree " <<<"$out31" || ok31=0
  if [ "$ok31" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL - T31: a docs-only delta over a receipted base must carry (rc 0, naming the base); got rc=%s\n%s\n' "$rc31" "$out31" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T31 - a docs-only delta carries and names its receipted base\n'
  fi

  # T32 first needs the carried history, so it is staged here: a `fix:` that
  # touches product code and is then undone leaves the tree IDENTICAL, which
  # is the delta no tree comparison can see. The carry's plan lets it through;
  # only a gate that reads commit subjects can refuse it.
  printf '%s\n' 'package widget' 'const Fixed = true' > "$d31/repo/internal/widget/widget.go"
  git -C "$d31/repo" commit -q -am 'fix(widget): close visible defect'
  printf '%s\n' 'package widget' > "$d31/repo/internal/widget/widget.go"
  git -C "$d31/repo" commit -q -am 'chore(widget): undo'
  _t31
  local rn31 rnrc31=0 gates31 ok36=1
  rn31="$(ROOT="$d31/repo" bash "$ROOT/scripts/check-release-notes-freshness.sh" _internal-check 2>&1)" || rnrc31=$?
  gates31="$(make --no-print-directory -s -C "$ROOT" repo-gates-list 2>/dev/null || true)"
  [ "$rc31" -eq 0 ] || ok36=0
  [ "$rnrc31" -ne 0 ] || ok36=0
  grep -qF 'fix(widget): close visible defect' <<<"$rn31" || ok36=0
  grep -qxF 'make validators-check' <<<"$(carry_members)" || ok36=0
  for g31 in release-notes-freshness-check release-note-detect-check feature-lint; do
    grep -qxF "$g31" <<<"$(tr ' ' '\n' <<<"$gates31")" || ok36=0
  done
  if [ "$ok36" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL - T32: an identical tree behind a post-notes fix: commit must pass the identity plan (rc %s), RED release-notes-freshness naming the commit (rc %s), and the carry must run make validators-check with the three history gates in REPO_GATES\n%s\n%s\n' "$rc31" "$rnrc31" "$out31" "$rn31" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T32 - a post-notes fix: behind an identical tree passes the identity but reds release-notes-freshness, and the carry runs validators-check, which holds the three history gates\n'
  fi

  # T33 - the nearest receipt is a carry: the walk passes over it.
  head31="$(git -C "$d31/repo" rev-parse HEAD)"
  printf '{ "schema": "a2ahub.release-gate.carry/v1", "verdict": "pass", "base": "%s", "verify_phases": 9 }\n' "$base31" > "$d31/rcpt/$head31.carry.json"
  printf '%s\n' 'private again' >> "$d31/repo/docs/notes.md"
  git -C "$d31/repo" commit -q -am 'docs: another private-only delta'
  _t31
  ok31=1
  [ "$rc31" -eq 0 ] || ok31=0
  grep -qF "base $base31 tree " <<<"$out31" || ok31=0
  if [ "$ok31" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL - T33: a carry receipt nearer than the full one must be walked past, never used as the base; got rc=%s\n%s\n' "$rc31" "$out31" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T33 - a carry receipt is never a base; the walk reaches the full receipt behind it\n'
  fi

  # T34 - one byte in internal/ is refused, naming the path and the full gate.
  printf '%s\n' '// one byte' >> "$d31/repo/internal/widget/widget.go"
  git -C "$d31/repo" commit -q -am 'docs: but one shipped byte moved'
  _t31
  ok31=1
  [ "$rc31" -eq 1 ] || ok31=0
  grep -qF 'internal/widget/widget.go' <<<"$out31" || ok31=0
  grep -qF 'make release-check' <<<"$out31" || ok31=0
  if [ "$ok31" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL - T34: a changed shipped byte must be refused (rc 1), naming the path and "make release-check"; got rc=%s\n%s\n' "$rc31" "$out31" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T34 - one byte under internal/ is refused, naming the path and sending the operator to release-check\n'
  fi
  git -C "$d31/repo" reset -q --hard HEAD~1

  # T35 - a strip-set.txt change always differs (each commit's own list is read).
  printf '%s\n' 'docs/' 'internal/widget/' > "$d31/repo/scripts/lib/strip-set.txt"
  git -C "$d31/repo" commit -q -am 'chore: strip a directory'
  _t31
  ok31=1
  [ "$rc31" -eq 1 ] || ok31=0
  grep -qF 'scripts/lib/strip-set.txt' <<<"$out31" || ok31=0
  if [ "$ok31" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL - T35: a strip-set.txt change must be refused, naming the file; got rc=%s\n%s\n' "$rc31" "$out31" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T35 - a strip-set.txt change is a shipped-byte change and is refused\n'
  fi

  # T36 - no full receipt anywhere in the ancestry.
  rm -f "$d31/rcpt/$base31.json"
  _t31
  ok31=1
  [ "$rc31" -eq 1 ] || ok31=0
  grep -qF 'nothing to carry' <<<"$out31" || ok31=0
  if [ "$ok31" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL - T36: no full receipt in the ancestry must be refused ("nothing to carry"); got rc=%s\n%s\n' "$rc31" "$out31" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T36 - an ancestry with no full receipt is refused, never carried from a carry\n'
  fi
  rm -rf "$d31"

  # T37 — A HOST MEMBER'S RED REACHES THE VERDICT. Phase 2 printed OK and earned a
  # receipt over a failed notifier test on 2026-10-30. Each row stubs the members
  # and calls the real functions: quality, delta, wanted status.
  local d37 row37 ok37=1 got37 quality37 delta37 want37
  d37="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  mkdir -p "$d37/bin"
  printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/npm.argv"\nexit "${STUB_NPM_RC:-0}"\n' "$d37" >"$d37/bin/npm"
  chmod +x "$d37/bin/npm"
  # The same npm with and without a devkit beside it. The second PATH is closed,
  # so the host's own devkit cannot answer for it.
  mkdir -p "$d37/devkit"
  printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/devkit.argv"\nwhile [ "$1" != "--" ]; do shift; done\nshift\nexec "$@"\n' "$d37" >"$d37/devkit/devkit"
  chmod +x "$d37/devkit/devkit"
  local path37
  for path37 in "$d37/devkit:$d37/bin:$PATH" "$d37/bin:/usr/bin:/bin"; do
    rm -f "$d37/npm.argv" "$d37/devkit.argv"
    for row37 in "0 0 0" "1 0 1" "0 1 1" "0 3 3" "1 3 1"; do
      read -r quality37 delta37 want37 <<<"$row37"
      got37=0
      (
        VERIFY_STAGES="$d37/stages.jsonl"
        PATH="$path37"
        export STUB_NPM_RC="$quality37"
        macos_delta() { return "$delta37"; }
        release_phase_two
      ) >/dev/null 2>&1 || got37=$?
      [ "$got37" -eq "$want37" ] || ok37=0
    done
    grep -qxF -- '--prefix web run check:quality:host' "$d37/npm.argv" || ok37=0
    case "$path37" in
      "$d37/devkit:"*) grep -qxF 'browser run --timeout 1800 -- env CI=true npm --prefix web run check:quality:host' "$d37/devkit.argv" || ok37=0 ;;
      *) [ ! -e "$d37/devkit.argv" ] || ok37=0 ;;
    esac
  done
  # The real macos_delta over the shape that shipped: test.sh red, packaging green.
  got37=0
  (
    VERIFY_STAGES="$d37/stages.jsonl"
    uname() { printf 'Darwin\n'; }
    swift() { return 0; }
    notifier_developer_dir() { printf '%s\n' "$d37"; }
    bash() { case "$1" in *test.sh) return 1 ;; *) return 0 ;; esac; }
    macos_delta
  ) >/dev/null 2>&1 || got37=$?
  [ "$got37" -eq 1 ] || ok37=0
  # The toolchain: Command Line Tools resolve to Xcode, a named directory stands, and
  # with no Xcode at all there is nothing to name.
  [ "$(DEVELOPER_DIR=/x/CommandLineTools notifier_developer_dir "$d37")" = "$d37" ] || ok37=0
  [ "$(DEVELOPER_DIR=/x/Xcode-beta.app notifier_developer_dir "$d37")" = "/x/Xcode-beta.app" ] || ok37=0
  DEVELOPER_DIR=/x/CommandLineTools notifier_developer_dir "$d37/absent" >/dev/null 2>&1 && ok37=0
  rm -rf "$d37"
  if [ "$ok37" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL — T37: a failed host member must redden phase 2 whichever member it is, and UNMEASURED must stay its own status\n' >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T37 — a failed host member reddens phase 2 whichever member it is\n'
  fi

  # T38 — THE FIRST STEP ROW CLAIMS THE VERIFY ROOT, AND ONLY AN EMPTY ONE. A row
  # written with no marker made verify.sh refuse the whole ship gate on any fresh
  # checkout. The marker must be verify.sh's own bytes, and a foreign root stays
  # untouched.
  local d38 ok38=1 root38 sink38
  d38="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  root38="$(cd "$d38" && pwd -P)"
  sink38="$root38/.a2a/cache/verify"
  (
    ROOT="$root38"
    VERIFY_STAGES="$sink38/stages.jsonl"
    _step_row 'first row' pass 1
  ) >/dev/null 2>&1 || ok38=0
  [ "$(cat "$sink38/.a2ahub-verify-cache-v1" 2>/dev/null)" = "$(verify_cache_marker "$root38")" ] || ok38=0
  grep -qF '"gate":"step:first row"' "$sink38/stages.jsonl" 2>/dev/null || ok38=0
  rm -rf "$sink38"
  mkdir -p "$sink38"
  : >"$sink38/foreign"
  (
    ROOT="$root38"
    VERIFY_STAGES="$sink38/stages.jsonl"
    _step_row 'second row' pass 1
  ) >/dev/null 2>&1 || ok38=0
  [ ! -e "$sink38/stages.jsonl" ] || ok38=0
  [ ! -e "$sink38/.a2ahub-verify-cache-v1" ] || ok38=0
  rm -rf "$d38"
  if [ "$ok38" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL — T38: the first step row must write verify.sh'"'"'s marker on an empty root and touch nothing on a foreign one\n' >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T38 — the first step row claims an empty verify root and leaves a foreign one alone\n'
  fi

  # T39 — A FRESH CHECKOUT CAN START THE CONTAINER. ci-parity-docker.sh claims its
  # bind as /work before docker runs, with a stubbed docker over a throwaway repo:
  # the mountpoint docker creates in that bind must never meet an unclaimed root.
  local d39 ok39=1
  d39="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  mkdir -p "$d39/repo/scripts/lib" "$d39/bin"
  cp "$ROOT/scripts/ci-parity-docker.sh" "$d39/repo/scripts/"
  cp "$ROOT/scripts/lib/gate-lib.sh" "$d39/repo/scripts/lib/"
  # The script derives its image's pins from these before it reaches the bind.
  mkdir -p "$d39/repo/.github" "$d39/repo/web"
  cp "$ROOT/go.mod" "$d39/repo/"
  cp -R "$ROOT/.github/workflows" "$d39/repo/.github/"
  cp "$ROOT/web/package-lock.json" "$d39/repo/web/"
  git -C "$d39/repo" init -q
  printf '#!/bin/sh\nprintf "%%s\\n" "$*" >>"%s/argv"\ncase "$*" in *inspect*) exit 1 ;; esac\nexit 0\n' "$d39" >"$d39/bin/docker"
  chmod +x "$d39/bin/docker"
  (cd "$d39/repo" && PATH="$d39/bin:$PATH" bash scripts/ci-parity-docker.sh true) >/dev/null 2>&1 || ok39=0
  [ "$(cat "$d39/repo/.a2a/cache/parity-container/.a2ahub-verify-cache-v1" 2>/dev/null)" = "$(verify_cache_marker /work)" ] || ok39=0
  # T40 — the same stubbed run: without the shared-memory size, Lighthouse cannot
  # load a page in the container and a web diff reds the everyday lane.
  local ok40=1
  grep -E '^run .*--shm-size=' "$d39/argv" >/dev/null 2>&1 || ok40=0
  if [ "$ok39" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL — T39: ci-parity-docker.sh must write the verify marker for /work into its bind before docker runs\n' >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T39 — the container bind is claimed before docker can create a mountpoint in it\n'
  fi
  if [ "$ok40" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL — T40: ci-parity-docker.sh must give the container a shared-memory size, or Lighthouse cannot load a page\n' >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T40 — the container gets the shared-memory size Lighthouse needs\n'
  fi

  # T41-T43 — PHASE 2 RUNS BESIDE PHASE 1 (release-speed P10). Each drives the
  # real release_gate, through release_logged as `--release` does (so errexit is
  # on, as in a real run), over a throwaway clean repo: docker, the fast pass and
  # the member listings stubbed; phase 1 is a stub ci-parity-docker.sh that waits
  # (bounded) for phase 2 to have started; phase 2 is the real release_phase_two
  # over a stubbed host_only.
  local d41 rc41 out41 ok41=1 ok42=1 ok43=1 n41 p1line41 p2line41 rg43 i43 p2sleep43 p1pid43
  d41="$(mktemp -d "${TMPDIR:-/tmp}/ci-parity-teeth.XXXXXX")"
  mkdir -p "$d41/repo/scripts" "$d41/bin" "$d41/rcpt" "$d41/tmp" "$d41/logs"
  printf '#!/bin/sh\nexit 0\n' >"$d41/bin/docker"
  chmod +x "$d41/bin/docker"
  cat >"$d41/repo/scripts/ci-parity-docker.sh" <<'STUB'
#!/usr/bin/env bash
d="$T41_DIR"
i=0
while [ ! -e "$d/p2.started" ] && [ "$i" -lt 100 ]; do sleep 0.1; i=$((i + 1)); done
[ ! -e "$d/p2.started" ] || : >"$d/overlap"
if [ -n "${T41_HANG:-}" ]; then echo "$$" >"$d/p1.pid"; exec sleep 30; fi
mkdir -p "$T41_ROOT/.a2a/cache/parity-container"
printf '{"gate":"t41","verdict":"pass","duration_ms":1,"mode":"full","at":"%s"}\n' \
  "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$T41_ROOT/.a2a/cache/parity-container/telemetry.jsonl"
echo P1-MARK
exit 0
STUB
  printf '.a2a/\n' >"$d41/repo/.gitignore"
  git -C "$d41/repo" init -q -b main
  git -C "$d41/repo" config user.email teethexample.invalid
  git -C "$d41/repo" config user.name "overlap teeth"
  git -C "$d41/repo" add -A
  git -C "$d41/repo" commit -q -m 'chore: seed'
  _t41_env() { # the overrides every T41-T43 run shares; call inside the run's subshell
    ROOT="$d41/repo"
    RECEIPT_DIR="$d41/rcpt"
    VERIFY_TELEMETRY="$d41/absent.jsonl"
    VERIFY_STAGES="$d41/stages.jsonl"
    PATH="$d41/bin:$PATH"
    TMPDIR="$d41/tmp"
    export T41_DIR="$d41" T41_ROOT="$d41/repo"
    fast_pass() { return 0; }
    list_members() { :; }
    macos_jobs() { :; }
    host_only() {
      printf 'P2-MARK\n'
      : >"$d41/p2.started"
      if [ -n "${T41_HANG:-}" ]; then
        sleep 30 &
        echo "$!" >"$d41/p2.sleep"
        wait
      fi
      return "${T41_P2_RC:-0}"
    }
  }
  _t41() { # $1 = phase 2's status; sets out41 / rc41
    rm -f "$d41/p2.started" "$d41/overlap" "$d41/rcpt/"*.json
    rc41=0
    out41="$(cd "$d41/repo" && (
      _t41_env
      export T41_P2_RC="$1"
      release_logged "$d41/logs" t41 release_gate
    ) 2>&1)" || rc41=$?
  }
  # T41 — the status rules survive the overlap: green writes the receipt, a red
  # phase 2 reds the gate with no receipt, an UNMEASURED one stays UNMEASURED.
  _t41 1
  [ "$rc41" -eq 1 ] || ok41=0
  n41="$(find "$d41/rcpt" -name '*.json' | wc -l | tr -d ' ')"
  [ "$n41" -eq 0 ] || ok41=0
  grep -qF 'RELEASE GATE RED' <<<"$out41" || ok41=0
  grep -qF 'phase 2 failed' <<<"$out41" || ok41=0
  [ -z "$(ls -A "$d41/tmp")" ] || ok41=0
  _t41 3
  [ "$rc41" -eq "$GATE_EXIT_UNMEASURED" ] || ok41=0
  n41="$(find "$d41/rcpt" -name '*.json' | wc -l | tr -d ' ')"
  [ "$n41" -eq 0 ] || ok41=0
  _t41 0
  [ "$rc41" -eq 0 ] || ok41=0
  n41="$(find "$d41/rcpt" -name '*.json' | wc -l | tr -d ' ')"
  [ "$n41" -eq 1 ] || ok41=0
  if [ "$ok41" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL — T41: under the overlap a red phase 2 must red the gate with no receipt, an UNMEASURED one must stay 3, and a green pair must write one; last run rc=%s:\n%s\n' "$rc41" "$out41" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T41 — a red phase 2 still reds the overlapped gate and writes no receipt; UNMEASURED stays UNMEASURED; green writes one\n'
  fi
  # T42 — on that green run: phase 2 had started before phase 1 ended, its
  # output comes after phase 1's in the transcript, and its temp file is gone.
  [ -e "$d41/overlap" ] || ok42=0
  p1line41="$(grep -n '^P1-MARK$' <<<"$out41" | sed -n '1p' | cut -d: -f1)"
  p2line41="$(grep -n '^P2-MARK$' <<<"$out41" | sed -n '1p' | cut -d: -f1)"
  if [ -z "$p1line41" ] || [ -z "$p2line41" ] || [ "$p1line41" -ge "$p2line41" ]; then ok42=0; fi
  grep -qF 'phase 2 ran beside phase 1' <<<"$out41" || ok42=0
  [ -z "$(ls -A "$d41/tmp")" ] || ok42=0
  if [ "$ok42" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL — T42: phase 2 must start before phase 1 ends and print whole after it (P1 at line %s, P2 at line %s), leaving no temp file\n' "${p1line41:-<none>}" "${p2line41:-<none>}" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T42 — phase 2 runs beside phase 1 and its output follows phase 1'"'"'s whole\n'
  fi
  # T43 — a TERM mid-run stops phase 2's whole tree and removes its temp file.
  # A real Ctrl-C reaches the foreground container step too; the stub's pid is
  # signalled to stand in for that process-group delivery.
  rm -f "$d41/p1.pid" "$d41/p2.sleep" "$d41/p2.started" "$d41/rcpt/"*.json
  (
    cd "$d41/repo"
    _t41_env
    export T41_HANG=1
    set -e
    release_gate
  ) >"$d41/abort.out" 2>&1 &
  rg43=$!
  i43=0
  while { [ ! -s "$d41/p1.pid" ] || [ ! -s "$d41/p2.sleep" ]; } && [ "$i43" -lt 100 ]; do sleep 0.1; i43=$((i43 + 1)); done
  p2sleep43="$(cat "$d41/p2.sleep" 2>/dev/null || true)"
  p1pid43="$(cat "$d41/p1.pid" 2>/dev/null || true)"
  kill -TERM "$rg43" 2>/dev/null || true
  # Only a pid the fixture wrote: an empty one must never become `kill 0`, which
  # signals this whole process group, the teeth run included.
  case "$p1pid43" in '' | 0 | *[!0-9]*) ok43=0 ;; *) kill -TERM "$p1pid43" 2>/dev/null || true ;; esac
  i43=0
  wait "$rg43" || i43=$?
  [ "$i43" -eq 143 ] || ok43=0
  [ -n "$p2sleep43" ] || ok43=0
  i43=0
  while [ -n "$p2sleep43" ] && kill -0 "$p2sleep43" 2>/dev/null && [ "$i43" -lt 50 ]; do sleep 0.1; i43=$((i43 + 1)); done
  if [ -n "$p2sleep43" ] && kill -0 "$p2sleep43" 2>/dev/null; then
    ok43=0
    kill -TERM "$p2sleep43" 2>/dev/null || true # reason: our own fixture's sleep, by pid
  fi
  [ -z "$(ls -A "$d41/tmp")" ] || ok43=0
  [ -z "$(find "$d41/rcpt" -name '*.json')" ] || ok43=0
  grep -qF 'phase 2 was STOPPED' "$d41/abort.out" || ok43=0
  # And with stderr already gone, as when Ctrl-C has killed release_logged's tee:
  # the stop must still kill the phase and remove the file, whatever the write does.
  : >"$d41/tmp/ci-parity-phase2.closed"
  printf 'partial\n' >"$d41/tmp/ci-parity-phase2.closed"
  sleep 30 &
  p2sleep43=$!
  (
    set -e
    exec 2>&-
    _PHASE_TWO_LOG="$d41/tmp/ci-parity-phase2.closed"
    _PHASE_TWO_PID="$p2sleep43"
    _phase_two_stop
  ) >/dev/null 2>&1 || true
  [ ! -e "$d41/tmp/ci-parity-phase2.closed" ] || ok43=0
  i43=0
  while kill -0 "$p2sleep43" 2>/dev/null && [ "$i43" -lt 50 ]; do sleep 0.1; i43=$((i43 + 1)); done
  if kill -0 "$p2sleep43" 2>/dev/null; then
    ok43=0
    kill -TERM "$p2sleep43" 2>/dev/null || true # reason: our own fixture's sleep, by pid
  fi
  wait "$p2sleep43" 2>/dev/null || true
  if [ "$ok43" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL — T43: a TERM during the overlap must stop phase 2'"'"'s whole process tree, exit 143 and leave no temp file or receipt:\n%s\n' "$(cat "$d41/abort.out")" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T43 — a signal mid-run stops phase 2'"'"'s whole tree and removes its temp file\n'
  fi
  rm -rf "$d41"

  # T44 - THE IMAGE KEEPS THE KIT'S GO CACHES, never its own (devkit R-356: one central cache
  # standard on every host, CI and the container too). The kit's kit-go.mk fragment exports GOCACHE and
  # GOMODCACHE under ~/.devkit/cache with `:=`, so an ENV of the image's own, or a MAKEFLAGS
  # that forces other paths, would send make's builds to caches the run does not mount. The
  # tooth reads the Dockerfile and fails when it sets either cache or MAKEFLAGS, or when
  # ci-parity-docker.sh stops mounting the two volumes at the kit's paths under the container
  # user's home.
  local df44="$ROOT/scripts/ci-parity.Dockerfile" ok44=1
  ! grep -qE '^ENV[[:space:]]+(GOCACHE|GOMODCACHE|MAKEFLAGS)[= ]' "$df44" || ok44=0
  grep -qF 'a2ahub-parity-gocache:/root/.devkit/cache/go-build ' "$ROOT/scripts/ci-parity-docker.sh" || ok44=0
  grep -qF 'a2ahub-parity-gomod:/root/.devkit/cache/go-mod ' "$ROOT/scripts/ci-parity-docker.sh" || ok44=0
  if [ "$ok44" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL — T44: scripts/ci-parity.Dockerfile must not set ENV GOCACHE, GOMODCACHE or MAKEFLAGS, and ci-parity-docker.sh must mount a2ahub-parity-gocache and a2ahub-parity-gomod at /root/.devkit/cache/go-build and /root/.devkit/cache/go-mod, the paths the go fragment of the kit exports\n' >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T44 — the image sets no Go cache of its own; the volumes sit at the kit'"'"'s paths\n'
  fi

  # T45 - EVERY PARITY VOLUME IS CREATED WITH ITS CLASS (devkit's Docker standard: owner, stack
  # and class on a named volume at creation). T39's throwaway repo, the script run whole over a
  # stubbed docker that logs its argv and fills the label templates of `volume inspect`, so no
  # call reaches a daemon. An absent volume is created with all three labels; one of ours from
  # before the class label is used as it is, with one line naming the removal a person may run;
  # another owner's is refused before any create or run.
  local ok45=1 rc45 out45 n45 spec45
  mkdir -p "$d39/bin45"
  cat >"$d39/bin45/docker" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"$T45_ARGV"
case "$1 $2" in
  'volume inspect')
    [ -n "$T45_OWNER" ] || exit 1 # no owner given: the volume is absent
    out="$4"
    p='{{index .Labels "dev.a2ahub.owner"}}'
    out="${out//"$p"/$T45_OWNER}"
    p='{{index .Labels "dev.a2ahub.class"}}'
    out="${out//"$p"/$T45_CLASS}"
    printf '%s\n' "$out"
    ;;
  'inspect '*) exit 1 ;;
esac
STUB
  chmod +x "$d39/bin45/docker"
  _t45() { # $1 owner ('' = absent), $2 class; sets rc45 / out45 and $d39/argv45
    : >"$d39/argv45"
    rc45=0
    out45="$(cd "$d39/repo" && unset WORK_VOLUME &&
      PATH="$d39/bin45:$PATH" T45_ARGV="$d39/argv45" T45_OWNER="$1" T45_CLASS="$2" \
        bash scripts/ci-parity-docker.sh true 2>&1)" || rc45=$?
  }
  _t45 '' ''
  [ "$rc45" -eq 0 ] || ok45=0
  for spec45 in work:test state:test gocache:dev gomod:dev; do
    grep -qxF "volume create --label dev.a2ahub.owner=a2ahub --label dev.a2ahub.stack=${spec45#*:} --label dev.a2ahub.class=cache a2ahub-parity-${spec45%:*}" "$d39/argv45" || ok45=0
  done
  _t45 a2ahub ''
  [ "$rc45" -eq 0 ] || ok45=0
  for n45 in work state gocache gomod; do
    [ "$(grep -cE "docker volume rm a2ahub-parity-$n45\$" <<<"$out45")" -eq 1 ] || ok45=0
  done
  ! grep -qE '^volume (create|rm) ' "$d39/argv45" || ok45=0
  grep -q '^run .*--name a2ahub-ci-parity ' "$d39/argv45" || ok45=0
  _t45 a2ahub cache
  [ "$rc45" -eq 0 ] || ok45=0
  ! grep -qF 'docker volume rm' <<<"$out45" || ok45=0
  _t45 other ''
  [ "$rc45" -ne 0 ] || ok45=0
  grep -qF 'without the dev.a2ahub.owner=a2ahub label' <<<"$out45" || ok45=0
  ! grep -qE '^(volume (create|rm)|run) ' "$d39/argv45" || ok45=0
  rm -rf "$d39"
  if [ "$ok45" -ne 1 ]; then
    printf 'ci-parity --teeth: FAIL — T45: ci-parity-docker.sh must create each parity volume with the owner, stack and class=cache labels, use one of ours that has no class label (one line naming its docker volume rm, never run) and refuse one of another owner; last run rc=%s:\n%s\n' "$rc45" "$out45" >&2
    teeth_fail=1
  else
    printf 'ci-parity --teeth: T45 — the parity volumes are created with their class; ours without one is kept, another owner'"'"'s is refused\n'
  fi

  if [ "$teeth_fail" -ne 0 ]; then
    printf 'ci-parity --teeth: FAIL\n' >&2
    exit 1
  fi

  printf 'ci-parity --teeth: 45 case(s) green.\n'
}

case "${1:---run}" in
  --audit) if [ -n "${2:-}" ]; then audit_composed "$2"; else audit_composed; fi ;;
  --audit-runbook) audit_runbook "${2:-$RELEASE_RUNBOOK}" ;;
  # --run — the whole of what this machine can run: the audit, the portable
  # suite, and the macOS delta. Correct and complete on darwin. NOT what the
  # container runs; scripts/ci-parity-docker.sh passes `--suite` explicitly for
  # exactly that reason, because a Linux image reaching the macOS phase would
  # refuse — rightly, and pointlessly.
  --run)   audit_composed && execute_all ;;
  # --suite — the userland-portable half, and the container's entry point.
  --suite) audit && suite_members ;;
  # --macos-delta — the host's only honest content, and the one part of CI that
  # nothing ran until 2026-08-21.
  --macos-delta) macos_delta ;;
  # --release — the composed ship gate: container-primary, host-delta, receipt.
  # A real run is teed to .a2a/release-gate/<sha>.log; a rehearsal (or a usage
  # error) executes nothing and keeps nothing.
  --release)
    if [ -n "${2:-}" ]; then
      release_gate "$2"
    else
      release_logged "$RELEASE_LOG_DIR" "$(git -C "$ROOT" rev-parse HEAD)" release_gate
    fi ;;
  # --fast-pass [root] — phase 0 alone, over any tree. The root argument is not
  # a convenience: it is the only way a tooth can watch this refuse without
  # breaking the real repository, and a gate nobody can watch fail is the shape
  # this whole file exists to remove.
  --fast-pass) fast_pass "${2:-$ROOT}" ;;
  # --carry - a receipt carried across commits that change no shipped byte
  # (release-speed P8). --carry-suite is its container entry point, the way
  # --suite is the full gate's; --carry-plan is the identity half alone, over any
  # repository and receipt directory, so a tooth can watch it refuse.
  --carry) release_logged "$RELEASE_LOG_DIR" "$(git -C "$ROOT" rev-parse HEAD)" release_carry ;;
  --carry-suite) carry_suite_members ;;
  --carry-plan) carry_plan "${2:?--carry-plan needs a repository}" "${3:?--carry-plan needs a receipt directory}" ;;
  --macos-jobs) macos_jobs "${2:-.github/workflows}" ;;
  --members) list_members ;;
  # --phases — read back what a run's phases actually were. The composition
  # calls telemetry_report itself; this is the same reading, on demand, for an
  # operator holding a transcript and a question about it.
  --phases) telemetry_report "${2:-0}" "${3:-this run}" "${4:-}" ;;
  --teeth) run_teeth ;;
  *) printf 'usage: %s [--run|--suite|--macos-delta|--release [--dry-run]|--fast-pass [root]|--carry|--carry-suite|--carry-plan <repo> <dir>|--audit [dir]|--audit-runbook [file]|--macos-jobs [dir]|--members|--teeth]\n' "$0" >&2; exit 2 ;;
esac
