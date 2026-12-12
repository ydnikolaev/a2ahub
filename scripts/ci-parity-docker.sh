#!/usr/bin/env bash
# ci-parity-docker.sh — run the CI-parity suite under ubuntu + GNU userland.
#
# `make ci-parity` answers "does every command CI runs also run here?".
# This answers the question underneath it: "and does running it there give the
# same verdict?" See scripts/ci-parity.Dockerfile for exactly what that proves
# and — just as important — what it does not (it is not amd64 parity, and it is
# not the macos-15 half of CI, which the host run covers).
#
# NOT auto-selectable by `make lane`: it needs a Docker daemon, it pulls a base
# image on first build, and it runs the full ceiling inside the container.
# Reached only through `make ci-parity-docker`, and named in the release runbook
# as a ship gate, never a commit gate.
#
# Usage:
#   bash scripts/ci-parity-docker.sh                 # the full parity suite
#   bash scripts/ci-parity-docker.sh make ceiling-check      # one gate, same image
#   bash scripts/ci-parity-docker.sh bash            # a shell, to reproduce a red
set -euo pipefail

ROOT="$(git rev-parse --show-toplevel)"
cd "$ROOT"

# A LINKED WORKTREE'S `.git` IS A FILE: `gitdir: <main>/.git/worktrees/<name>`, an absolute
# HOST path. Mounting only $ROOT at /src leaves that pointer dangling in the container, so
# git there sees no repository. Prints the common git dir when it lies outside $ROOT (the
# linked-worktree case) so it can be mounted read-only at the SAME absolute path, which is
# what makes the pointer resolve; prints nothing for a main checkout (its .git is inside
# $ROOT, already mounted). Class: any checkout whose git data lives outside its top level.
parity_git_common_dir() {
  local common
  common="$(cd "$(git rev-parse --git-common-dir)" && pwd -P)"
  case "$common/" in
    "$ROOT"/*) ;;
    *) printf '%s\n' "$common" ;;
  esac
}
# Teeth seam (scripts/tests/ci_parity_docker_worktree_test.sh): name the extra mount and
# stop, before docker or the SSOT derivations below are reached.
if [ "${PARITY_PRINT_GIT_MOUNT:-}" = 1 ]; then
  parity_git_common_dir
  exit 0
fi
GIT_COMMON_DIR="$(parity_git_common_dir)"

# shellcheck source=lib/gate-lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/gate-lib.sh"

IMAGE=${PARITY_IMAGE:-a2ahub-ci-parity:local}
# A fixed, repo-named container rather than docker's random two-word name: this
# thing runs for twenty minutes and shows up in Docker Desktop next to every
# other project's containers, where `flamboyant_hoover` tells nobody what it is
# or whether it is safe to stop.
# ONE SHARED VOLUME MUST IMPLY ONE CONTAINER NAME, and that is the whole
# guarantee — the volume check below is only the friendly message.
#
# `docker run --name X` is ATOMIC at the daemon: a duplicate name is refused no
# matter how narrow the race. The volume check cannot be, because it is a CHECK
# and not an ACQUISITION: between it and `docker run` sits the image build,
# which is seconds warm and minutes cold. Two invocations that both pass the
# check both proceed.
#
# `PARITY_CONTAINER` used to decouple the name from the volume, and that is the
# hole BOTH people on this machine walked through on 2026-08-22 — three times
# between them, with names like a2ahub-flake-gt and a2ahub-gt2 — while mounting
# the same /work and rsync --delete-ing over each other's live runs. Removing
# the override is the fix; the guard below stays for the message it gives.
CONTAINER=a2ahub-ci-parity

# ── Derive every toolchain version from the repository's own SSOT. ────────────
# Nothing below is a constant. Each read fails closed with the file it was
# supposed to find the answer in, because an empty build arg would otherwise
# become a stale pin baked into an image that then tests the wrong compiler
# while reporting green — the precise defect class this harness exists to close.
die() { printf 'ci-parity-docker: %s\n' "$1" >&2; exit 1; }

GO_VERSION="$(awk '$1 == "go" && $2 ~ /^[0-9]+\.[0-9]+\.[0-9]+$/ { print $2; exit }' go.mod)"
[ -n "$GO_VERSION" ] || die "go.mod names no patch-level go directive — \`make workflow-lint\` refuses the same thing and explains why."

NODE_MAJOR="$(grep -hoE '^[[:space:]]*node-version:[[:space:]]*[0-9]+' .github/workflows/*.yml \
  | grep -oE '[0-9]+$' | sort -u)"
[ -n "$NODE_MAJOR" ] || die "no workflow declares a node-version — nothing to derive Node from."
[ "$(printf '%s\n' "$NODE_MAJOR" | wc -l | tr -d ' ')" = 1 ] \
  || die "workflows disagree on Node major ($(printf '%s' "$NODE_MAJOR" | tr '\n' ' ')) — the container cannot be parity with two of them."

GITLEAKS_VERSION="$(grep -oE 'GITLEAKS_VERSION:[[:space:]]*[0-9]+(\.[0-9]+)*' .github/workflows/gitleaks.yml \
  | sed -n '1p' | grep -oE '[0-9]+(\.[0-9]+)*')"
[ -n "$GITLEAKS_VERSION" ] || die ".github/workflows/gitleaks.yml declares no GITLEAKS_VERSION."

GOLANGCI_VERSION="$(grep -hoE 'golangci-lint/v[0-9]+(\.[0-9]+)*/install\.sh' .github/workflows/*.yml \
  | sed -E 's#golangci-lint/(v[0-9.]+)/install\.sh#\1#' | sort -u)"
[ -n "$GOLANGCI_VERSION" ] || die "no workflow installs golangci-lint — \`make ceiling-check\` refuses without it, so the image needs the version CI uses."
[ "$(printf '%s\n' "$GOLANGCI_VERSION" | wc -l | tr -d ' ')" = 1 ] \
  || die "workflows disagree on the golangci-lint version ($(printf '%s' "$GOLANGCI_VERSION" | tr '\n' ' '))."

ACTIONLINT_VERSION="$(grep -hoE 'actionlint@v[0-9]+(\.[0-9]+)*' .github/workflows/*.yml \
  | sed 's/.*@//' | sort -u)"
[ -n "$ACTIONLINT_VERSION" ] || die "no workflow installs a pinned actionlint — \`make workflow-lint\` needs one in the image."
[ "$(printf '%s\n' "$ACTIONLINT_VERSION" | wc -l | tr -d ' ')" = 1 ] \
  || die "workflows disagree on the actionlint version ($(printf '%s' "$ACTIONLINT_VERSION" | tr '\n' ' '))."

PLAYWRIGHT_VERSION="$(jq -r '.packages["node_modules/@playwright/test"].version // empty' web/package-lock.json 2>/dev/null || true)"
[ -n "$PLAYWRIGHT_VERSION" ] || die "web/package-lock.json resolves no @playwright/test version — the browser layer would not match the suite that runs against it."

printf 'ci-parity-docker: go %s · node %s · gitleaks %s · golangci-lint %s · actionlint %s · playwright %s\n' \
  "$GO_VERSION" "$NODE_MAJOR" "$GITLEAKS_VERSION" "$GOLANGCI_VERSION" "$ACTIONLINT_VERSION" "$PLAYWRIGHT_VERSION"

command -v docker >/dev/null 2>&1 || die "docker is not on PATH."
docker info >/dev/null 2>&1 || die "the Docker daemon is not reachable — start Docker Desktop."

# ONE NAME for the volume, because the guard and the mount must agree by
# construction — a guard that watches a different string from the one the
# container mounts is the same defect one layer up.
WORK_VOLUME="${WORK_VOLUME:-a2ahub-parity-work}"

holders="$(docker ps --filter "volume=$WORK_VOLUME" --format '{{.Names}}' 2>/dev/null | grep -v "^$CONTAINER$" || true)"
if [ -n "$holders" ]; then
  die "the parity work volume $WORK_VOLUME is in use by: $(printf '%s' "$holders" | tr '\n' ' ')
       Every parity container mounts it at /work and its entrypoint rsyncs --delete over it, so two
       runs corrupt each other's tree mid-check and produce verdicts that mean nothing. Wait for that
       container, or stop it deliberately. Never run two parity containers at once."
fi

# The build context is scripts/, not the repo: the image needs its entrypoint
# and nothing else, and a 3GB context would be sent on every invocation.
docker build \
  --file scripts/ci-parity.Dockerfile \
  --build-arg "GO_VERSION=$GO_VERSION" \
  --build-arg "NODE_MAJOR=$NODE_MAJOR" \
  --build-arg "GITLEAKS_VERSION=$GITLEAKS_VERSION" \
  --build-arg "GOLANGCI_VERSION=$GOLANGCI_VERSION" \
  --build-arg "ACTIONLINT_VERSION=$ACTIONLINT_VERSION" \
  --build-arg "PLAYWRIGHT_VERSION=$PLAYWRIGHT_VERSION" \
  --label dev.a2ahub.owner=a2ahub \
  --label dev.a2ahub.stack=test \
  --tag "$IMAGE" \
  scripts

# Named volumes, not bind mounts: see the entrypoint's header for why the host
# tree is read-only and what would otherwise be clobbered.
# A crashed daemon can leave the name held by a container `--rm` never got to
# remove. Reclaim a dead one; refuse a live one rather than killing a run that
# may be somebody else's.
if state="$(docker inspect --format '{{.State.Running}} {{index .Config.Labels "dev.a2ahub.owner"}}' "$CONTAINER" 2>/dev/null)"; then
  case "$state" in
    true*) die "a container named $CONTAINER is already running — wait for it, or stop it deliberately." ;;
    "false a2ahub") docker rm "$CONTAINER" >/dev/null ;;
    *) die "a stopped container named $CONTAINER carries no dev.a2ahub.owner=a2ahub label, so nothing proves this
       script made it. Inspect it and remove it by hand if it is ours." ;;
  esac
