# ─────────────────────────────────────────────────────────────────────
# Root Makefile — repo-level tooling (make-ABI)
# ─────────────────────────────────────────────────────────────────────
#
# make check             devkit's LIGHT gate (the seed below): kit gates plus what
#                         config/check-map selects from the changed paths.
# make ceiling-check     THE CEILING — one outer runner owns cache/artifact,
#                         repo gates, then Go gates (gofmt/vet/lint/test).
# make lane-list              PRINT what this diff can reach — every phase whose
#                         declared inputs intersect it, with the reason it was
#                         selected and its measured median. Derived, never
#                         looked up in a table (spec 12).
# make lane-run          RUN that lane. NOT the ceiling: `make ceiling-check` stays the
#                         release gate, and this makes the cheap lane CORRECT,
#                         not the expensive one optional.
# make validators-check  THE STATIC BLOCK — build-cli, gofmt, vet, golangci-lint,
#                         then every repo gate (slow tier last), naming every red
#                         in one run. No tests.
# make classify-check    publish-boundary gate: no private (harness) path tracked.
# make workflow-lint     every GitHub Action `uses:` is SHA-pinned (product gate).
# make readme-lint       README stays compact, current, and linked to deeper docs.
# make feature-lint      docs/features/<slug>/ conforms to the canonical template
#                        (private harness gate — skips cleanly if absent).
# make operational-confidence-check
#                        P0 stable IDs/history/DAG/v1-bytes/package-boundary ratchet.
# make skill-citations-check   every `a2a <verb>` / error code the shipped skill PROSE
#                        cites must exist (private harness gate — skips if absent).
# make harness-check     both harness gates' --teeth self-tests (the gates bite).
# make coverage-test          go test -race with the coveragepolicy SSOT floor (also run by `ceiling-check`).
# make vuln-scan         govulncheck ./... gated by .govulncheck-allow.txt (network; not in `ceiling-check`).
# make live-e2e          THE LIVE TIER — the real binary against a real throwaway
#                         GitHub space (spec 36). Network + two credentials +
#                         immutable public candidate SHA + Actions latency:
#                         NEVER in `ceiling-check`, never a merge gate.
# make logic-e2e          THE LOGIC LANE inner loop — TestLogicMatrix and its
#                         three siblings (spec 09), local bare git repo + an
#                         in-process host stand-in, no credentials, no
#                         network, no candidate. `make ceiling-check` already reaches
#                         these same entry points; this target is the fast
#                         narrower path for iterating on one scenario.
# make install           put a dev `a2a` on your PATH that always runs THIS source tree.
#
# Recipes are POSIX sh — no bashisms — even though the gate scripts they call
# are bash (invoked explicitly via `bash`, never relying on $(SHELL)).
#
# `ceiling-check` also vets the `livee2e`-TAGGED tree, which `go vet ./...` does not
# see: the live tier's scenarios and its runner sit behind //go:build livee2e,
# so a type error there compiles nowhere in `ceiling-check` and surfaces only when
# somebody starts a 2-hour live run. Type-checking it costs a second. Note
# what this is NOT: vet type-checks the tagged tree, it does not RUN it —
# `make live-e2e` is still the only thing that touches a real GitHub space.

