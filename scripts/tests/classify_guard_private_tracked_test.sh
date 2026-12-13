#!/usr/bin/env bash
# size: medium: git fixture repositories
# Teeth for the classes scripts/classify-guard.sh gained with devkit adoption
# (D-2, devkit-adoption-2026-12): PRIVATE_TRACKED and PRIVATE_ONLY_FILES (tracked
# in this repo, stripped at publish) and LOCAL_STATE (never tracked, always
# ignored). scripts/tests/classify_guard_test.sh keeps the older checks; this file
# is the other world, one the old file cannot build: its fixtures carry the REAL
# scripts/lib/strip-set.txt, which that file's seed() does not copy, so the
# classes derived from the list exist in them.
#
# One base repository is built once, and each case is a local clone of it. Every
# gate run in this file points CLASSIFY_GUARD_ROOT at one of those clones. None
# runs over the real tree: `make classify-check` owns that run, once per gate
# (#once-per-gate). Case 1 reads the real strip-set.txt and .gitignore with grep
# and `git check-ignore` only.
#
# The fixtures track through the index alone (no commits): the gate reads
# `git ls-files` and the working tree, and a commit adds a fork per case for
# nothing. The real .gitignore is copied, never rewritten by hand, for the reason
# classify_guard_test.sh gives: a hand-written substitute would agree with itself.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)"
GATE="$ROOT/scripts/classify-guard.sh"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

# Hermetic (#hermetic): a developer's global git ignore file may already hide
# `.claude/settings.local.json` (an agent tool writes it there), which would make
# case 5 green for a reason that is not the fixture's. git reads no global or
# system config and no XDG ignore file here.
export HOME="$WORK/home" XDG_CONFIG_HOME="$WORK/xdg" GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null

fail() {
  echo "classify-guard-private-tracked-test: FAIL — $*" >&2
  exit 1
}

# The base: a git repo with the real ignore rules, the real strip set and one
# tracked file that is unambiguously PUBLIC.
BASE="$WORK/base"
mkdir -p "$BASE/scripts/lib"
git -C "$BASE" init -q -b main
cp "$ROOT/.gitignore" "$BASE/.gitignore"
cp "$ROOT/scripts/lib/strip-set.txt" "$BASE/scripts/lib/strip-set.txt"
printf 'placeholder\n' > "$BASE/README.md"
git -C "$BASE" add .gitignore scripts/lib/strip-set.txt README.md
git -C "$BASE" -c user.email=teeth@example.com -c user.name=teeth -c commit.gpgsign=false commit -qm baseline

clone() { # $1 = name -> prints the tree path
  git clone -q --local "$BASE" "$WORK/$1"
  printf '%s' "$WORK/$1"
}

# put <tree> <path> [content]: write a file and stage it with a plain `git add`,
# the way a render lands; a path that .gitignore hides makes this fail loudly.
put() {
  mkdir -p "$(dirname "$1/$2")"
  printf '%s\n' "${3:-x}" > "$1/$2"
  git -C "$1" add -- "$2"
}

# put_forced: the same with -f, the way a leak happens past an ignore rule.
put_forced() {
  mkdir -p "$(dirname "$1/$2")"
  printf '%s\n' "${3:-x}" > "$1/$2"
  git -C "$1" add -f -- "$2"
}

# drop_lines <file> <line>...: remove each whole line from the file, and prove it
# was there (a case whose edit missed would stay green for the wrong reason).
drop_lines() {
  local file="$1" line
  shift
  for line in "$@"; do
    grep -qxF -- "$line" "$file" || fail "fixture edit: '$line' is not a line of $file"
    grep -vxF -- "$line" "$file" > "$file.new" || true
    mv "$file.new" "$file"
  done
}

