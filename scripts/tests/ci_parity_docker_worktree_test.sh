#!/usr/bin/env bash
# size: medium: a real git repo and a real linked worktree, no container started
# Teeth for scripts/ci-parity-docker.sh's linked-worktree mount.
#
# The script mounts "$ROOT:/src:ro". In a linked worktree "$ROOT/.git" is a FILE
# (`gitdir: <main>/.git/worktrees/<name>`), an absolute host path the container does not
# have, so the entrypoint said "/src is not a git checkout" and `make container-check`
# could not run from any worktree (measured 2026-12-12). The fix mounts the common git dir
# read-only at the same absolute path. PARITY_PRINT_GIT_MOUNT=1 is the script's seam: it
# prints that path (or nothing) and exits before docker is touched, so each case below
# runs the REAL script in a real fixture repository and asserts the mount it would add.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)"
SCRIPT="$ROOT/scripts/ci-parity-docker.sh"
ENTRYPOINT="$ROOT/scripts/ci-parity-entrypoint.sh"
WORK="$(mktemp -d)"
WORK="$(cd "$WORK" && pwd -P)"
trap 'rm -rf "$WORK"' EXIT

# The fixture must not inherit the operator's git config (signing, hooks).
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1

fail() {
  echo "ci-parity-docker-worktree-test: FAIL — $*" >&2
  exit 1
}

mount_for() { # $1 checkout dir -> the extra mount the script would add
  (cd "$1" && PARITY_PRINT_GIT_MOUNT=1 bash "$SCRIPT")
}

MAIN="$WORK/main"
LINKED="$WORK/linked"
git init -q "$MAIN"
git -C "$MAIN" -c user.name=t -c user.email=t@example.invalid commit -q --allow-empty -m seed
git -C "$MAIN" worktree add -q "$LINKED" -b linked-lane

# Green baseline first: a main checkout needs no extra mount, its .git is inside /src.
got="$(mount_for "$MAIN")"
[ -z "$got" ] || fail "main checkout must add no mount, got: $got"

# The linked worktree: .git is a file, and the common dir is outside the root.
[ -f "$LINKED/.git" ] || fail "fixture: the linked worktree's .git must be a file"
got="$(mount_for "$LINKED")"
[ "$got" = "$MAIN/.git" ] || fail "linked worktree must mount its common dir $MAIN/.git, got: '$got'"

# The mount must make the pointer resolve: the gitdir the .git file names lies inside it.
pointer="$(sed -n 's/^gitdir: //p' "$LINKED/.git")"
case "$pointer/" in
  "$got"/*) ;;
  *) fail "the .git pointer $pointer is not inside the mounted $got" ;;
esac

# A subdirectory of the linked worktree resolves to the same root and the same mount.
mkdir -p "$LINKED/sub/dir"
got="$(mount_for "$LINKED/sub/dir")"
[ "$got" = "$MAIN/.git" ] || fail "a subdirectory of the worktree must mount $MAIN/.git, got: '$got'"

# The entrypoint must accept a .git FILE, or the mount above buys nothing.
if grep -qF -- '[ -d "$SRC/.git" ]' "$ENTRYPOINT"; then
  fail "the entrypoint still refuses a .git file ([ -d \"\$SRC/.git\" ])"
fi
grep -qF -- '[ -e "$SRC/.git" ]' "$ENTRYPOINT" || fail "the entrypoint must test [ -e \"\$SRC/.git\" ]"

echo "ci-parity-docker-worktree-test: PASS"