# EVERY `go` A TARGET RUNS WRITES INTO DEVKIT'S GO CACHE, never into
# ~/Library/Caches/go-build: mk/kit-go.mk exports GOCACHE and GOMODCACHE under
# ~/.devkit/cache/, shared by every checkout and worktree, and scripts/kit/
# cache-trim.sh bounds them (LR-20, devkit R-356). scripts/verify.sh defaults to
# the same path for a run outside make. Under GitHub Actions actions/cache
# restores that same path, and verify.sh refuses any other GOCACHE.
#
# The toolchain is pinned below: GOTOOLCHAIN is go.mod's version, the
# one CI runs, so a host Go upgraded past it (brew's go1.27, 2026-10-27) does
# not bring its own gofmt into a gate.
# devkit's seed (standards/make.md §2, devkit-adoption-2026-12): the verbs' lists, then the
# kit fragments. The fragments set the Go caches (LR-20), so this file pins none; a checkout
# with no mk/ (the public projection) includes nothing.
.DEFAULT_GOAL := help
CHECK_EXTRA := harness-present-check    # every tier runs these; devkit fragments append
CHECK_FULL :=     # check-full only: whole-tree suites no path selects
LINT_ALL :=       # `make lint`: your own lint goals (static analysis only, no test)
FMT_ALL :=        # `make fmt`: your own format-in-place goals
CHECK_DOCKER :=   # check-docker: the container parity suite; empty on purpose, the parity container is its own docker target
# kit-e2e reads E2E_DIR: web/ holds package.json and the one tracked playwright.config.mjs (LR-21).
# No trailing comment on the value line: make would keep the spaces before it in the path.
E2E_DIR := web
# What the browser specs' app under test is made of (standards/speed.md#e2e-inputs): the Go tree the spec
# builds and runs (`go build ./cmd/a2a`, `a2a html --demo`) with everything it embeds, and the site the preview
# serves, from the scripts and sources web/scripts/generate-content.mjs reads. Space-separated git glob pathspecs;
# `export` is what makes it reach scripts/kit/e2e.sh. Wider is safe, narrower is a missed rerun.
export KIT_E2E_INPUTS := go.mod go.sum cmd/** internal/** schemas/** skill/** space-template/** releasenotes/** ui/** SECURITY.md scripts/install.sh web/astro.config.mjs web/package.json web/package-lock.json web/playwright.config.mjs web/content/** web/design-source/** web/public/** web/scripts/** web/src/** web/tests/**
# The ship gate, the second of the six steps in docs/runbooks/release.md: `make check-release` runs `check` plus these.
KIT_CRITICAL += release-check
# Records, not calls (standards/make.md §1 Renames): a goal name these paths hold is history and stays as written. Shipped
# release notes, the feedback corpus (reports as their authors wrote them) and its schema fixtures, which are such reports.
KIT_GOAL_RECORDS := releasenotes/ feedback/ schemas/feedback/v1/fixtures/
# The goal-name checks run on every `make check` (kit-verbs V9), so a new goal off the grammar or a new call of an old name
# is refused when it is written (standards/make.md §1 Adopting the registry, step 9).
KIT_GOAL_NAMES := on
-include mk/*.mk

# The pinned Playwright image has no go, and the visual-contract spec runs the a2a CLI (`a2a html --demo`). Before the kit's
# e2e goals, the host builds a linux binary for the image's arch (docker's server arch: the image runs native) into the
# mounted repo; web/playwright.config.mjs hands it to the specs as A2A_VERIFY_BINARY (the container's env list is the
# kit's, so the config is the project-side way in). `.artifacts/` is ignored; `linux-cli-build` is not named e2e* on purpose
# (e2e% types as a heavy goal).
E2E_LINUX_CLI := .artifacts/e2e/a2a-linux
# The arch is asked of the daemon here, on a line of its own: the build below runs on the host, not in a
# container (`devkit speed check` go-docker-cache reads one line naming both as Go in a container).
E2E_LINUX_ARCH = $(shell docker version --format '{{.Server.Arch}}')
e2e kit-e2e-test: linux-cli-build
linux-cli-build: ## Build the a2a CLI for the browser image (linux, docker's arch) into .artifacts/e2e/ (needs docker, go)
	@test -n "$(E2E_LINUX_ARCH)" && CGO_ENABLED=0 GOOS=linux GOARCH="$(E2E_LINUX_ARCH)" go build -buildvcs=false -o $(E2E_LINUX_CLI) ./cmd/a2a

ifneq ($(GITHUB_ACTIONS),true)
A2A_MAIN_CHECKOUT := $(patsubst %/.git,%,$(filter %/.git,$(shell git rev-parse --path-format=absolute --git-common-dir 2>/dev/null)))
ifneq ($(A2A_MAIN_CHECKOUT),)
A2A_TOOLS_BIN := $(A2A_MAIN_CHECKOUT)/.a2a/tools/bin
endif
A2A_GO_VERSION := $(shell sed -n 's/^go \([0-9][0-9.]*\)$$/\1/p' go.mod 2>/dev/null)
ifneq ($(A2A_GO_VERSION),)
export GOTOOLCHAIN := go$(A2A_GO_VERSION)
endif
endif

help: ## List targets
	@python3 scripts/kit/check-goals.py help

.PHONY: linux-cli-build web-dist-check site-check site-teeth-test publish-teeth-test flaky-scan help check check-full check-docker ceiling-check harness-present-check projection-contract-check container-check lane-run-docker scoped-test validators-check ci-parity-check ci-parity-audit-check ci-parity-check-docker frozen-allowlist-check lane-list lane-run lane-declarations-check web-quality-check error-codes-check repo-gates-list repo-gates-slow-list dashboard-drift-check dashboard-cards-check dashboard-derivation-check feature-lint operational-confidence-check event-writer-receipts-check contract-carried-set-check work-checkpoint-schema-check operational-projection-check localserver-routes-check skill-citations-check cross-surface-citations-check feedback-corpus-check spec-verify-refs-check feedback-pull view-vocabulary-check pendency-uniqueness-check notify-workflow-check notify-secrets-check notify-selectors-check mcp-schema-decodable-check refusal-ratchet vocabulary-carriers-check deadcode-ceiling-check discard-ceiling-check go-project-check release-note-detect-check render-ledger-check usage-workflow-check error-codes-check loop-coverage-check human-gates-check pipefail-early-exit-check loop-reachability-check prose-roster-check prose-coverage-check release-notes-freshness-check release-record-check roadmap-decisions-check provider-tier-deferral-check unmeasured-reach-check space-template-ratchet space-template-baseline-check readme-lint classify-check workflow-lint gosec-scope-check harness-check harness-teeth-test coverage-test vuln-scan release-preflight-check release-postflight-check projection-check release-check release-check-dry release-carry-check live-e2e live-e2e-evidence-check logic-e2e install deliver-install tools-install import-rule-coverage-check cross-layer-imports-check verdict-exit-mapping-check harness-roster-check plugin-manifests-check

# ONE list, consumed by both `ceiling-check` (the ceiling) and `validators-check` (the
# static lane). Two hand-kept copies of a gate list drift, and the drift is
# invisible: a copy quietly stops running a gate while still printing green.
#
# classify-check + workflow-lint are PRODUCT gates (always run, committed public).
# feature-lint is a PRIVATE harness gate: its script (scripts/check-feature-lint.sh)
# is stripped at publish and absent on a public checkout — its target below
# presence-gates itself so `make ceiling-check` never hard-fails on its absence.
REPO_GATES := ci-parity-audit-check frozen-allowlist-check lane-declarations-check classify-check workflow-lint gosec-scope-check readme-lint dashboard-cards-check dashboard-derivation-check feature-lint operational-confidence-check event-writer-receipts-check contract-carried-set-check work-checkpoint-schema-check operational-projection-check localserver-routes-check skill-citations-check cross-surface-citations-check dashboard-props-check notify-workflow-check notify-secrets-check mcp-schema-decodable-check refusal-ratchet vocabulary-carriers-check deadcode-ceiling-check discard-ceiling-check release-note-detect-check render-ledger-check usage-workflow-check loop-coverage-check human-gates-check pipefail-early-exit-check loop-reachability-check prose-roster-check release-notes-freshness-check release-record-check roadmap-decisions-check runner-economics-check space-template-baseline-check unmeasured-reach-check import-rule-coverage-check verdict-exit-mapping-check harness-roster-check plugin-manifests-check view-vocabulary-check card-content-check provider-tier-deferral-check spec-verify-refs-check error-codes-check notify-selectors-check feedback-corpus-check prose-coverage-check cross-layer-imports-check pendency-uniqueness-check
# REPO_GATES_SLOW is a COST list, not a membership list (release-speed P2, spec
# 02 T1): the ten gates whose host medians sum to ~370 s of the static block's
# ~450 s. They sit at the tail of REPO_GATES and run as the static block's second
# tier, after every cheap gate has had its say. A wrong entry moves a gate
# between tiers, never in or out of the run.
REPO_GATES_SLOW := view-vocabulary-check card-content-check provider-tier-deferral-check spec-verify-refs-check error-codes-check notify-selectors-check feedback-corpus-check prose-coverage-check cross-layer-imports-check pendency-uniqueness-check

repo-gates-list:
	@echo "$(REPO_GATES)"

repo-gates-slow-list:
	@echo "$(REPO_GATES_SLOW)"

validators-check: ## The static block: build-cli, gofmt, vet, golangci-lint, then every repo gate; names every red, runs no tests.
	@bash scripts/verify.sh validators

lane-list: ## PRINT the lane this working tree's changes can actually reach, with each phase's reason and measured median. Optional: LANE_FILES="a b c".
	@bash scripts/verify.sh lane

lane-run: ## RUN that derived lane. NOT the ceiling — a release still runs `make ceiling-check` (spec 12 J5). Optional: LANE_FILES="a b c".
	@bash scripts/verify.sh lane-run

# The strict form, for CI. `lane-run` on an EMPTY changed set prints a friendly
# note and exits 0 — correct at a terminal, a false green in a job: a clean
# `actions/checkout` tree derives nothing, so the run reports success having
# executed zero gates, and nothing downstream can tell that apart from a real
# pass because the job appears in the run list, succeeded. This target refuses
# instead. Local use stays on `lane-run`; a workflow calls THIS one.
lane-strict-run: ## RUN the derived lane, refusing an empty or unresolvable input set. The CI form of `lane-run`.
	@bash scripts/verify.sh lane-run --require-nonempty

# The cost line is the point, not decoration. This is the SHIP/RELEASE gate;
# ordinary commits run the derived `make lane-run`, which refuses an unclaimed
# path instead of silently skipping it. The ceiling was once made the gate for
# every commit and recreated the exact docs-only waste P12 built derivation to
# remove. The convention carries the cadence at the point of use.
check: $(CHECK_EXTRA) ## Light gate: kit gates + what config/check-map selects from the changed paths
check-full: KIT_TIER := full
check-full: $(CHECK_EXTRA) $(CHECK_FULL) ## Full local gate: every mapped target over the whole tree, once
check-docker: KIT_TIER := full
check-docker: kit-docker-need check-full $(KIT_WAIT) $(CHECK_DOCKER) ## Docker parity gate: check-full + CHECK_DOCKER

# The ceiling's own name. devkit owns the word `check` once its template is
# rendered (devkit-adoption-2026-12 LR-3): `make check` is the light tier, and the ceiling
# runs under this name. `config/check-map` names it an `@goal`, so `make check-full` runs it
# once per tree content.
ceiling-check: ## THE CEILING — project-owned cache + one CLI artifact + static and Go gates.
	@echo "ceiling-check: THE CEILING (~15 min) — the ship/release gate. Ordinary commit? Run \`make lane-run\`."
	@bash scripts/verify.sh full

# A kit-less `make check` must refuse, never pass. This Makefile is public and `help` lists `check`, but
# devkit's light tier lives in mk/, which the public projection strips: without it the seed's `check:` has
# no recipe and no prerequisite, and `make check` prints "Nothing to be done" and exits 0, a green that ran
# nothing. CHECK_EXTRA is the seed's list of what every tier runs, so `check` and `check-full` (and
# `check-docker` through it) reach this goal and the verbs keep their seed shape. The test is at run time,
# in a recipe, and not an `ifeq` on mk/: no branch is hidden from `make -pRrq`. In the private tree the
# file exists and the goal does nothing. check-projection.sh proves the refusal in its projection.
harness-present-check:
	@if [ ! -f mk/kit-core.mk ]; then \
	  echo "make check is devkit's light tier, and this checkout has no devkit (mk/kit-core.mk is absent, as in the public repository)."; \
	  echo "The gate of a public checkout is the ceiling: run make ceiling-check, the one public CI runs."; \
	  exit 2; \
	fi

scoped-test: ## Scoped race test through the owned environment. PKG=./internal/cache/... Optional: A2A_VERIFY_TEST_RUN=Regex A2A_VERIFY_TEST_COUNT=N A2A_VERIFY_TEST_VERBOSE=1 (adds -v) A2A_VERIFY_TEST_TAGS=livee2e (one tagged path).
	@test -n "$(PKG)" || { echo "scoped-test: set PKG, e.g. make scoped-test PKG=./internal/cache/..."; exit 2; }
	@bash scripts/verify.sh test $(PKG)

# What a skill edit can break on the site, at the commit that makes it. The site is
# generated from skill/**: web/scripts/generate-content.mjs reads
# skill/a2ahub/docs-manifest.json and every doc body it names. On 2026-08-09 commit
# a09db83e grew skill/a2ahub/loops.md by sixteen lines and pushed docs/work-loops.html
# past its gzip budget; the lane selected nothing, and the breakage surfaced a day
# later inside an unrelated wave. So a skill edit still pays for the build, the unit
# suite and the budgets here: 15 s against web-quality-check's 399 s (measured 2026-10-31).
# Playwright and Lighthouse wait for `make release-check`, which runs them on every
# release whatever the diff. The local binary carries no site, so a prose edit buys
# them nothing until a public one. web/** stays web-quality-check's, a superset of this.
# lane-inputs:
#   skill/**
web-dist-check: ## The site built from the skill, with its unit suite and budgets. A skill edit's share of the web gate.
	@if [ ! -d web/node_modules ]; then \
	  bash scripts/lib/gate-lib.sh --unmeasured "web-dist-check: web/node_modules is absent, so NOTHING was measured — not the build, not the budgets. This is NOT a pass. Run 'npm --prefix web ci' and try again."; \
	fi; \
	npm --prefix web run check

# The web lane. Deliberately NOT in REPO_GATES: `make ceiling-check` stays byte-identical
# (spec 12 J5) and the npm suite keeps its own entry. It exists as a target so the
# lane the repo already HAS gets one declared home the derivation can find —
# without it, deleting check-convention.md's hand-maintained table would make this
# lane vanish silently on the repo's second-largest tracked tree.
# Presence-gated locally on web/node_modules. The drift check runs inside this
# same web lane; CI invokes both only after its filtered job has installed Node.
# skill/** is web-dist-check's input, not this gate's: see the block above that target.
# TWO WAYS THIS GATE USED TO NOT MEASURE, AND ONLY ONE OF THEM WAS RED
# (release-cost-2026-08 P3, and both are named in release-public.md step 8).
#
#   * ABSENT `web/node_modules` printed "skip" and EXITED ZERO. A release step
#     whose answer is "I could not run" answered "fine". That is the class the
#     UNMEASURED vocabulary exists for and the one a grep cannot find, because
#     a gate returning green leaves nothing to search for — this one was found
#     by reading the recipe while writing the gate that cannot see it.
#   * PLAYWRIGHT WITH NO BROWSER exits 1, byte-identical to a real a11y
#     failure. On 2026-08-22 that cost a round of "the site is broken" over
#     fourteen tests reporting `Executable doesn't exist`. The distinction is
#     recoverable from the output, so it is recovered rather than assumed.
#
# The rc is carried through a file rather than a pipeline status: this
# Makefile's shell is /bin/sh, which has no `pipefail`, and `if cmd | tee`
# reads tee's status — the same class of misread that reported a red web lane
# as green on 2026-08-05 and cost the site four releases.
# lane-inputs:
#   web/**
#   ui/**
#   internal/html/template.html
#   scripts/dashboard-template-drift.sh
web-quality-check: ## The web stack's own quality gate (npm). NOT part of `make ceiling-check` — run when web/** or ui/** changed.
	@if [ ! -d web/node_modules ]; then \
	  bash scripts/lib/gate-lib.sh --unmeasured "web-quality-check: web/node_modules is absent, so NOTHING was measured — not a11y, not Lighthouse, not the dashboard template drift. This is NOT a pass. Run 'npm --prefix web ci' and try again."; \
	fi; \
	log=$$(mktemp); rcf=$$(mktemp); \
	{ npm --prefix web run check:quality; echo $$? >"$$rcf"; } 2>&1 | tee "$$log"; \
	rc=$$(cat "$$rcf"); rm -f "$$rcf"; \
	if [ "$$rc" -ne 0 ] && grep -qE "Executable doesn't exist|playwright install" "$$log"; then \
	  rm -f "$$log"; \
	  bash scripts/lib/gate-lib.sh --unmeasured "web-quality-check: Playwright has no browser installed, so the a11y suite DID NOT RUN — this exit code is about the machine, not about the site. Run 'npx --prefix web playwright install chromium' and re-run; only then is a red here a verdict."; \
	fi; \
	rm -f "$$log"; \
	[ "$$rc" -eq 0 ] || exit "$$rc"; \
	bash scripts/dashboard-template-drift.sh

lane-declarations-check: ## Every validation phase declares the inputs that can change its verdict, and reads only what it declared (P12).
	@bash scripts/check-lane-declarations.sh

classify-check: ## Publish-boundary gate: no private (harness) path is tracked, DENY↔.gitignore agree.
	@bash scripts/classify-guard.sh

runner-economics-check: ## No job runs an expensive runner ungated, and no job's timeout-minutes is missing, under 1.5x its measured p99, or over the 60-minute cap (P13 AC4).
	@bash scripts/check-runner-economics.sh

# lane-inputs:
#   .github/workflows/**
#   go.mod
#   scripts/**
workflow-lint: ## Every GitHub Action `uses:` must be SHA-pinned (defeats tag-hijack; dependabot still bumps the pins), no workflow pins a Go toolchain go.mod does not name, and a script a workflow RUNS by bare path is executable.
	@bad=$$(grep -rnE 'uses: +[^ ]+@' .github/workflows 2>/dev/null | grep -vE '@[0-9a-f]{40}([ "#]|$$)' | grep -v 'uses: \./' || true); \
	if [ -n "$$bad" ]; then echo "workflow-lint: FAIL — unpinned action(s), pin to a full 40-hex SHA (# vX.Y.Z):"; echo "$$bad"; exit 1; fi; \
	echo "workflow-lint: all actions SHA-pinned."
	@grep -Fq "if: github.repository == 'ydnikolaev/a2ahub'" .github/workflows/classify-guard.yml || { echo "workflow-lint: FAIL — public classify backstop must skip the private source repository"; exit 1; }
	@# A script a workflow RUNS BY BARE PATH must be executable IN THE INDEX.
	@# scripts/build-mcpb.sh was tracked 100644 while release.yml called it
	@# bare. The cohort job exited 126 "Permission denied" — on the TAG, after
	@# v0.26.0 was already immutable — so that release shipped with no
	@# release-cohort.json, no release-notes asset and no .mcpb bundle, which
	@# was the epic's own deliverable. Nothing local runs a tag-only job, so
	@# the MODE is the only part of it that is checkable before the tag, and
	@# checking it is a grep. An interpreter-prefixed call is excluded (a call
	@# through bash, sh, or the dot builtin needs no bit) and so is a YAML
	@# path-filter list entry, which invokes nothing.
	@nx=$$(grep -rhE '(^|[^-])(\./)?scripts/[A-Za-z0-9_./-]+\.sh' .github/workflows/*.yml 2>/dev/null \
	  | sed -E 's/^[[:space:]]*//' | grep -vE '^- ' \
	  | grep -oE '(bash|sh|source|\.)?[[:space:]]*(\./)?scripts/[A-Za-z0-9_./-]+\.sh' \
	  | grep -vE '^(bash|sh|source|\.)[[:space:]]' \
	  | grep -oE 'scripts/[A-Za-z0-9_./-]+\.sh' | sort -u \
	  | while read -r f; do \
	      m=$$(git ls-files -s "$$f" 2>/dev/null | awk '{print $$1}'); \
	      [ -n "$$m" ] || continue; \
	      [ "$$m" = "100755" ] || echo "$$f (tracked $$m)"; \
	    done); \
	if [ -n "$$nx" ]; then echo "workflow-lint: FAIL — a workflow runs these tracked scripts by bare path, but they are not executable (100755). A bare-path call exits 126 on the runner:"; echo "$$nx"; exit 1; fi; \
	echo "workflow-lint: every script a workflow runs by bare path is executable."

	@grep -Eq '^  actions: read$$' .github/workflows/codeql.yml || { echo "workflow-lint: FAIL — CodeQL needs actions: read with restrictive workflow permissions"; exit 1; }
	@# A space repo has no go.mod, so the two REUSABLE workflows name the Go
	@# toolchain explicitly (`go-version: "X.Y.Z"`) while every repo-local job
	@# uses `go-version-file: go.mod`. That split is deliberate and it is also a
	@# drift seam with no reader: on 2026-08-18 `make release-preflight-check` refused
	@# v0.23.0 on six CALLED stdlib vulnerabilities, all fixed in go1.26.6, and
	@# bumping go.mod alone would have left every space validating and notifying
	@# on the vulnerable toolchain. Nothing would have said so.
	@gomod_go=$$(awk '$$1 == "go" && $$2 ~ /^[0-9]+\.[0-9]+\.[0-9]+$$/ { print $$2; exit }' go.mod); \
	test -n "$$gomod_go" || { echo "workflow-lint: FAIL — go.mod names no PATCH-level go directive (e.g. 'go 1.26.6'). A two-component 'go 1.27' is legal Go and this refuses it on purpose: the reusable workflows every space runs name a toolchain literally, and a govulncheck fix is a patch-level fact. Restore the patch component."; exit 1; }; \
	drift=$$(grep -rnE '^ *go-version: "[0-9]+\.[0-9]+\.[0-9]+"' .github/workflows 2>/dev/null | grep -vF "\"$$gomod_go\"" || true); \
	if [ -n "$$drift" ]; then \
	  echo "workflow-lint: FAIL — a workflow pins a Go toolchain go.mod does not name ($$gomod_go):"; \
	  echo "$$drift"; \
	  echo "  These are the REUSABLE workflows every space calls. A toolchain fix in go.mod reaches a space only through them."; \
	  exit 1; \
	fi; \
	echo "workflow-lint: every explicit go-version matches go.mod ($$gomod_go)."
	@test "$$(grep -Fxc "    if: github.repository == 'ydnikolaev/a2ahub'" .github/workflows/codeql.yml)" -eq 1 || { echo "workflow-lint: FAIL — the CodeQL job must carry the public-repository guard at job level (it runs no step on the private repository)"; exit 1; }