expect_red() { # $1 = tree, $2 = needle, $3 = label
  local tree="$1" needle="$2" label="$3" output
  if output="$(CLASSIFY_GUARD_ROOT="$tree" bash "$GATE" 2>&1)"; then
    fail "$label stayed GREEN"
  fi
  if ! grep -Fq -- "$needle" <<<"$output"; then
    fail "$label went red, but not with '$needle': $output"
  fi
  echo "  ✓ $label → RED"
}

expect_green() { # $1 = tree, $2 = label, rest = needles the output must hold
  local tree="$1" label="$2" output needle
  shift 2
  if ! output="$(CLASSIFY_GUARD_ROOT="$tree" bash "$GATE" 2>&1)"; then
    fail "$label went RED on a conforming tree: $output"
  fi
  for needle in "$@"; do
    grep -Fq -- "$needle" <<<"$output" || fail "$label is green, but its output lacks '$needle': $output"
  done
  echo "  ✓ $label → GREEN"
}

# ── baseline first: a conforming fixture is green, so every red below is the
#    seeded violation and not the fixture ──────────────────────────────────────
expect_green "$(clone baseline)" "baseline fixture (no false positive)"

# ── case 1: the real data. Every path of D-2's list is a strip-set entry and the
#    real .gitignore does not hide it. Red at the base data. No gate runs here. ─
for entry in .claude/ CLAUDE.md .devkit/ .copier-answers.devkit.yml config/ mk/ scripts/kit/; do
  grep -qxF -- "$entry" "$ROOT/scripts/lib/strip-set.txt" || fail "case 1: '$entry' is not a strip-set.txt entry"
  case "$entry" in */) probe="${entry}_probe" ;; *) probe="$entry" ;; esac
  if git -C "$ROOT" check-ignore -q --no-index -- "$probe"; then
    fail "case 1: .gitignore hides '$probe', a path tracked here since D-2"
  fi
done
echo "  ✓ case 1: the seven D-2 paths are strip-set entries and not ignored"

# ── case 2: tracked with a plain `git add` (no -f), and noted private-only ────
tree="$(clone private-tracked-green)"
put "$tree" .claude/rules/x.md
put "$tree" CLAUDE.md
put "$tree" mk/x.mk
put "$tree" config/x.ini
put "$tree" .devkit/config.env
put "$tree" scripts/kit/x.py
put "$tree" .copier-answers.devkit.yml
expect_green "$tree" "case 2: the D-2 paths tracked here, stripped at publish" \
  "private-only (tracked here, stripped at publish): .claude/" \
  "private-only (tracked here, stripped at publish): mk/" \
  "private-only (tracked here, stripped at publish): config/" \
  "private-only (tracked here, stripped at publish): .devkit/" \
  "private-only (tracked here, stripped at publish): scripts/kit/" \
  "private-only (tracked here, stripped at publish): CLAUDE.md" \
  "private-only (tracked here, stripped at publish): .copier-answers.devkit.yml"

# ── case 3: the class is DERIVED. Without the strip entry the path is plain
#    private-by-omission, so the generic flag fires ─────────────────────────────
tree="$(clone mk-not-stripped)"
drop_lines "$tree/scripts/lib/strip-set.txt" mk/
put "$tree" mk/x.mk
expect_red "$tree" "tracked but NOT public: mk/x.mk" "case 3: a tracked path whose strip entry is gone"

# ── case 4: a PRIVATE_TRACKED dir that .gitignore hides again ─────────────────
tree="$(clone claude-ignored)"
printf '.claude/\n' >> "$tree/.gitignore"
expect_red "$tree" "PRIVATE-TRACKED dir is ignored: .claude/" "case 4: .gitignore ignores .claude/ again"

# ── case 5: a LOCAL_STATE path that .gitignore does not hide. `*.local.*` hides
#    settings.local.json too, so the fixture loses both rules ───────────────────
tree="$(clone local-state-not-ignored)"
drop_lines "$tree/.gitignore" .claude/settings.local.json '*.local.*'
expect_red "$tree" "LOCAL_STATE not ignored: .claude/settings.local.json" "case 5: settings.local.json is not ignored"