fi

# THE GUARD ABOVE PROTECTS THE NAME. THIS ONE PROTECTS THE RESOURCE, and the
# difference cost a day on 2026-08-22.
#
# `a2ahub-parity-work` is a SHARED MUTABLE ROOT: every parity container mounts
# it at /work, and the entrypoint opens by running `rsync -a --delete "$SRC/"
# "$WORK/"` plus `git clean -ffdxq`. So a second container does not merely
# perturb the first — it rewrites the working directory the first is running
# `make ceiling-check` inside, mid-run, and deletes the git worktree registrations the
# projection depends on. Observed that day: a release gate and a forensics loop
# ran together, the projection's worktree registration was destroyed under it,
# `git ls-files` printed `fatal: not a git repository`, and a gate turned that
# into "no tracked semver releasenotes/*.yaml file found" — which another gate
# turned into a publish-boundary verdict. Three inventions on one corrupted
# measurement, and roughly four container runs whose verdicts meant nothing.
#
# The name guard could not see any of it: `PARITY_CONTAINER=<anything-else>`
# walks straight past it while mounting the very same volume. It was guarding
# the label on the door, not the room.
#
# REFUSE, and name the holder. Deliberately NOT a queue and NOT a fallback to a
# private volume: a silent wait hides that the machine is busy, and a silent
# private volume throws away the warm caches and leaves somebody wondering why
# the suite suddenly takes six minutes longer. Both are the quiet degradations
# this repository keeps paying for.