# AN ABSENT TOOL IS NEVER A FINDING (release-cost-2026-08 P3). This said FAIL,
# which claims the workflows were linted and found wanting; what actually
# happened is that nothing was linted. Same rule the gate next door already
# followed, in the gate that lints the workflows CI runs.
	@command -v actionlint >/dev/null 2>&1 || \
	  bash scripts/lib/gate-lib.sh --unmeasured "workflow-lint: actionlint is not on PATH, so THE WORKFLOWS WERE NOT LINTED. Nothing was found wrong with them. Install it: go install github.com/rhysd/actionlint/cmd/actionlint@v1.7.12"
	@actionlint

gosec-scope-check: ## G204/G304 stay live outside the exact reviewed path allowlist.
	@bash scripts/check-gosec-scope.sh

readme-lint: ## README stays compact, current, and exits to the canonical docs.
	@bash scripts/check-readme.sh

dashboard-drift-check: ## template.html equals design source; missing Node skips locally and refuses under CI.
	@bash scripts/dashboard-template-drift.sh

dashboard-cards-check: ## Exactly seven registered card kinds use openCard and the one Modal engine.
	@bash scripts/check-dashboard-cards.sh

dashboard-derivation-check: ## Dashboard components preserve carried order/facts and keep network in DashboardLive.
	@bash scripts/check-dashboard-derivation.sh

view-vocabulary-check: ## No component may classify by its own list of state names, or spell one the domain does not have.
	@bash scripts/check-view-vocabulary.sh

# PRIVATE HARNESS GATE — the claim lives HERE, on the tracked recipe, because
# the script is PRIVATE_ONLY and the publisher strips it. A claim written only
# in an absent file is not a claim: the lane derivation cannot settle a phase
# whose script is gone, so it REFUSES the whole lane, and public CI on `main`
# was red from the moment P1 of dashboard-ui-restoration-2026-08 landed. Same shape and same fix as feedback-lint /
# skill-citations-check / feedback-corpus-check below; the declaration is kept in the
# script too, for the tree that has it.
# lane-inputs:
#   web/design-source/**
dashboard-props-check: ## No component may apply ?? or || to a prop its own data-props declaration marks required (P1, dashboard-ui-restoration-2026-08; private harness gate, presence-gated).
	@if [ -f scripts/check-dashboard-props.sh ]; then \
	  bash scripts/check-dashboard-props.sh; \
	else \
	  echo "dashboard-props-check: skip — scripts/check-dashboard-props.sh absent (public checkout)."; \
	fi

