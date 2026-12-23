#!/usr/bin/env bash
# size: medium: a real git repo, the real rsync and the real entrypoint; go and node are stubs, no container started
# Teeth for the exclude list in scripts/ci-parity-entrypoint.sh.
#
# `.a2a/config.yaml` is tracked (the a2a channel config) while the rest of `.a2a/` (cache, tools)
# is not. The list used to exclude the whole directory, so the synced copy lacked a tracked file
# and the entrypoint refused the run ("an exclude names a tracked path"): `make container-check`
# exited 1. The class is a tracked file under an excluded directory. This runs the REAL
# entrypoint over a fixture repository that has one, and asserts both halves of the rule: the
# tracked file is synced, the untracked content stays out of the copy and a copy-side cache
# survives the sync and the clean.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)"
ENTRYPOINT="$ROOT/scripts/ci-parity-entrypoint.sh"
TMP="$(mktemp -d)"
TMP="$(cd "$TMP" && pwd -P)"
trap 'rm -rf "$TMP"' EXIT

fail() {
  echo "ci-parity-entrypoint-excludes-test: FAIL — $*" >&2
  exit 1
}

command -v rsync >/dev/null || fail "rsync is required: the entrypoint syncs with it"

# The fixture must not inherit the operator's git config (signing, hooks); the entrypoint's
# `git config --global` needs a file it may write.
export GIT_CONFIG_GLOBAL="$TMP/gitconfig" GIT_CONFIG_NOSYSTEM=1
: > "$GIT_CONFIG_GLOBAL"

SRC="$TMP/src"
COPY="$TMP/copy"
STATE="$TMP/state"
BIN="$TMP/bin"
mkdir -p "$SRC/.a2a/cache" "$SRC/.a2a/tools" "$SRC/scripts" "$COPY/.a2a" "$BIN"

git init -q "$SRC"
printf 'channel: demo\n' > "$SRC/.a2a/config.yaml"
printf '#!/usr/bin/env bash\nexit 0\n' > "$SRC/scripts/check-deadcode-ceiling.sh"
printf '/.a2a/*\n!/.a2a/config.yaml\n' > "$SRC/.gitignore"
printf 'untracked\n' > "$SRC/.a2a/cache/blob"
printf 'untracked\n' > "$SRC/.a2a/tools/bin"
git -C "$SRC" add .gitignore .a2a/config.yaml scripts/check-deadcode-ceiling.sh
git -C "$SRC" -c user.name=t -c user.email=t@example.invalid commit -q -m seed

# What the container's own cache would hold before the sync: it must survive it.
printf 'warm\n' > "$COPY/.a2a/warm"

# A tree `kit-tree-prepare` served holds web/node_modules as a LINK to a host path (mk/web.mk). An exclude with a
# trailing slash matches only a directory, so the link would replace the container's own install in the copy.
mkdir -p "$SRC/web" "$COPY/web/node_modules/linux-only" "$TMP/host-install"
ln -s "$TMP/host-install" "$SRC/web/node_modules"

# The entrypoint provisions after the sync (module cache, toolchain banner); none of that is
# under test, so go and node answer and do nothing.
printf '#!/usr/bin/env bash\n[ "${1:-}" = version ] && echo "go version go0 test/test"\nexit 0\n' > "$BIN/go"
printf '#!/usr/bin/env bash\necho v0\n' > "$BIN/node"
chmod +x "$BIN/go" "$BIN/node"

log="$TMP/run.log"
if ! PATH="$BIN:$PATH" GOCACHE="$TMP/gocache" PARITY_SRC="$SRC" PARITY_WORK="$COPY" PARITY_STATE="$STATE" \
  bash "$ENTRYPOINT" true >"$log" 2>&1; then
  sed 's/^/  | /' "$log" >&2
  fail "the entrypoint refused a repository whose tracked .a2a/config.yaml sits under an excluded directory"
fi

[ -f "$COPY/.a2a/config.yaml" ] || fail "the tracked .a2a/config.yaml must be in the synced copy"
cmp -s "$SRC/.a2a/config.yaml" "$COPY/.a2a/config.yaml" || fail "the synced .a2a/config.yaml differs from the source"
[ ! -e "$COPY/.a2a/cache" ] || fail "the untracked .a2a/cache must stay out of the copy"
[ ! -e "$COPY/.a2a/tools" ] || fail "the untracked .a2a/tools must stay out of the copy"
[ -f "$COPY/.a2a/warm" ] || fail "a cache already in the copy's .a2a/ must survive the sync and the clean"
[ ! -L "$COPY/web/node_modules" ] && [ -d "$COPY/web/node_modules/linux-only" ] ||
  fail "a linked web/node_modules in the source must stay out of the copy: the container's own install was replaced"

echo "ci-parity-entrypoint-excludes-test: PASS"