# ── case 6: LOCAL_STATE tracked past the ignore rule ──────────────────────────
tree="$(clone local-state-tracked)"
put_forced "$tree" .claude/settings.local.json
expect_red "$tree" "tracked machine-local state: .claude/settings.local.json" "case 6: a tracked local-state file"

# ── case 7: a DENY file is decided before any note. AGENTS.md is a strip-set
#    file entry, so PRIVATE_ONLY_FILES once held it and printed a note ─────────
tree="$(clone deny-file-tracked)"
put_forced "$tree" AGENTS.md
expect_red "$tree" "tracked but NOT public: AGENTS.md" "case 7: a tracked DENY file is not a private-only note"

# ── case 8: the `*.local.*` class, inside a PRIVATE_TRACKED tree ──────────────
tree="$(clone local-class-tracked)"
put_forced "$tree" config/dev.local.env
expect_red "$tree" "tracked machine-local state: config/dev.local.env" "case 8: a tracked *.local.* file under config/"

# ── case 9: the class probe ───────────────────────────────────────────────────
tree="$(clone local-class-not-ignored)"
drop_lines "$tree/.gitignore" '*.local.*'
expect_red "$tree" "LOCAL_STATE class not ignored: *.local.*" "case 9: .gitignore loses *.local.*"

# ── K1: a2a's skill link. It is a relative symlink at `.claude/skills/a2ahub`
#    (internal/surface/link.go), so the entry must match the exact path AND
#    anything under it ────────────────────────────────────────────────────────
tree="$(clone skill-link-tracked)"
mkdir -p "$tree/.claude/skills"
ln -s ../../.a2ahub/skill "$tree/.claude/skills/a2ahub"
git -C "$tree" add -f -- .claude/skills/a2ahub
expect_red "$tree" "tracked machine-local state: .claude/skills/a2ahub" "K1: a force-tracked symlink at .claude/skills/a2ahub"
git -C "$tree" rm -q --cached -- .claude/skills/a2ahub
rm "$tree/.claude/skills/a2ahub"
put_forced "$tree" .claude/skills/a2ahub/SKILL.md
expect_red "$tree" "tracked machine-local state: .claude/skills/a2ahub/SKILL.md" "K1: a force-tracked file under .claude/skills/a2ahub/"

# ── K2: the skill link's target dir, present and untracked, is classified ─────
tree="$(clone a2ahub-present)"
mkdir -p "$tree/.a2ahub/skill"
printf 'skill\n' > "$tree/.a2ahub/skill/SKILL.md"
expect_green "$tree" "K2: an untracked .a2ahub/skill/SKILL.md"

# ── K4: check 5b anchors each strip-set directory entry at a path boundary.
#    `config/` is a strip entry, and `internal/config/x.go` is not a path
#    anybody strips ────────────────────────────────────────────────────────────
tree="$(clone schema-names-nested-config)"
put "$tree" schemas/x.json '{"description": "internal/config/x.go holds the rule."}'
expect_green "$tree" "K4: a schema naming internal/config/x.go"
put "$tree" schemas/x.json '{"description": "config/dev.ini sets the rule."}'
expect_red "$tree" "schemas/x.json:1 names config/dev.ini" "K4: a schema naming config/dev.ini at a boundary"

echo "classify_guard_private_tracked_test: ok — the seven D-2 paths are strip-set entries and not ignored (no gate over the real tree), and in fixtures carrying the real strip-set.txt: a conforming tree and the tracked D-2 paths green; a missing strip entry, an ignored private-tracked dir, a LOCAL_STATE path not ignored, a tracked LOCAL_STATE file, a tracked DENY file, a tracked *.local.* file, a missing *.local.* rule, a tracked skill link and a file under it, and a schema naming a boundary-anchored stripped dir all red; an untracked .a2ahub and a schema naming internal/config/x.go green"