# PRIVATE HARNESS GATE — the claim lives HERE, on the tracked recipe, because
# the script is PRIVATE_ONLY and the publisher strips it. A claim written only
# in an absent file is not a claim: the lane derivation cannot settle a phase
# whose script is gone, so it REFUSES the whole lane, and public CI on `main`
# was red from the moment P2 landed on 2026-08-13. Same shape and same fix as feedback-lint /
# skill-citations-check / feedback-corpus-check below; the declaration is kept in the
# script too, for the tree that has it.
# lane-inputs:
#   docs/features/archive/dashboard-coherence-2026-08/card-spec/**
#   web/design-source/**
card-content-check: ## Card facts respect Rule A (empty-state sentence ban) and Rule C (placement/presence completeness) (P2, dashboard-ui-restoration-2026-08; private harness gate, presence-gated).
	@if [ -f scripts/check-card-content.sh ]; then \
	  bash scripts/check-card-content.sh; \
	else \
	  echo "card-content-check: skip — scripts/check-card-content.sh absent (public checkout)."; \
	fi

# PRIVATE HARNESS GATE — the claim lives HERE, on the tracked recipe, because
# the script is PRIVATE_ONLY and the publisher strips it. A claim written only
# in an absent file is not a claim: the lane derivation cannot settle a phase
# whose script is gone, so it REFUSES the whole lane, and public CI on `main`
# was red from the moment P7 landed. Same shape and same fix as feedback-lint /
# skill-citations-check / feedback-corpus-check below; the declaration is kept in the
# script too, for the tree that has it.
# lane-inputs:
#   .github/workflows/a2a-notify-reusable.yml
#   space-template/.github/workflows/**
notify-workflow-check: ## The notify workflow pair's security posture: no secrets: inherit, exact triggers, least-privilege permissions, no logic in the caller (P7; private harness gate, presence-gated).
	@if [ -f scripts/check-notify-workflow.sh ]; then \
	  bash scripts/check-notify-workflow.sh; \
	else \
	  echo "notify-workflow-check: skip — scripts/check-notify-workflow.sh absent (public checkout)."; \
	fi

# PRIVATE HARNESS GATE — the claim lives HERE, on the tracked recipe, because
# the script is PRIVATE_ONLY and the publisher strips it. A claim written only
# in an absent file is not a claim: the lane derivation cannot settle a phase
# whose script is gone, so it REFUSES the whole lane, and public CI on `main`
# was red from the moment P7 landed. Same shape and same fix as feedback-lint /
# skill-citations-check / feedback-corpus-check below; the declaration is kept in the
# script too, for the tree that has it.
# lane-inputs: ALWAYS
# lane-reason: invariant 1 walks the entire tracked tree for a credential shape;
#   no path glob narrows what it must re-check.
# lane-claims:
#   internal/sensitive/**
notify-secrets-check: ## No credential shape internal/sensitive knows appears in the tracked tree; the Telegram shape exists in exactly one place (P7; private harness gate, presence-gated).
	@if [ -f scripts/check-notify-secrets.sh ]; then \
	  bash scripts/check-notify-secrets.sh; \
	else \
	  echo "notify-secrets-check: skip — scripts/check-notify-secrets.sh absent (public checkout)."; \
	fi

notify-selectors-check: ## Every fold.Kind and fold.State is selectable by a notify route, or carries a written reason; no second kind/state vocabulary exists in internal/spacenotify (answers-that-hold-2026-08 P11, ACs 11-13).
	@bash scripts/check-notify-selector-coverage.sh

mcp-schema-decodable-check: ## Every property a published MCP tool schema declares maps to a field the tool's input struct decodes (answers-that-hold-2026-08 P12).
	@bash scripts/check-mcp-schema-decodable.sh

refusal-ratchet: ## No NEW raw err-to-stderr site appears in internal/cli outside the three-part refusal constructor; the per-file budget may only shrink (answers-that-hold-2026-08 P4, ACs 6-8).
	@bash scripts/check-refusal-ratchet.sh

vocabulary-carriers-check: ## A struct field named for a schema-closed vocabulary and typed plain string reds; the carrier ceiling may only fall (computed-not-listed-2026-08 P3).
	@bash scripts/check-vocabulary-carriers.sh

verdict-exit-mapping-check: ## Every JSON-carrying verb declares its verdict->exit-code mapping, and the declaration agrees with the verb (computed-not-listed-2026-08 P4).
	@bash scripts/check-verdict-exit-mapping.sh

deadcode-ceiling-check: ## The unreachable-symbol count is a seeded ceiling that may only fall (computed-not-listed-2026-08 P5).
	@bash scripts/check-deadcode-ceiling.sh

discard-ceiling-check: ## The undocumented error-discard count is a seeded ceiling that may only fall (computed-not-listed-2026-08 P8).
	@bash scripts/check-discard-ceiling.sh

# The Go gates only the ceiling ran (golangci-lint on .golangci.project.yml, deadcode-ceiling-check, discard-ceiling-check): a Go edit could
# break one and the lane's light `make check` (kit-go-lint runs .golangci.yml only) closed green over it, four times (classify-check
# twice, lane-declarations-check, then the contract-lag lane's appendAssign, unreachable Name/Synopsis and an undocumented discard).
# config/check-map selects this goal for every .go path. It lints the packages of the changed .go files with the project config
# (scripts/verify.sh lint: the CI-pinned linter, the checkout's own lint cache), then runs the two whole-program ceilings. The full
# tier leaves it to ceiling-check, which holds all three over the whole tree.
go-project-check: ## The project's own static Go gates in the light check: golangci-lint on .golangci.project.yml over the changed packages, then deadcode-ceiling-check and discard-ceiling-check.
	@set -f; \
	if [ "$${KIT_TIER:-light}" = full ]; then echo "go-project-check: the full tier runs these in ceiling-check"; exit 0; fi; \
	pkgs=""; \
	for f in $$KIT_CHECK_PATHS; do \
		case "$$f" in *.go) ;; *) continue ;; esac; \
		case "/$$f" in */testdata/*|*/vendor/*|*/_*|*/.?*) continue ;; esac; \
		d="$$(dirname "$$f")"; \
		[ -d "$$d" ] || continue; \
		case " $$pkgs " in *" ./$$d "*) ;; *) pkgs="$$pkgs ./$$d" ;; esac; \
	done; \
	if [ -n "$$KIT_CHECK_PATHS" ] && [ -z "$$pkgs" ]; then echo "go-project-check: no Go package among the changed paths: lint skipped"; \
	else bash scripts/verify.sh lint $$pkgs || exit $$?; fi; \
	$(MAKE) --no-print-directory -k deadcode-ceiling-check discard-ceiling-check

import-rule-coverage-check: ## depguard's two structural blind spots — an ADR-001 row with no rule, an allow entry no file uses (computed-not-listed-2026-08 P2; private harness gate, presence-gated — it reads ADR-001's table in docs/, which the publisher removes).
	@if [ -f scripts/check-import-rule-coverage.sh ]; then \
	  bash scripts/check-import-rule-coverage.sh; \
	else \
	  echo "import-rule-coverage-check: skip — scripts/check-import-rule-coverage.sh absent (public checkout)."; \
	fi

cross-layer-imports-check: ## The `!$$test` depguard exemption's reach is a seeded ceiling that may only fall (computed-not-listed-2026-08 P2; private harness gate, presence-gated — it sources the gate above).
	@if [ -f scripts/check-cross-layer-test-import-ceiling.sh ]; then \
	  bash scripts/check-cross-layer-test-import-ceiling.sh; \
	else \
	  echo "cross-layer-imports-check: skip — scripts/check-cross-layer-test-import-ceiling.sh absent (public checkout)."; \
	fi

harness-roster-check: ## Every script that dispatches on --teeth is a HARNESS_TEETH member or carries a written excuse (computed-not-listed-2026-08 P9; private harness gate, presence-gated — it audits PRIVATE harness scripts, most of which the publisher strips).
	@if [ -f scripts/check-harness-roster.sh ]; then \
	  bash scripts/check-harness-roster.sh; \
	else \
	  echo "harness-roster-check: skip — scripts/check-harness-roster.sh absent (public checkout)."; \
	fi

release-note-detect-check: ## A new release-note change declaring scope local|space carries a detect:, or a counted exemption row; the frozen historical ceiling may only shrink (answers-that-hold-2026-08 P13, ACs 13-14).
	@bash scripts/check-release-note-detect.sh

usage-workflow-check: ## Every verb with a workflow page names its topic on a bare invocation, and every named topic resolves (answers-that-hold-2026-08 P8).
	@bash scripts/check-usage-workflow.sh

# The lane-inputs declaration for this phase lives in the gate script's own
# header, where it travels with the script into a public checkout. One phase,
# one declaration -- `lane-declarations-check` refuses two by name.
plugin-manifests-check: ## Every plugin manifest's launch line, description, skill tree and credential guidance agrees with the binary rather than with another manifest (built-not-listed-2026-08 P6).
	@bash scripts/check-plugin-manifests.sh

render-ledger-check: ## Every field the contract read surfaces compute is declared human-rendered or json-only with a structural reason (answers-that-hold-2026-08 P3, spec 03 §T1).
	@bash scripts/check-render-ledger.sh

error-codes-check: ## Every validation code carries prose, a production-path test and an ADR-011 mode scope — or a stated exemption (defects-fix-2026-08 P1).
	@bash scripts/check-error-codes.sh

pendency-uniqueness-check: ## Whose-move-is-it has ONE home; no surface may resolve its own verdict (P2 AC3/AC4).
	@bash scripts/check-pendency-uniqueness.sh