# WHAT THIS CONTAINER RUNS IS NAMED HERE, NOT INHERITED FROM THE IMAGE.
#
# The Dockerfile's `CMD ["make", "ci-parity"]` was the default until
# 2026-08-21, and it stopped being the right one when the macos-15 delta became
# an executed step rather than an excuse: `make ci-parity` is now audit + the
# portable suite + the macOS delta, and the macOS delta cannot run on Linux —
# it would refuse here, correctly and uselessly, every run.
#
# `--suite` is the userland-portable half: everything CI runs that is not tied
# to a macOS toolchain. It is the composed release gate's PRIMARY phase, and it
# is the container that runs it, because the container is the better judge on
# two axes at once — GNU userland (where every non-notifier CI job actually
# runs) and the TRACKED tree (the entrypoint syncs and `git clean`s, so this
# judges what publishes, while the host judges a working tree carrying
# generated, gitignored files).
#
# An explicit argument still wins, so `bash scripts/ci-parity-docker.sh make ceiling-check`
# and `... bash` keep working exactly as documented above.
if [ "$#" -eq 0 ]; then
  set -- bash scripts/ci-parity.sh --suite
fi

# THE CONTAINER'S PHASE TELEMETRY, BOUND OUT TO THE HOST.
#
# verify.sh derives VERIFY_ROOT from ROOT, and ROOT is /work in here — a named
# volume the host cannot read. So the composed ship gate, which counts phases
# from telemetry, saw ZERO after a container suite that had just executed
# forty-odd of them, and refused to write a receipt: "a suite that executed no
# measurable phase must not report a phase count of 0 as if that were a clean
# result." It was right, and this is what it was missing. Found on the ship
# gate's fourth real run, 2026-08-21, with BOTH phases green.
mkdir -p "$ROOT/.a2a/cache/parity-container"

