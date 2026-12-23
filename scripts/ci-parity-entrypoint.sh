#!/usr/bin/env bash
# ci-parity-entrypoint.sh — runs INSIDE the parity container, never on a host.
#
# The host repository is mounted READ-ONLY at /src and synced into /work, a
# named volume. That indirection is not caution for its own sake; three
# collisions make a writable bind mount wrong:
#
#   • `make ceiling-check` builds ./a2a. In the container that is an ELF binary, and it
#     would overwrite the host's Mach-O one — every subsequent host-side gate
#     then dies with "exec format error" and blames the wrong thing.
#   • web/node_modules carries darwin/arm64 native builds. Linux npm would
#     either refuse them or replace them, breaking the host afterwards.
#   • web/dist, coverage.out and test-results would land in the host tree as
#     Linux artefacts of a run nobody asked to keep.
#
# /work being a named volume also means node_modules, the Go build cache and the
# module cache survive between runs, so a second parity run is minutes rather
# than a rebuild.
#
# What is NOT excluded, and why it matters: .git. `check-feedback-corpus` reads
# `refs/remotes/public/feedback-hub`, `gitleaks git` walks history, and
# `lane-strict-run` derives its file set from `git diff HEAD~1`. A fresh clone
# would carry none of those, so the copy is a copy, refs included.
set -euo pipefail

SRC=${PARITY_SRC:-/src}
WORK=${PARITY_WORK:-/work}
# Container state lives OUTSIDE the tree under judgement. It used to be a
# `.parity-npm-stamp` at the work root, and `classify-guard` refused it on
# sight — correctly: an unclassified top-level entry is exactly what that gate
# exists to catch, and a harness that adds files to the tree it is judging is
# measuring itself. Its own volume, so the copy stays byte-faithful to /src.
STATE=${PARITY_STATE:-/parity-state}

# THE GO CACHES ARE THE KIT'S, as in CI (devkit R-356): the paths mk/kit-go.mk exports to every
# recipe, where ci-parity-docker.sh mounts the two named volumes. Exported here for the steps
# below that run outside make (`go mod download`, the deadcode prime), which must fill the module
# cache `make` later reads with GOPROXY=off. A caller's own value wins (the excludes test sets one).
export GOCACHE="${GOCACHE:-$HOME/.devkit/cache/go-build}"
export GOMODCACHE="${GOMODCACHE:-$HOME/.devkit/cache/go-mod}"

[ -d "$SRC/.git" ] || { echo "parity: $SRC is not a git checkout — the host repo must be mounted read-only there." >&2; exit 1; }