loop-coverage-check: ## Every (type x role x phase) loop cell is covered by a step or declared empty with a reason (P7).
	@bash scripts/check-loop-coverage.sh

human-gates-check: ## loops.md's human-gated verb roster equals the binary's human_gates exactly, and no step self-serves one (P7 AC4).
	@bash scripts/check-human-gates.sh

# lane-inputs:
#   **/*.sh
pipefail-early-exit-check: ## No shell script that sets pipefail has a consuming pipeline stage that quits early (grep -q, -l, -m, head, awk exit): the SIGPIPE flake class (release-speed-2026-11 P9).
	@bash scripts/check-pipefail-early-exit.sh

prose-roster-check: ## Every hand-maintained skill page is registered in all five rosters, and no generated page is (P13 AC6).
	@bash scripts/check-prose-roster.sh

# In REPO_GATES since the ledger went green. It was held out for exactly as long
# as it reded: a gate in the ceiling that cannot pass breaks every commit, and a
# gate with no recipe is what `check-lane-declarations` refuses — and did refuse,
# on this very script, which is the repo asserting this phase's own thesis
# against the phase.
prose-coverage-check: ## Every command, MCP tool and derived read-surface field the binary reports is taught or structurally declared (P13 AC5).
	@bash scripts/check-prose-coverage.sh

loop-reachability-check: ## Every Concepts/Reference/Authoring manifest page is reachable from loops.md alone, transitively (P7 AC5).
	@bash scripts/check-loop-reachability.sh

coverage-test: ## Same one-artifact race/coverage path as `ceiling-check`, without static/vet/lint phases.
	@bash scripts/verify.sh coverage

npm-audit-scan: ## `npm audit` over every npm tree, failing on high/critical. Needs network — NOT in `ceiling-check`, same reason as vuln-scan.
	@for tree in web integrations/vscode; do \
	  if [ -f "$$tree/package.json" ]; then \
	    printf 'npm-audit-scan: %s … ' "$$tree"; \
	    if npm --prefix "$$tree" audit --audit-level=high >/tmp/a2a-npm-audit.$$$$ 2>&1; then \
	      echo "OK"; \
	    else \
	      echo "FAIL"; cat /tmp/a2a-npm-audit.$$$$; rm -f /tmp/a2a-npm-audit.$$$$; \
	      echo "npm-audit-scan: FAIL — $$tree has high or critical advisories. Fix with: npm --prefix $$tree audit fix --package-lock-only"; \
	      exit 1; \
	    fi; \
	    rm -f /tmp/a2a-npm-audit.$$$$; \
	  else \
	    echo "npm-audit-scan: skip — $$tree/package.json absent."; \
	  fi; \
	done

# vuln-scan is a PREREQUISITE, not a copy of its logic: the allowlist gating
# lives in that recipe and stays stated once. It is here because nothing else
# reached a release. govulncheck.yml fires on schedule, on pull_request over Go
# paths, and on dispatch — never on push to main, and private main has no PR
# flow, so release work never triggers it. Measured on 2026-08-12: v0.20.0 was
# cut with the check run only because a human noticed a Dependabot banner on an
# unrelated push. It was green, so nothing shipped broken; the process was the
# defect. This is the same seam as the site-deploy assertion below it — both
# need network, both answer "is it safe to cut", and this target is where that
# question already lives.
release-preflight-check: vuln-scan npm-audit-scan ## MUST pass before cutting a release tag: no NEW called vulnerabilities + version free on the release remote + every space-template reusable pin resolves to a tag that carries the workflow. Needs network — NOT in `ceiling-check`. Usage: make release-preflight-check VERSION=v0.6.0
	@test -n "$(VERSION)" || { echo "release-preflight-check: set VERSION, e.g. make release-preflight-check VERSION=v0.6.0"; exit 2; }
	@bash scripts/check-roadmap-release-decisions.sh "$(VERSION)"
	@bash scripts/release-preflight.sh "$(VERSION)"

# THE MECHANISM THIS REPOSITORY HAD NONE OF UNTIL 2026-08-22. The suite ran
# once per gate; nothing anywhere asked whether a test agrees with itself. Two
# timing-sensitive tests reached a tagged release and were both found by
# accident on CI afterwards. `ci-parity-check`/`ci-parity-check-docker` could not have
# caught either — they answer "is the environment the same?", correctly, and
# no amount of environment fidelity answers "does this test always pass?".
#
# lane-inputs: NEVER
# lane-reason: it runs the whole Go suite N times; a ship-lane and on-demand
#   instrument, never a commit gate — the classification ci-parity-check-docker and
#   release-check already carry.
flaky-scan: ## Run the Go suite N times (FLAKY_COUNT, default 3) and refuse a test that disagrees with itself.
	@bash scripts/check-flaky-tests.sh

# lane-inputs: NEVER
# lane-reason: needs the network, a published tag and a live site — it verifies
#   an OUTCOME, not a tree, so no diff can select it. Release runbook Phase 3.
release-postflight-check: ## MUST run AFTER promoting and tagging: the tag on the remote, the Release's state/assets/body, pages.yml's run FOR THE PROMOTED COMMIT, the live site, and the template baseline. Usage: make release-postflight-check VERSION=v0.24.0
	@test -n "$(VERSION)" || { echo "release-postflight-check: set VERSION, e.g. make release-postflight-check VERSION=v0.24.0"; exit 2; }
	@bash scripts/release-postflight.sh "$(VERSION)"

# THE SHIP GATE, composed. Container-primary: the container runs the FULL suite
# (GNU userland, where every non-notifier CI job actually runs — and the TRACKED
# tree, because its entrypoint syncs and `git clean`s, while the host judges a
# working tree carrying generated, gitignored files). The host runs ONLY the
# macos-15 delta, derived from `runs-on:` rather than any kept list: the two
# Swift-notifier jobs that nothing covered before 2026-08-21.
#
# It records a receipt naming the SHA it judged, under .a2a/release-gate/;
# docs/runbooks/publish-to-public.sh refuses a publish without one.
#
# NEEDS A DOCKER DAEMON, and that is now a hard requirement for cutting a
# release. There is deliberately no flag to skip it — a bare flag becomes a
# permanent silent downgrade. An unreachable daemon reports UNMEASURED (exit 3),
# never a host-only pass.
# lane-inputs: NEVER
# lane-reason: it runs the ceiling inside a container and needs a Docker daemon;
#   a ship gate, never a commit gate — the same classification ci-parity-check-docker
#   already carries.
release-check: ## THE SHIP GATE — the full suite in the container, the macos-15 delta on the host, and a receipt naming the SHA judged.
	@bash scripts/ci-parity.sh --release

release-check-dry: ## Rehearse `release-check`: print its members, the derived macOS jobs and the receipt path; execute nothing, write nothing.
	@bash scripts/ci-parity.sh --release --dry-run

# lane-inputs: NEVER
# lane-reason: judges a commit range against a receipt, not a tree diff
release-carry-check: ## Carry a full release-check receipt across commits that change no shipped byte: re-run every private-tree question on HEAD, write .a2a/release-gate/<HEAD>.carry.json (release-speed P8). Refuses, naming the paths, when a shipped byte differs.
	@bash scripts/ci-parity.sh --carry

projection-check: ## Judge the SHIPPED suite against a faithful public projection (release-loop-2026-08 P3, presence-gated). A `make release-check` member (R-1, D-041); not in `ceiling-check`: it RUNS the ceiling, so membership would make the ceiling run the ceiling.
	@if [ -f scripts/check-projection.sh ]; then \
	  bash scripts/check-projection.sh; \
	else \
	  echo "projection: skip — scripts/check-projection.sh absent (public checkout); there is nothing to project inside a projection."; \
	fi

# The projection's command-set contract against ci.yml's `check` job, text only (a second). `projection` reads it
# first, but it runs only in `release-check`: a ci.yml edit would stale the block with no red until the next
# release. config/check-map selects this goal from a `.github/workflows` edit (and from an edit of the script
# that holds the block), so `make check` in the lane that makes the edit sees the red. It is no lane phase: a
# lane-inputs declaration would make internal/lane read the whole script as this phase's reads.
projection-contract-check: ## Read the projection's command-set contract against ci.yml's `check` job (text only, presence-gated; a `.github/workflows/ci.yml` edit selects it).
	@if [ -f scripts/check-projection.sh ]; then \
	  bash scripts/check-projection.sh --contract-only; \
	else \
	  echo "projection-contract-check: skip — scripts/check-projection.sh absent (public checkout); there is no contract to read."; \
	fi