# THIS SCRIPT OWNS THE BIND, SO IT CLAIMS IT, as /work. The nested lint volume below
# makes docker create its mountpoint inside the bind before the container runs
# anything, so on a fresh directory verify.sh met a non-empty root with no marker and
# refused it. Since that volume landed on 2026-10-27 only a checkout carrying an older
# marker could run the ship gate; a fresh clone died at `make ceiling-check` within seconds.
[ -f "$ROOT/.a2a/cache/parity-container/.a2ahub-verify-cache-v1" ] \
  || verify_cache_marker /work >"$ROOT/.a2a/cache/parity-container/.a2ahub-verify-cache-v1"

# THE LINT CACHE STARTS EMPTY EVERY RUN, because CI's does. actions/setup-go
# restores GOCACHE and the module cache, never the golangci-lint cache, so a
# warm one here judges something CI never sees. And it judged it wrong:
# 2026-10-27 a run on a lint cache the previous run had warmed reported 52
# SA5011 (`if v == nil { t.Fatalf(...) }`) that a cold cache, the same tree and
# the host's warm cache all pass. Cause unreduced. An anonymous volume over the
# bound VERIFY_ROOT gives each run an empty one that `--rm` removes; the cost is
# ~100 s of lint, measured cold 110 s against warm 11 s.