excludes=$(mktemp)
trap 'rm -f "$excludes"' EXIT
# EVERY LINE HERE MUST BE UNTRACKED. `/integrations/` was on this list until
# 2026-08-20 for its size (564MB) — and it is a tracked directory: only 352KB
# across 40 files is tracked, the rest is four ignored build trees. So
# `git ls-files` in the copy named files that were not there, and
# `check-notify-secrets` reported that grep rejected all fourteen of its secret
# shapes (exit 2 is grep's "a file could not be read", not "bad pattern").
# Exclude the ignored subtrees by name, never their tracked parent.
#
# web/.astro/, web/src/generated/ and web/.lighthouse/ are ignored trees the
# host's build rewrites (astro removes and recreates .astro/). Since P10 that
# build runs WHILE this sync does, and a file that vanishes mid-transfer makes
# rsync exit 24; `git clean -ffdx` would drop them from the copy anyway.
#
# web/node_modules has no trailing slash: a tree `kit-tree-prepare` served holds it as a LINK
# (mk/web.mk), which a `dir/` pattern does not match.
#
# `.a2a/` is the mixed case: `.a2a/config.yaml` is tracked (the a2a channel config) and the rest
# of the directory (cache, tools) is not. So the directory is not excluded, its children are,
# and rsync takes the first rule that matches: the `+` line for the tracked file goes before
# the `- /.a2a/*` line. A new tracked file under `.a2a/` needs its own `+` line above it; the
# deleted-files check below refuses the run until it has one.
cat > "$excludes" <<'EXCL'
+ /.a2a/config.yaml
- /.a2a/*
/dist/
/a2a
/coverage.out
integrations/macos-notifier/.build/
integrations/macos-notifier/dist/
integrations/vscode/dist/
integrations/vscode/node_modules/
web/node_modules
web/dist/
web/.astro/
web/src/generated/
web/.lighthouse/
web/test-results/
web/playwright-report/
EXCL

echo "parity: syncing $SRC → $WORK"
# --delete keeps /work honest about deletions on the host. Excluded paths are
# protected from it by default (that is rsync's rule, and it is the reason
# node_modules and the npm stamp survive the sync).
rsync -a --delete --exclude-from="$excludes" "$SRC/" "$WORK/"

cd "$WORK"

# git refuses to operate on a tree it thinks belongs to someone else. The copy
# is root-owned inside a container nobody else touches, so the declaration is
# accurate rather than a workaround.
git config --global --add safe.directory "$WORK"

# THE COPY MUST BE THE REPOSITORY. An exclude that names a tracked path leaves
# `git ls-files` describing files that are not on disk, and gates that walk the
# tracked set then fail for reasons that have nothing to do with the repo — the
# defect above, found the expensive way. Deletions relative to the host tree are
# the exact signature, so they are refused here rather than diagnosed later.
deleted="$(git -C "$WORK" ls-files --deleted | sed -n '1,20p')"
if [ -n "$deleted" ]; then
  echo "parity: the synced copy is missing tracked files — an exclude names a tracked path:" >&2
  printf '%s\n' "$deleted" | sed 's/^/  /' >&2
  echo "  Fix the exclude list in scripts/ci-parity-entrypoint.sh; this run would judge a tree that is not the repository." >&2
  exit 1
fi

# A FRESH CHECKOUT IS THE THING CI JUDGES, SO THAT IS WHAT THIS JUDGES. rsync
# copies the host's WORKING TREE, untracked build output included, and on
# 2026-08-20 that hid a live defect: `npm run check:unit` reads
# web/src/generated/demo.json and web/public/demo-data.json, both generated and
# both gitignored. Every developer has them, so the suite passed here and in
# this container — and failed the moment ci.yml's `web` job ran it on a clean
# runner for the first time.
#
# `git clean` puts the copy back to tracked-files-only. node_modules is the one
# exclusion, because reinstalling 350MB per run buys nothing and its absence is
# not the fidelity being bought.
echo "parity: removing untracked files — CI checks out, it does not inherit a working tree"
# .cache holds the kit's per-repo caches (mk/kit-go.mk puts golangci's there), and the Go caches
# are in the volumes mounted at the kit's paths, which `git clean` never reaches. CI arrives with
# those restored by actions/cache, so keeping them IS the parity; cleaning them would rebuild the
# world every run for no fidelity gained. .a2a holds verify.sh's own caches and stays for the
# same reason; its one tracked file, config.yaml, is synced above and is never what `git clean` removes.
git -C "$WORK" clean -ffdxq -e web/node_modules -e .a2a -e .cache
# What provisioning below must leave alone. Compared, not asserted empty: a host
# working tree with edits is a legitimate subject when iterating on a parity red.
# --full-index because the bare form abbreviates the blob ids to a length git picks
# per process: on 2026-10-31 the first diff after the sync printed nine digits and
# every later one eight, so an unchanged docs edit stopped the run here.
tracked_before=$(git -C "$WORK" diff --full-index | sha256sum)

# Kept is not unbounded. verify.sh caps the host's build cache, but in CI mode
# it never purges GOCACHE (that is the runner's), so this one grew unchecked:
# 4.6 GB measured on 2026-10-29. Same cap as the host's (devkit dev-env §1),
# purged with the tool's own command.
gocache_cap_kib=$((5 * 1024 * 1024))
if [ -d "$GOCACHE" ] && [ "$(du -sk "$GOCACHE" | cut -f1)" -gt "$gocache_cap_kib" ]; then
  echo "parity: $GOCACHE is over its ${gocache_cap_kib} KiB cap; go clean -cache"
  go clean -cache
fi

# `npm ci` only when the lockfile actually changed. CI runs it unconditionally
# because its runner starts empty; here the volume persists, and reinstalling
# 350MB per run buys nothing.
lock="$WORK/web/package-lock.json"
if [ -f "$lock" ]; then
  mkdir -p "$STATE"
  want=$(sha256sum "$lock" | cut -d' ' -f1)
  have=$(cat "$STATE/npm-stamp" 2>/dev/null || true)
  if [ "$want" != "$have" ] || [ ! -d "$WORK/web/node_modules" ]; then
    echo "parity: npm ci (lockfile changed or node_modules absent)"
    (cd "$WORK/web" && npm ci)
    printf '%s' "$want" > "$STATE/npm-stamp"
  else
    echo "parity: npm ci skipped — lockfile unchanged since the last run"
  fi
fi

# CI provisions the module cache with `go mod download` before any gate runs;
# `make ceiling-check` then sets GOPROXY=off deliberately, so the ceiling is offline.
# Without this the container reached all 37 repo gates green and then died on
# "module lookup disabled by GOPROXY=off" — a provisioning gap reported as a
# build failure. The bare form, as CI runs it: `all` added 363 lines to go.sum on
# every run from 2026-08-20, so the suite judged a go.sum git does not hold and a
# missing checksum could not go red here. Measured 2026-10-30 on an empty module
# cache: the bare form builds every package offline, the livee2e tag included.
echo "parity: priming the module cache"
(cd "$WORK" && GOPROXY="${PARITY_GOPROXY:-https://proxy.golang.org,direct}" go mod download)

# CI's next provisioning step, for the same reason: the deadcode oracle resolves
# its OWN module graph, so `go mod download` never fetches it, and the gate reads
# it offline. This container used to get it only by luck, from a warm module
# volume; on 2026-10-30 a volume recreated the day before made deadcode-ceiling
# UNMEASURED inside the v0.27.1 ship gate.
echo "parity: priming the deadcode oracle"
(cd "$WORK" && GOPROXY_PRIME="${PARITY_GOPROXY:-https://proxy.golang.org,direct}" bash scripts/check-deadcode-ceiling.sh --prime)

# Everything above provisions; nothing above may change what is judged. A change
# here is a defect in this script, so it stops before any gate reads the tree.
if [ "$(git -C "$WORK" diff --full-index | sha256sum)" != "$tracked_before" ]; then
  echo "parity: provisioning changed tracked files, so the suite would judge a tree git does not hold:" >&2
  git -C "$WORK" diff --stat >&2
  exit 2
fi

echo "parity: $(uname -s)/$(uname -m) · go $(go version | awk '{print $3}') · node $(node --version) · awk $(awk --version 2>&1 | sed -n '1p')"
exec "$@"