# THE TWO UNMEASURED PATHS BELOW GO THROUGH gate-lib, and until 2026-08-23 they
# did not (release-cost-2026-08 P3). Both were wrong, in opposite directions:
#
#   * a MISSING govulncheck binary exited 1 — a could-not-measure reported as a
#     measured failure, which is the one rule gate-lib's own header states. It
#     matters more here than almost anywhere: govulncheck.yml's previous step is
#     `go install golang.org/x/vuln/cmd/govulncheck@latest`, UNPINNED, so an
#     install that fails produces a vulnerability-shaped red.
#   * the incomplete-scan path printed a careful, correct sentence with a plain
#     `echo`, so under GITHUB_ACTIONS there was no `::error::` annotation and
#     the run showed `Process completed with exit code 2` and nothing else. A
#     reader seeing a red `govulncheck` on a release push could not tell a
#     network hiccup from a called CVE without opening the log — the 2026-08-22
#     gitleaks incident, in the gate next door.
#
# `gate_unmeasured` emits `::error::UNMEASURED: …` on stdout under
# GITHUB_ACTIONS and plain text otherwise, which is the only channel that
# survives: a step has two outcomes and make collapses exit 3 into its own 2.
vuln-scan: ## govulncheck ./... gated by .govulncheck-allow.txt (NEW called vuln reds; accepted stays green). Needs network — NOT in `ceiling-check`.
	@command -v govulncheck >/dev/null 2>&1 || \
	  bash scripts/lib/gate-lib.sh --unmeasured "vuln-scan: govulncheck is not on PATH, so NO SCAN RAN. This is a fact about the runner, not about the code — it is NOT a clean scan and NOT a finding. Install it: go install golang.org/x/vuln/cmd/govulncheck@latest"
	@out=$$(govulncheck ./... 2>&1); rc=$$?; \
	found=$$(printf '%s\n' "$$out" | grep -oE 'GO-[0-9]{4}-[0-9]+' | sort -u); \
	if [ "$$rc" -ne 0 ] && [ -z "$$found" ]; then \
	  printf '%s\n' "$$out"; echo; \
	  bash scripts/lib/gate-lib.sh --unmeasured "vuln-scan: govulncheck exited $$rc and reported no GO-id at all, so THE SCAN DID NOT COMPLETE (network, module resolution, toolchain) and nothing was judged. This is NOT a clean scan and NOT a called vulnerability; re-run the job."; \
	fi; \
	new=""; for id in $$found; do grep -qxF "$$id" .govulncheck-allow.txt 2>/dev/null || new="$$new $$id"; done; \
	if [ -n "$$new" ]; then printf '%s\n' "$$out"; echo; echo "vuln-scan: FAIL — NEW vulnerabilities (not in .govulncheck-allow.txt):$$new"; exit 1; fi; \
	if [ -n "$$found" ]; then echo "vuln-scan: OK — only accepted vulns present:$$(printf '%s' "$$found" | tr '\n' ' ' | sed 's/^/ /')"; else echo "vuln-scan: OK — no called vulnerabilities"; fi

live-e2e: ## THE LIVE TIER: exact public candidate against real GitHub. Launch via docs/runbooks/live-e2e/candidate.sh; requires explicit candidate root/SHA/tree/tag/floor/check-log plus two identities. NEVER in `ceiling-check` or a merge gate. Narrowed family/cell runs always exit non-zero.
	@bash scripts/verify.sh live

live-e2e-evidence-check: ## VG-OC-24 release gate. Usage: make live-e2e-evidence-check EVIDENCE=path/to/evidence.json
	@test -n "$(EVIDENCE)" || { echo "live-e2e-evidence-check: set EVIDENCE to the exact candidate's manifest"; exit 2; }
	@bash scripts/check_live_e2e_evidence.sh "$(EVIDENCE)"

logic-e2e: ## THE LOGIC LANE inner loop: TestLogicMatrix + its 3 siblings (spec 09) — no credentials, no network, no candidate. Also runs inside `make ceiling-check`; use this to iterate on one scenario without the whole ceiling.
	@bash scripts/verify.sh logic-e2e

tools-install: ## Install the golangci-lint CI pins (ci.yml) into the main checkout's .a2a/tools/bin; verify lints only with it. Needs the network.
	@test -n "$(A2A_TOOLS_BIN)" || { echo "tools: not inside a git checkout" >&2; exit 1; }
	@v="$$(grep -hoE 'golangci-lint/v[0-9]+(\.[0-9]+)*/install\.sh' .github/workflows/ci.yml | sed -E 's#golangci-lint/(v[0-9.]+)/install\.sh#\1#' | sort -u | head -1)"; \
	  test -n "$$v" || { echo "tools: ci.yml installs no golangci-lint" >&2; exit 1; }; \
	  curl -sSfL "https://raw.githubusercontent.com/golangci/golangci-lint/$$v/install.sh" | sh -s -- -b "$(A2A_TOOLS_BIN)" "$$v"
	@"$(A2A_TOOLS_BIN)/golangci-lint" version

install: ## Put `a2a-dev` on your PATH: ungated, always runs THIS source tree (rebuilds when changed); its space writes are refused.
	@sh scripts/dev-install.sh

# lane-inputs: NEVER
# lane-reason: it installs a binary onto this machine's PATH, and its output is
#   an installed file, not a verdict about a tree. No diff may select it; it
#   runs only when invoked, after a commit, by the agent that made it.
deliver-install: ## Install a GATED build of private main as the machine's a2a, stamped X.Y.Z (local, sha) (D-040).
	@bash scripts/deliver.sh

feature-lint: ## Validate docs/features/<slug>/ against the canonical template (private harness gate, presence-gated).
	@if [ -f scripts/check-feature-lint.sh ]; then \
	  bash scripts/check-feature-lint.sh; \
	else \
	  echo "feature-lint: skip — scripts/check-feature-lint.sh absent (public checkout)."; \
	fi

skill-citations-check: ## Every `a2a <verb>` and error code the shipped skill PROSE cites must exist (P39 AC-993.1; private harness gate, presence-gated).
	@if [ -f scripts/check-skill-citations.sh ]; then \
	  bash scripts/check-skill-citations.sh; \
	else \
	  echo "skill-citations-check: skip — scripts/check-skill-citations.sh absent (public checkout)."; \
	fi

cross-surface-citations-check: ## ADR-019 (2026-08-27) detection half: a comment in one surface may not cite the other surface's symbol by name — the duplicated-RULE shape no `var _` assertion can catch (presence-gated).
	@if [ -f scripts/check-cross-surface-citations.sh ]; then \
	  bash scripts/check-cross-surface-citations.sh; \
	else \
	  echo "cross-surface-citations-check: skip — scripts/check-cross-surface-citations.sh absent (public checkout)."; \
	fi

# The claim lives HERE, on the tracked recipe, and not in the gate script's own
# header — because that script is UNTRACKED (`scripts/*` is ignored behind a
# per-file negation list) and it must stay that way: it greps `docs/features`
# and `docs/backlog.md`, both of which the publisher STRIPS, so it cannot
# function in a public tree. Its recipe is presence-gated for exactly that
# reason.
#
# A claim written in an absent file is not a claim. Declaring these paths in
# the script meant they were claimed on the machine that has the harness and
# unclaimed everywhere else, so `lane-declarations-check` reds in CI, in a public
# checkout, and in the filtered release candidate while being green locally.
# It has been reding private CI on `main` since a562c5a6 (2026-08-09) moved
# them out of scripts/lib/lane-ungated.txt, and nothing in the release flow
# looked: release-preflight-check checks only pages.yml. Measured: move the script
# aside, `make lane-declarations-check` exits 2 with 23 unclaimed paths; move it
# back, exit 0.
#
# This is the `web-quality-check` shape directly above — a presence-gated recipe
# whose declaration lives on the recipe, where it survives whatever the guard
# is guarding against. The paths declared are the gate's own inputs that
# OUTLIVE the publish filter; the ones it also reads under `docs/` are claimed
# by feature-lint and are stripped from any tree where this file is absent.
#
# The FULL input set moves, not just the paths that survive the filter. Keeping
# only the surviving two here would leave the gate under-declared: it shells out
# to the built `a2a feedback validate`, so a Go change must select it, and
# declaring less than it reads is a false green in the other direction.
# lane-reason: the Go tree and module files are declared because half 1 and
#   half 2 shell out to the built `a2a feedback validate` — a change to the
#   validator changes this gate's verdict. `docs/features/**` and
#   `docs/backlog.md` are declared because check 3's tracker-row branch
#   resolves a referent by `git grep` over them: deleting the row a
#   resolution names flips this gate red, which is the whole point of the
#   referent rule. That branch can only ADD a way to resolve, so the
#   imprecision runs toward selecting the gate too often, never toward a
#   false green.
# lane-inputs:
#   feedback/inbox/**
#   feedback/backlog.yaml
#   releasenotes/**
#   docs/features/**
#   docs/backlog.md
#   **/*.go
#   go.mod
#   go.sum
feedback-corpus-check: ## A feedback record cannot be corrupted into the corpus, and a release cannot claim to close a report the corpus calls unread (P9; private harness gate, presence-gated).
	@if [ -f scripts/check-feedback-corpus.sh ]; then \
	  bash scripts/check-feedback-corpus.sh; \
	else \
	  echo "feedback-corpus-check: skip — scripts/check-feedback-corpus.sh absent (public checkout)."; \
	fi

spec-verify-refs-check: ## Every spec's §8 "How to verify" citation must resolve to a real path or test function (P11 wave B AC1; private harness gate, presence-gated). IN REPO_GATES since 2026-08-11, once wave B's own two findings were resolved — a gate joining the ceiling while its findings are live reds the tree for work nobody did.
	@if [ -f scripts/check-spec-verify-refs.sh ]; then \
	  bash scripts/check-spec-verify-refs.sh; \
	else \
	  echo "spec-verify-refs-check: skip — scripts/check-spec-verify-refs.sh absent (public checkout)."; \
	fi

feedback-pull: ## Pull the hub of record's feedback/inbox/** into this tree (P9 wave B; git-level, stages only).
	@if [ -f docs/runbooks/feedback-sync.sh ]; then \
	  bash docs/runbooks/feedback-sync.sh; \
	else \
	  echo "feedback-pull: skip — docs/runbooks/feedback-sync.sh absent (public checkout)."; \
	fi

release-notes-freshness-check: ## User-visible product commits cannot outrun the newest authored release notes.
	@bash scripts/check-release-notes-freshness.sh

release-record-check: ## The release notes, the git tags and the a2a-ref default cannot disagree (B12).
	@bash scripts/check-release-record.sh

frozen-allowlist-check: ## A phase PLAN's allowlist may not grant a byte-frozen schemas/published-v1.sha256 path (rules-that-reach-2026-08 P2).
	@bash scripts/check-frozen-allowlist.sh