# THE HOST QUEUE'S CONTRACT (~/Developer/_ops/doctrines/heavy-run.md rules 4
# and 5). `make ci-parity-docker` queues itself through GNUmakefile, and the
# grant reaches the container: `--cpus` and GOMAXPROCS never exceed
# HEAVY_RUN_CORES, and `heavy.run` lets the queue charge the container's CPU to
# this run. Outside the queue (HEAVY_RUN_CORES unset) the container is
# unbounded, as before. The owner labels are what a cleanup may delete by.
#
# Twin runs are not possible here by construction, not by the queue: the shared
# work volume above allows one container at a time. A linked worktree is run
# from too (its common git dir is mounted read-only at its host path, see
# parity_git_common_dir), so the merged tree to judge need not be the main checkout.
# The volumes carry the owner label from creation, so a cleanup can find them
# by label and never by name pattern. `dev` volumes are warm caches worth
# keeping; `test` ones hold a run's tree and state. Docker cannot label an
# existing volume, so one found without the label is refused, not adopted.
parity_volume() { # $1 name, $2 stack
  local owner
  if owner="$(docker volume inspect --format '{{index .Labels "dev.a2ahub.owner"}}' "$1" 2>/dev/null)"; then
    [ "$owner" = a2ahub ] || die "volume $1 exists without the dev.a2ahub.owner=a2ahub label, so nothing proves this
       script made it. If it is ours (an older run's), remove it by that exact name: docker volume rm $1"
  else
    docker volume create --label dev.a2ahub.owner=a2ahub --label "dev.a2ahub.stack=$2" "$1" >/dev/null
  fi
}
# THE WORK VOLUME HAS A CEILING. It holds the run's tree and CI's GOCACHE, and
# nothing else removes it: measured 2026-11-10 at 4,786 MB after 12 days, 3,725
# of them the Go build cache. Over PARITY_WORK_CAP_MB it is removed by its exact
# name, only when it carries our owner label, and recreated cold; the next run
# pays the cold Go build once. The probe costs ~2 s (`docker system df -v`, 19 s).
# The container above is refused while running, so nothing has the volume open.
PARITY_WORK_CAP_MB="${PARITY_WORK_CAP_MB:-8192}"
if [ "$(docker volume inspect --format '{{index .Labels "dev.a2ahub.owner"}}' "$WORK_VOLUME" 2>/dev/null)" = a2ahub ]; then
  work_mb="$(docker run --rm --label dev.a2ahub.owner=a2ahub --label dev.a2ahub.stack=test --label dev.a2ahub.lifecycle=on-demand --entrypoint du -v "$WORK_VOLUME":/w:ro "$IMAGE" -sm /w 2>/dev/null | cut -f1)"
  if [ -n "$work_mb" ] && [ "$work_mb" -gt "$PARITY_WORK_CAP_MB" ]; then
    printf 'ci-parity-docker: %s is %s MB, over its %s MB ceiling; removing it, this run starts cold.\n' \
      "$WORK_VOLUME" "$work_mb" "$PARITY_WORK_CAP_MB" >&2
    docker volume rm "$WORK_VOLUME" >/dev/null || die "could not remove $WORK_VOLUME over its ceiling"
  fi
fi
parity_volume "$WORK_VOLUME" test
parity_volume a2ahub-parity-state test
parity_volume a2ahub-parity-gocache dev
parity_volume a2ahub-parity-gomod dev

# --shm-size: Docker's default shared-memory size stops Chromium loading a page.
# Lighthouse then reports CHROME_INTERSTITIAL_ERROR, on every route, and the same
# command with this flag scores the site normally (measured 2026-10-30).
exec docker run --rm -i --shm-size=2g \
  --name "$CONTAINER" \
  --label "heavy.run=${HEAVY_RUN_SLOT:-}" \
  --label dev.a2ahub.owner=a2ahub \
  --label dev.a2ahub.stack=test \
  --label dev.a2ahub.lifecycle=on-demand \
  ${HEAVY_RUN_CORES:+--cpus "$HEAVY_RUN_CORES" -e "GOMAXPROCS=$HEAVY_RUN_CORES"} \
  ${LANE_FILES:+-e LANE_FILES} \
  ${PARITY_TTY:+-t} \
  -v "$ROOT:/src:ro" \
  ${GIT_COMMON_DIR:+-v "$GIT_COMMON_DIR:$GIT_COMMON_DIR:ro"} \
  -v "$WORK_VOLUME":/work \
  -v "$ROOT/.a2a/cache/parity-container:/work/.a2a/cache/verify" \
  -v /work/.a2a/cache/verify/golangci-lint \
  -v a2ahub-parity-state:/parity-state \
  -v a2ahub-parity-gocache:/root/.cache/go-build \
  -v a2ahub-parity-gomod:/root/go/pkg/mod \
  "$IMAGE" "$@"