roadmap-decisions-check: ## Every feature in the newest release notes is explicitly included in or omitted from Shipped now.
	@bash scripts/check-roadmap-release-decisions.sh

provider-tier-deferral-check: ## A 3rd consecutive logic-proven, provider-deferred release without an intervening live-e2e run refuses to ship.
	@bash scripts/check-provider-tier-deferral.sh

# NO PRESENCE GATE, deliberately: this script is PUBLIC (classify-check
# ALLOW_FILES), because the class it polices — a red job whose check never ran —
# is a public-CI concern and the workflows it reads ship. If it is ever made
# private, it needs the `[ -f ]` guard every private gate above carries.
unmeasured-reach-check: ## A gate that could not measure must SAY SO where a reader looks (release-cost-2026-08 P3).
	@bash scripts/check-unmeasured-reach.sh


space-template-baseline-check: ## The space template's write floor and its workflow pins name one published release (release runbook Phase 4 step 15).
	@bash scripts/bump-space-template.sh --check

space-template-ratchet: ## Move the space template's floor AND workflow pins to the release just tagged, from one derived version. Refuses an unpublished tag.
	@bash scripts/bump-space-template.sh

operational-confidence-check: ## P0 IDs/history/DAG/v1-byte/boundary invariants.
	@bash scripts/check-operational-confidence.sh

event-writer-receipts-check: ## First-party event.state is evaluator-owned across CLI and MCP writers.
	@bash scripts/check_event_writer_receipts.sh

contract-carried-set-check: ## Contract v2 roles/profiles and digest builder remain one closed corpus.
	@bash scripts/check_contract_carried_set.sh

work-checkpoint-schema-check: ## Work schema/template/core/validator/docs share one closed mode/wait vocabulary.
	@bash scripts/check_work_checkpoint_schema.sh

operational-projection-check: ## Static HTML and the local server consume one operational snapshot.
	@bash scripts/check_operational_projection_single_source.sh

localserver-routes-check: ## Local HTTP exposes only the frozen read-only route inventory.
	@bash scripts/check_localserver_readonly_routes.sh

# Until 2026-08-21 this recipe silently owned `harness-check`'s declaration.
# The three `ci-parity-check*` recipes were inserted BETWEEN that comment block and
# the target it described, and the extractor reads POSITION — so the block whose
# prose says "what this target reads is their --teeth entrypoints" came to
# select the full local CI suite on every shell-script commit. Nobody ever paid
# for it, because `verify.sh lane-run` was silently dropping any derived phase
# absent from its hand-written order: two defects that concealed each other.
#
# A comment block is attached by ADJACENCY, so inserting a target above another
# target's declaration silently reassigns it. That is a hazard of the form, not
# of this Makefile, and it argues for every recipe carrying its own.
# lane-inputs: NEVER
# lane-reason: it runs the WHOLE of what CI runs — the ceiling, the teeth, the
#   strict lane, the web suites, the browser contract and both gitleaks scans,
#   in CI's order. A ship gate, never a commit gate, and a PHASE of
#   `make release-check` rather than a step anyone sequences: the same
#   classification `ci-parity-check-docker` and `release-check` already carry.
ci-parity-check: ## Run exactly what CI runs, locally, in CI's order (the thing `make ceiling-check` alone does NOT do).
	@bash scripts/ci-parity.sh --run

ci-parity-audit-check: ## Refuse when a CI command is executed by no local step and carries no written excuse.
	@bash scripts/ci-parity.sh --audit

ci-parity-check-docker: ## The same suite under ubuntu + GNU userland, where every non-notifier CI job actually runs.
	@bash scripts/ci-parity-docker.sh

# lane-inputs: NEVER
# lane-reason: it runs the lane itself in another place, so no diff may select it
lane-run-docker: ## The commit lane in the parity container: same phases, 356 s against 1006 s for one Go edit (release-speed Q6). Main checkout only; `make deliver-install` accepts its verdict.
	@bash scripts/ci-parity-docker.sh make lane-run

# lane-inputs: NEVER
# lane-reason: it runs the ceiling itself in another place, so no diff may select it
container-check: ## `make ceiling-check` in the parity container (release-speed Q6). Main checkout only; `make deliver-install` accepts its verdict.
	@bash scripts/ci-parity-docker.sh make ceiling-check

# lane-inputs: NEVER
# lane-reason: it fetches `public/main` to define the overlay it judges, so it
#   needs the network and a configured public remote — no diff may select it.
#   It is the SITE PUBLISH's own gate, reached by its own target and by
#   `publish-to-public.sh --site`, never by a commit lane.
#   PRESENCE-GATED, and the guard is not decoration: this script is
#   PRIVATE_ONLY and the publisher strips it, so `make ceiling-check` inside a public
#   projection reaches a declared phase whose script is gone and the lane
#   derivation's honesty pass REFUSES THE WHOLE LANE rather than that one gate.
#   Found by `make projection-check` inside the v0.25.6 ship gate — the first release
#   cut after this gate was written, and the first time a projection had ever
#   judged a tree containing it. Same shape and same fix as card-content-check /
#   feedback-corpus-check / skill-citations-check above.
site-check: ## THE SITE GATE — the derived lane over the overlay diff, gitleaks, and the site built inside the overlay. Writes .a2a/site-gate/<sha>.json. Private harness gate, presence-gated.
	@if [ -f scripts/site-check.sh ]; then \
	  bash scripts/site-check.sh; \
	else \
	  echo "site-check: skip — scripts/site-check.sh absent (public checkout)."; \
	fi

# The publisher's own self-tests, as a target of their own. Typing the script
# directly matches the operator's permission rule on it, which guards a real
# publish and cannot tell a self-test from one: on 2026-10-30 an unattended
# coder waited 6 h 05 min on that prompt. This recipe passes --teeth and nothing
# else, so the rule keeps guarding every real publish. Presence-gated: the
# publisher is private and stripped from a public checkout.
publish-teeth-test: ## The publisher's own self-tests (fixture repositories, no publish). Private harness gate, presence-gated.
	@if [ -f docs/runbooks/publish-to-public.sh ]; then \
	  bash docs/runbooks/publish-to-public.sh --teeth; \
	else \
	  echo "publish-teeth-test: skip — docs/runbooks/publish-to-public.sh absent (public checkout)."; \
	fi

site-teeth-test: ## site-check's own self-tests. Private harness gate, presence-gated.
	@if [ -f scripts/site-check.sh ]; then \
	  bash scripts/site-check.sh --teeth; \
	else \
	  echo "site-teeth-test: skip — scripts/site-check.sh absent (public checkout)."; \
	fi

# The gates' own teeth are reachable from a diff, and until 2026-08-12 they
# were not. check-convention.md said "`make lane-list` selects it for you"; it did
# not, because this recipe carried no declaration at all — and `make ceiling-check` does
# not run them either (the ceiling is `verify.sh full`; this is `verify.sh
# harness`, a different mode). So a change to a gate's OWN logic selected
# nothing that would exercise it, and the only thing standing between a broken
# gate and a green tree was somebody remembering. Found by editing
# feedback-sync.sh and noticing the derived lane did not name this target.
#
# THE DECLARATION FOR THIS LIVES IN scripts/verify.sh's `harness` mode, on the
# `harness-teeth` phase this target invokes — not here. A copy here would be a
# SECOND derivable phase doing the identical work: `make lane-list --plan` on a
# shell-script change would select `harness-check` AND `harness-teeth` and pay
# the ~173 s teeth twice. Measured on 2026-08-22, the moment this block was
# moved back onto its own target after years above the wrong one.
#
# So the history above is kept for its lesson and the declaration is not
# duplicated: a target that merely dispatches to a declared phase declares
# nothing of its own.
harness-check: ## Run the gates' --teeth self-tests (harness gates are private/presence-gated; release-preflight-check is public).
	@bash scripts/verify.sh harness

# THE TEETH ASSERT WHAT A GATE SAYS, SO THEY PIN HOW IT SAYS IT.
#
# gate-lib switches format on GITHUB_ACTIONS: `::error::`/`::warning::` on
# STDOUT under Actions, coloured `FAIL`/`WARN` on STDERR otherwise. Teeth that
# grep for the message therefore passed on every laptop and failed on the
# runner — `check-spec-verify-refs` T10 did exactly that on 2026-08-20, and it
# was found only after a push, because nothing local ran the teeth in
# annotation mode.
#
# Pinned empty here rather than fixed in that one script: a self-test asserts
# CONTENT, and the annotation format is presentation owned by CI. One line
# makes all 32 tooth scripts format-stable instead of leaving the next one to
# rediscover this. The annotation path itself is then exercised by exactly one
# dedicated tooth in scripts/verify.sh — without it, pinning here would mean
# nothing checks that `::error::` is emitted correctly at all.
# ONE GUARD, DERIVED — not seven hand-written copies plus the ones nobody wrote.
#
# Seven of these invocations used to carry their own `if [ -f ... ]` block and
# the rest did not, because the guard was added one script at a time, each time
# after that script's absence had already broken a public checkout.
# check-dashboard-props.sh and check-card-content.sh are both on the
# publisher's STRIP list and never got one: v0.24.0's THIRD candidate died in
# CI with `Error 127` on the first of them, on a tree whose own `make ceiling-check`
# was green — because the retired `candidate.sh --check-only` ran only `make ceiling-check` and CI runs
# `make ceiling-check` AND this target.
#
# An ABSENT tooth is announced and skipped. A PRESENT tooth that fails still
# fails. Adding a script to either list below inherits the guard, so the next
# private tooth cannot repeat this — the list names WHAT to run, never how to
# survive its own absence.
#
# STAYS A HAND-TYPED LIST — never derived the way HARNESS_TESTS above now is
# (computed-not-listed-2026-08 P9 spec 11 §2). A derived membership predicate
# here can be wrong in the direction that produces a FALSE GREEN: a script
# that does not actually dispatch on --teeth still exits 0 when run as
# `bash script --teeth` (it just ignores the flag and runs its ordinary
# check), so a vacuous tooth is indistinguishable from a passing one —
# over-inclusion here is a lie, where under-inclusion is only a measurable
# gap. So this list is instead GATED: `make harness-roster-check` (scripts/check-
# harness-roster.sh) computes the same "does this script dispatch on
# --teeth" universe this comment describes by hand and refuses when a
# dispatching script is absent from here with no written excuse — the
# `ci-parity-audit-check` shape (a set difference, named), never a stored count.
#
# Fourteen entries below were added in the SAME commit that shipped that
# gate, all measured (never copied from a stale doc) and all individually
# confirmed to pass their own `bash <script> --teeth`: the twelve
# scripts/check-cross-layer-test-import-ceiling.sh through
# scripts/ci-parity.sh, plus docs/runbooks/feedback-carry.sh (found only by
# re-deriving the universe rather than trusting spec 11 §1's own table, per
# that spec's §11 amendment) and scripts/check-harness-roster.sh itself —
# the new gate found its own script unrostered on its first real run.
HARNESS_TEETH := \
  scripts/site-check.sh \
  scripts/check-plugin-manifests.sh \
  scripts/check-verdict-exit-mapping.sh \
  scripts/check-flaky-tests.sh \
  scripts/lib/gate-lib.sh \
  scripts/check-projection.sh \
  scripts/release-postflight.sh \
  scripts/verify.sh \
  scripts/check-frozen-allowlist.sh \
  scripts/check-release-record.sh \
  scripts/ci-changes.sh \
  scripts/check-runner-economics.sh \
  scripts/feedback-intake-policy.sh \
  scripts/check-gosec-scope.sh \
  scripts/release-preflight.sh \
  scripts/check-dashboard-cards.sh \
  scripts/check-dashboard-derivation.sh \
  scripts/check-view-vocabulary.sh \
  scripts/check-dashboard-props.sh \
  scripts/check-card-content.sh \
  scripts/check-pendency-uniqueness.sh \
  scripts/check-notify-workflow.sh \
  scripts/check-notify-secrets.sh \
  scripts/check-release-notes-freshness.sh \
  scripts/check-roadmap-release-decisions.sh \
  scripts/check-provider-tier-deferral.sh \
  scripts/check-unmeasured-reach.sh \
  scripts/bump-space-template.sh \
  scripts/check-readme.sh \
  scripts/dashboard-template-drift.sh \
  docs/runbooks/publish-to-public.sh \
  docs/runbooks/feedback-sync.sh \
  scripts/check-feedback-corpus.sh \
  scripts/check-spec-verify-refs.sh \
  scripts/check-feature-lint.sh \
  scripts/check-skill-citations.sh \
  scripts/check-cross-surface-citations.sh \
  scripts/check-operational-confidence.sh \
  scripts/check-error-codes.sh \
  scripts/check-lane-declarations.sh \
  scripts/check-notify-selector-coverage.sh \
  scripts/check-mcp-schema-decodable.sh \
  scripts/check-refusal-ratchet.sh \
  scripts/check-release-note-detect.sh \
  scripts/check-prose-roster.sh \
  scripts/check-cross-layer-test-import-ceiling.sh \
  scripts/check-deadcode-ceiling.sh \
  scripts/check-discard-ceiling.sh \
  scripts/check-human-gates.sh \
  scripts/check-import-rule-coverage.sh \
  scripts/check-loop-coverage.sh \
  scripts/check-loop-reachability.sh \
  scripts/check-prose-coverage.sh \
  scripts/check-render-ledger.sh \
  scripts/check-usage-workflow.sh \
  scripts/check-vocabulary-carriers.sh \
  scripts/ci-parity.sh \
  docs/runbooks/feedback-carry.sh \
  scripts/check-harness-roster.sh \
  scripts/check-mcp-publish-preconditions.sh

# DERIVED, not hand-typed (computed-not-listed-2026-08 P9, AC-1). Every file
# under scripts/tests/*_test.sh is a teeth test BY CONSTRUCTION — it is what
# the directory is for, it takes no argument, and it is run as `bash "$$s"`
# below. A wildcard cannot over-include the way a hand-typed HARNESS_TEETH
# entry could (see that variable's own header for why THAT one stays a
# list): there is no shape a file could take under this directory that would
# make deriving membership from its mere presence wrong. Three files were
# found missing from the old hand-typed roster the day this was written —
# check_render_ledger_test.sh, check_skill_citations_test.sh,
# check_usage_workflow_test.sh — and a fourth was added by hand to BOTH
# rosters on the same day this spec was filed about exactly that
# (check_verdict_exit_mapping_test.sh, spec 11 §11's amendment). This line
# is what makes the next one unnecessary.
HARNESS_TESTS := $(sort $(wildcard scripts/tests/*_test.sh))

# A COST list, not a membership list (release-speed P5, spec 05 T3): teeth that
# share state with another tooth run after both pools, serially. Filled from the
# probe in audits/p5-teeth-independence.md. A name that is not in HARNESS_TEETH
# is refused by scripts/lib/harness-run.sh check-serial.
HARNESS_TEETH_SERIAL :=

harness-teeth-test: export GITHUB_ACTIONS :=
harness-teeth-test:
	@bash scripts/lib/harness-run.sh check-serial "$(HARNESS_TEETH_SERIAL)" "$(HARNESS_TEETH)" || exit 1
	@rc=0; \
	bash scripts/lib/harness-run.sh teeth $(filter-out $(HARNESS_TEETH_SERIAL),$(HARNESS_TEETH)) || rc=1; \
	bash scripts/lib/harness-run.sh tests $(HARNESS_TESTS) || rc=1; \
	HARNESS_TEETH_JOBS=1 bash scripts/lib/harness-run.sh teeth $(HARNESS_TEETH_SERIAL) || rc=1; \
	exit $$rc

# Old goal names, one release each (standards/make.md §1 Renames): `<old>: <new>`, no recipe, and the row
# `<old> ... alias of <new>` in config/goals.list. The release step goal-aliases-gone deletes them.
_harness-check: harness-teeth-test
_print-repo-gates: repo-gates-list
_print-repo-gates-slow: repo-gates-slow-list
card-content: card-content-check
check-validators: validators-check
ci-parity: ci-parity-check
ci-parity-audit: ci-parity-audit-check
ci-parity-docker: ci-parity-check-docker
classify-guard: classify-check
contract-carried-set: contract-carried-set-check
coverage: coverage-test
cross-layer-test-import-ceiling: cross-layer-imports-check
cross-surface-citations: cross-surface-citations-check
dashboard-cards: dashboard-cards-check
dashboard-derivation: dashboard-derivation-check
dashboard-props: dashboard-props-check
dashboard-template-drift: dashboard-drift-check
deadcode-ceiling: deadcode-ceiling-check
deliver: deliver-install
discard-ceiling: discard-ceiling-check
error-codes: error-codes-check
event-writer-receipts: event-writer-receipts-check
feedback-corpus: feedback-corpus-check
feedback-sync: feedback-pull
frozen-allowlist: frozen-allowlist-check
go-project-gates: go-project-check
gosec-scope: gosec-scope-check
harness-present: harness-present-check
harness-roster: harness-roster-check
human-gates: human-gates-check
import-rule-coverage: import-rule-coverage-check
# devkit-workaround: FB-1572 — the old goal lane keeps no alias of lane-list: check-goals reads the managed GNUmakefile's prose "make skips whatever waits on a red lane" as a call of it.
lane-declarations: lane-declarations-check
lane-run-strict: lane-strict-run
linux-cli: linux-cli-build
live-e2e-evidence: live-e2e-evidence-check
localserver-readonly-routes: localserver-routes-check
loop-coverage: loop-coverage-check
loop-reachability: loop-reachability-check
mcp-schema-decodable: mcp-schema-decodable-check
notify-secrets: notify-secrets-check
notify-selector-coverage: notify-selectors-check
notify-workflow: notify-workflow-check
npm-audit: npm-audit-scan
operational-confidence-guard: operational-confidence-check
operational-projection-single-source: operational-projection-check
pendency-uniqueness: pendency-uniqueness-check
pipefail-early-exit: pipefail-early-exit-check
plugin-manifests: plugin-manifests-check
projection: projection-check
projection-contract: projection-contract-check
prose-coverage: prose-coverage-check
prose-roster: prose-roster-check
provider-tier-deferral: provider-tier-deferral-check
publish-teeth: publish-teeth-test
release-carry: release-carry-check
release-note-detect: release-note-detect-check
release-notes-freshness: release-notes-freshness-check
release-postflight: release-postflight-check
release-preflight: release-preflight-check
release-record: release-record-check
render-ledger: render-ledger-check
roadmap-release-decisions: roadmap-decisions-check
runner-economics: runner-economics-check
site-check-teeth: site-teeth-test
skill-citations: skill-citations-check
space-template-baseline: space-template-ratchet
spec-verify-refs: spec-verify-refs-check
test-scoped: scoped-test
tools: tools-install
unmeasured-reach: unmeasured-reach-check
usage-workflow: usage-workflow-check
verdict-exit-mapping: verdict-exit-mapping-check
view-vocabulary: view-vocabulary-check
vocabulary-carriers: vocabulary-carriers-check
vulncheck: vuln-scan
web-dist: web-dist-check
web-quality: web-quality-check
work-checkpoint-schema: work-checkpoint-schema-check
