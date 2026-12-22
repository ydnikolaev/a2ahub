package space

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/host"
)

// indexLockPollInterval is how long runGitRetryLocked sleeps between
// attempts while another process holds a mirror's git index.lock. Short
// enough that a competing checkout+reset — which on this project's
// mirrors completes in tens of milliseconds on local disk — is caught on
// the very next poll; long enough not to turn "wait for a lock" into a
// busy-spin.
const indexLockPollInterval = 100 * time.Millisecond

// indexLockWaitBudget bounds the TOTAL time checkoutRemoteHead will wait
// across BOTH its git calls (checkout, then reset — the deadline is
// computed once and shared) for a contending process's index.lock to
// clear before giving up, so a stale lock degrades a read verb like
// `a2a inbox` into "returns a named contention error promptly", never
// "hangs until the caller's own outer timeout fires". Inside CloneOrFetch
// this wait runs within checkoutStepFloor (5s), the local step's own budget,
// not within what the network fetch left of the caller's deadline
// (fb-20261204-1f37b6); 2s comfortably outlasts a normal concurrent
// checkout+reset and leaves the rest of that floor for the checkout itself.
const indexLockWaitBudget = 2 * time.Second

// CloneOrFetch establishes or refreshes a plain mirror clone of repoURL at
// dir (§7.4): clones if dir is absent or empty; fetches (never re-clones)
// if dir already holds a git repo. A dir that exists, is non-empty, and is
// NOT a git repository is a typed error (ErrNonGitTarget) — this function
// never overwrites unrelated content. Git plumbing is os/exec with
// explicit argv (never sh -c); no network happens in this package's own
// tests (testkit/spacefixture's bare-repo fixtures are local paths).
//
// credential authenticates the two calls that reach the remote. It is a
// REQUIRED parameter carrying an optional value, and the distinction is the
// whole point — the same argument mutateTree makes for the mirror lock, made
// for the mirror's credential.
//
// Until August 2026 this function took no credential at all and was the only
// network git in the product that did not, which nothing noticed for as long
// as every space repository was public: GitHub serves a public repo to an
// anonymous clone. The moment a space went private the whole read surface
// died at once — doctor, sync, html, submit, `space update` — behind GitHub's
// deliberately ambiguous 404 ("Repository not found"), which says the same
// thing for "does not exist" and "you are not allowed to know". Passing
// host.Credential{} still means "run git tokenless", which a public space
// legitimately needs; what changed is that it is now a decision a caller
// makes and a reviewer can see, not a default nobody chose.
func CloneOrFetch(ctx context.Context, dir, repoURL string, credential host.Credential) error {
	const op = "CloneOrFetch"

	empty, err := dirIsEmptyOrAbsent(dir)
	if err != nil {
		return &Error{Op: op, Input: dir, Err: err}
	}

	if empty {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return &Error{Op: op, Input: dir, Err: err}
		}
		if err := runNetworkGit(ctx, "", credential, "clone", repoURL, dir); err != nil {
			return &Error{Op: op, Input: dir, Err: err}
		}
		return nil
	}

	if !isGitRepo(dir) {
		return &Error{Op: op, Input: dir, Err: ErrNonGitTarget}
	}

	// The refresh holds the SAME mirror lock the write funnel holds, for the
	// same reason: `checkoutRemoteHead` below runs `reset --hard`, and a
	// mirror is shared by every project on this machine that connects the
	// space (mirror_root is a machine-level setting). Without this, a read
	// verb refreshing a stale mirror can reset the working tree out from under
	// a concurrent `a2a submit` between the moment it writes its files and the
	// moment it commits them — the same crossed/lost write the funnel's own
	// lock exists to prevent, arriving from the reader's side instead.
	//
	// The degradation is deliberately asymmetric and correct: a reader that
	// cannot get the lock within the budget returns a named contention error,
	// and internal/cache's SyncIfStale treats a refresh failure as non-fatal —
	// so a read during a write shows slightly stale data with a note, which is
	// strictly better than corrupting the write. No re-entrancy: Submit calls
	// CloneOrFetch only after the commit-and-push section has released its lock
	// (the post-land refresh), so the two lock holders are always sequential.
	lock, err := AcquireMirrorLock(ctx, dir)
	if err != nil {
		return &Error{Op: op, Input: dir, Err: err}
	}
	defer func() { _ = lock.Release() }()

	if err := runNetworkGit(ctx, dir, credential, "fetch", "origin"); err != nil {
		return &Error{Op: op, Input: dir, Err: err}
	}
	// The fetch has landed; the local checkout gets its own budget rather than
	// whatever the network left of the caller's deadline (fb-20261204-1f37b6).
	localCtx, stop := localStepContext(ctx, checkoutStepFloor)
	defer stop()
	if err := checkoutRemoteHead(localCtx, lock, dir); err != nil {
		return &Error{Op: op, Input: dir, Err: err}
	}
	return nil
}

// checkoutStepFloor is the least time CloneOrFetch's local step — resolving
// the remote head, then `checkout -B` and `reset --hard` — is given once the
// fetch has completed, however much of the caller's deadline the fetch spent
// (fb-20261204-1f37b6).
//
// Before it, the step inherited the caller's deadline: internal/cache gives a
// whole refresh 5s, a slow fetch spent nearly all of it, and the checkout was
// killed a sliver in, holding index.lock. Five seconds covers
// indexLockWaitBudget (2s) for a contended lock plus the checkout itself, which
// measured 0.65-1.0s for a full rewrite of a 3000-file tree on local disk and
// 70 ms for the reset after it. A step that still overruns is stopped
// gracefully (stopGitGracefully), so it leaves no lock and the next refresh
// resumes it.
const checkoutStepFloor = 5 * time.Second

// localStepContext derives the context CloneOrFetch's local step runs under,
// once the fetch it depends on has completed.
//
// It separates the two ways a caller's context ends, because they mean
// different things here:
//
//   - a DEADLINE is a budget for the whole refresh, and the network already
//     spent it. The fetched refs are on disk; abandoning the checkout now buys
//     nothing but a killed git. So the step ignores the caller's deadline and
//     gets floor instead — or the caller's own deadline when that is later,
//     so a generous caller is never shortened. A caller with no deadline
//     (an interactive `a2a sync`) keeps having none.
//   - a CANCELLATION is someone stopping the work (Ctrl-C, a server
//     shutting down). It still stops the step at once, and git is stopped
//     gracefully by runGitOutput, so it removes its lock on the way out.
//
// The tradeoff, stated: a read verb whose refresh was admitted near its
// deadline can now run for up to floor (plus gitStopGrace) past it, so one
// mirror's worst case is perMirrorTimeout + checkoutStepFloor + gitStopGrace
// rather than perMirrorTimeout. It stays bounded, which is what the
// per-mirror timeout exists to guarantee; in exchange a slow network no
// longer turns into a lock that refuses every later write until a person
// deletes it.
func localStepContext(parent context.Context, floor time.Duration) (context.Context, context.CancelFunc) {
	detached := context.WithoutCancel(parent)
	var ctx context.Context
	var cancel context.CancelFunc
	if deadline, ok := parent.Deadline(); ok {
		if least := time.Now().Add(floor); deadline.Before(least) {
			deadline = least
		}
		ctx, cancel = context.WithDeadline(detached, deadline)
	} else {
		ctx, cancel = context.WithCancel(detached)
	}
	stopPropagation := context.AfterFunc(parent, func() {
		if errors.Is(parent.Err(), context.Canceled) {
			cancel()
		}
	})
	return ctx, func() {
		stopPropagation()
		cancel()
	}
}

// checkoutRemoteHead moves the mirror's WORKING TREE onto the freshly
// fetched remote head.
//
// Fetching alone updates refs and nothing else, and every read in the
// product — the cache walks the mirror DIRECTORY, and so does every
// precondition (`contract retire`'s consumer registry among them) — reads
// files, not refs. Without this step a mirror showed whatever it held at
// clone time forever: another system's merged artifact never appeared, and
// after this system's own write the tree was left standing on the funnel's
// ephemeral branch (commitOne checks it out and never leaves), pinning the
// whole read surface to a branch instead of the space.
//
// A mirror is a cache, so the move is unconditional: nothing in it is
// authored by hand, and the write funnel commits and pushes within a single
// invocation rather than leaving work parked here.
//
// The mirror directory is SHARED across processes by construction
// (mirror_root puts every project's clone of a space in one place), and
// this step is the only one that mutates the working tree — so it is the
// only one that can collide with a second process's own concurrent
// checkout/reset on one of git's OWN lock files. `checkout -B` alone can
// take index.lock (the index itself), HEAD.lock and refs/heads/<b>.lock
// (moving the branch ref), and config.lock (writing the upstream-tracking
// config) depending on timing — this is not one lock but git's general
// lock-then-rename-into-place convention applied to several files.
// Neither git call below is retried blindly: runGitRetryLocked only
// retries when the failure is one of THOSE locks (see
// isLockContention's doc comment for how that is detected WITHOUT
// matching a locale-translated die() sentence), and only within one
// shared indexLockWaitBudget for the pair, so a second process WAITS
// instead of losing its write outright (the live-e2e concurrent-writers
// regression).
func checkoutRemoteHead(ctx context.Context, lock *MirrorLock, dir string) error {
	return checkoutRemoteHeadWithin(ctx, lock, dir, indexLockWaitBudget)
}

// checkoutRemoteHeadWithin is checkoutRemoteHead with the contention budget
// passed in instead of compiled in. checkoutRemoteHead is the only production
// caller and always hands it the constant.
//
// It exists for the same reason acquireMirrorLockWithin does: the test that
// proves the BOUND had to spend the bound. "A planted index.lock that is never
// released makes this give up with a typed contention error instead of
// hanging" is a claim about the shape of the retry, not about the number 2,
// and asserting it at the production budget cost 3s of wall clock.
func checkoutRemoteHeadWithin(ctx context.Context, lock *MirrorLock, dir string, budget time.Duration) error {
	if err := mutateTree(lock, dir); err != nil {
		return err
	}
	branch := remoteHeadBranch(ctx, dir)
	deadline := time.Now().Add(budget)
	if err := runGitRetryLocked(ctx, dir, deadline, "checkout", "-B", branch, "origin/"+branch); err != nil {
		return err
	}
	return runGitRetryLocked(ctx, dir, deadline, "reset", "--hard", "origin/"+branch)
}

// mutateTree is the guard every working-tree mutation in this package
// passes through. It takes the lock as a VALUE, not as a convention: the
// three defects the live tier found in July 2026 — a lost write, a
// crossed write (system B's PR carrying system A's files), and a branch
// forked from a stale HEAD — were all one shape, a shared mirror mutated
// by two processes at once. Two of the three had been read in this file
// and ranked "latent" before the matrix found them, which is the argument
// for making the compiler ask the question instead of a reviewer.
//
// The signature is the enforcement. A caller that has no lock cannot
// produce a *MirrorLock to pass, so an unlocked mutation is not a bug you
// can write here — it is code that does not compile. This function then
// checks the one thing the type cannot: that the lock is for THIS mirror,
// not a different one the caller happened to be holding.
//
// It takes no ctx and runs no git. It is a precondition, deliberately
// separated from the git call it guards so that adding a mutation means
// adding a lock parameter, not remembering to route through one more
// wrapper.
//
// ONE mutation in this package is exempt and cannot use it: the initial
// `git clone` in CloneOrFetch. There is no repository yet, so there is no
// .git/ to hold a lock file in — see AcquireMirrorLock's own doc. That
// path is guarded differently and sufficiently: it runs only when the
// destination is empty or absent, and a clone into a non-empty non-git
// directory is refused outright (ErrNonGitTarget).
func mutateTree(lock *MirrorLock, dir string) error {
	if !lock.guards(dir) {
		return fmt.Errorf("space: refusing to mutate the mirror at %s without holding its lock "+
			"(a shared mirror mutated unlocked is the crossed/lost-write class this guard exists to make unwritable)", dir)
	}
	return nil
}

// runGitRetryLocked runs `git <args...>` with cwd=dir, retrying ONLY when
// the failure is contention on one of git's own `*.lock` files (another
// process's concurrent checkout/reset in the same mirror), until either
// the call succeeds, deadline passes, or ctx is cancelled/times out —
// whichever comes first.
//
// A failure that is NOT lock contention (a genuinely broken remote ref, a
// corrupt repo, ...) is returned immediately, unretried — retrying it
// would only slow down a real error, and it is not the failure mode this
// function exists to smooth over.
//
// ctx is checked at the TOP of every iteration, not only while sleeping:
// a git subprocess killed mid-run by ctx expiring can itself surface as a
// failure that isLockContention would otherwise have to classify —
// checking first means a cancelled/expired ctx always wins that race.
func runGitRetryLocked(ctx context.Context, dir string, deadline time.Time, args ...string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := runGitOutput(ctx, dir, []string{"LC_ALL=C"}, args...)
		if err == nil {
			return nil
		}
		if !isLockContention(dir, err) {
			return err
		}
		if !time.Now().Before(deadline) {
			// Both sentinels are wrapped: a caller may want to recognise the
			// contention (ErrMirrorLocked) OR the underlying git failure, and
			// dropping either to %v makes errors.Is blind to it.
			// A git lock that outlived the whole wait may be a crash's
			// leftover, which nothing reclaims: lead with the file and its
			// age, and say what clears it, since "re-run" alone never would
			// (fb-20261120-b546bc: a 0-byte config.lock refused every submit
			// for 13 hours behind a message blaming a concurrent process).
			if held := HeldGitLocks(dir); len(held) > 0 {
				return &gitLockLeftoverError{
					locks: DescribeGitLocks(held, time.Now()), waited: indexLockWaitBudget, cause: err,
				}
			}
			return fmt.Errorf("%w: waited %s for a git lock file to clear (git %v): %w",
				ErrMirrorLocked, indexLockWaitBudget, host.RedactGitArgv(args), err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(jitteredPollInterval()):
		}
	}
}

// isLockContention reports whether a failed checkout/reset attempt was
// caused by one of git's own `*.lock` files, checked two ways — either
// is sufficient:
//
//  1. The failed attempt's stderr (folded into err by runGitOutput)
//     names a lock collision. git's own die() prose is translated under
//     a non-C locale — "Unable to create '<path>': File exists."
//     becomes different wording per locale, "cannot lock ref '<ref>'"
//     has its own separate translation, and the `checkout -B` upstream-
//     tracking step's own config-lock failure doesn't even print a
//     ".lock"-suffixed path in its message ("could not lock config file
//     .git/config: File exists") — so neither ".lock"-path matching nor
//     die()-sentence matching alone covers every one of git's own lock
//     files this pair of commands can collide on. What IS stable across
//     every one of those cases is the trailing OS errno text for
//     EEXIST, "File exists" — and runGitRetryLocked forces LC_ALL=C on
//     the git subprocess it runs (via runGitOutput's extraEnv)
//     specifically so that text is guaranteed English regardless of the
//     ambient locale, rather than relying on git's own high-level
//     phrasing around it. False positives are not a concern here: this
//     check is scoped to exactly two argv shapes (`checkout -B ...`,
//     `reset --hard ...`) against an unconditional mirror clone, neither
//     of which has another legitimate "File exists" failure mode.
//  2. One of git's known lock files exists RIGHT NOW (gitLockHeld):
//     covers the case where the holder is still mid-checkout — a
//     pre-emptive signal a pure post-failure text check would miss.
//
// Checking (1) is what closes the race a pure post-failure file-exists
// probe cannot: the holder frequently finishes and unlinks its lock file
// in the gap between this process's own failed git subprocess exiting
// and any check performed afterwards (fork/exec/wait teardown is tens of
// milliseconds on darwin — comparable to the holder's entire
// checkout+reset) — a file-existence-only probe reports "not locked" for
// a failure that unambiguously WAS lock contention, and the raw git
// error would escape unretried. See this phase's Deviations report.
func isLockContention(dir string, err error) bool {
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, ".lock") || strings.Contains(msg, "File exists") {
			return true
		}
	}
	return gitLockHeld(dir)
}

// jitteredPollInterval returns indexLockPollInterval +/- 50% jitter.
// Without jitter, N contenders that all failed on the same lock at
// (near-)the same instant would all sleep the identical interval and
// wake in lockstep, re-colliding on the SAME retry attempt over and
// over (a thundering herd) — spreading the wake-ups avoids that.
func jitteredPollInterval() time.Duration {
	half := indexLockPollInterval / 2
	//nolint:gosec // reason: G404 — this jitter spreads retry wake-ups so N
	// contenders do not re-collide in lockstep. It decides nothing an attacker
	// could exploit by predicting it (there is no secret, no token, no
	// ordering guarantee derived from it), and crypto/rand here would add an
	// error path to a sleep duration for no gain. math/rand/v2 is the correct
	// tool for scheduling jitter.
	return half + rand.N(indexLockPollInterval)
}

// gitLockHeld reports whether dir's git directory currently holds any of
// the specific lock files checkoutRemoteHead's own two git calls are
// known to take: the index, HEAD, the branch's own ref, or the repo
// config. One of the two signals isLockContention checks — see its doc
// comment for why a post-failure check on this alone is not sufficient
// by itself.
func gitLockHeld(dir string) bool {
	return len(HeldGitLocks(dir)) > 0
}

// HeldGitLocks lists, by full path, the git lock files gitLockHeld looks
// for that exist right now in dir's git directory. Unlike the a2a mirror
// lock these carry no holder pid and nothing here reclaims them: git
// removes its own lock when it finishes, so one that outlives every git
// process was left by a crash and stays until someone deletes it. A
// caller that reports a lock refusal names these files for that reason.
func HeldGitLocks(dir string) []string {
	gitDir, err := resolveGitDir(dir)
	if err != nil {
		return nil
	}
	var held []string
	for _, name := range []string{"index.lock", "HEAD.lock", "config.lock"} {
		path := filepath.Join(gitDir, name)
		if _, err := os.Stat(path); err == nil {
			held = append(held, path)
		}
	}
	matches, _ := filepath.Glob(filepath.Join(gitDir, "refs", "heads", "*.lock"))
	return append(held, matches...)
}

// resolveGitDir returns the git directory backing the repository at dir.
//
// Every mirror this package creates is a plain `git clone` (never a
// linked worktree or a submodule checkout), so in practice this is always
// dir/.git as a directory — verified against this repo: nothing under
// internal/space or internal/host runs `git worktree` or checks out a
// submodule. isGitRepo (below) already tolerates dir/.git being a
// regular FILE too (the linked-worktree/submodule form, "gitdir: <path>"
// content), so this resolves that form as well rather than assuming the
// directory case and leaving index.lock detection silently unable to
// find the real git dir if that assumption ever stops holding.
func resolveGitDir(dir string) (string, error) {
	dotGit := filepath.Join(dir, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return dotGit, nil
	}
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return "", err
	}
	const prefix = "gitdir: "
	line := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(line, prefix) {
		return "", fmt.Errorf("space: %s: unrecognized .git file contents", dotGit)
	}
	gitDir := strings.TrimSpace(strings.TrimPrefix(line, prefix))
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(dir, gitDir)
	}
	return gitDir, nil
}

// remoteHeadBranch resolves the remote's default branch for LOCAL MIRROR
// HYGIENE (checkoutRemoteHeadWithin's own working-tree checkout), falling
// back to §4.2's former normative "main" when the remote publishes no HEAD
// (a bare fixture origin often does not). This fallback is deliberately kept
// exactly as it always was: checkoutRemoteHeadWithin never pushes — it only
// moves a cache's working tree — so guessing wrong here costs at most a
// stale/misplaced local checkout, never a push at a branch nobody named.
// See ResolveBaseBranch below for the WRITE-FUNNEL sibling that may not make
// the same guess.
func remoteHeadBranch(ctx context.Context, dir string) string {
	if branch, ok := resolveRemoteHeadBranch(ctx, dir); ok {
		return branch
	}
	return "main"
}

// resolveRemoteHeadBranch is remoteHeadBranch's and ResolveBaseBranch's
// shared read: dir's remote-tracking refs/remotes/origin/HEAD, as an
// ALREADY-FETCHED mirror sees it (no network call here — the caller's own
// CloneOrFetch already ran the fetch). ok is false whenever the remote
// publishes no resolvable HEAD, whatever the reason (a genuinely empty
// origin, a HEAD symref pointing at a branch that was never pushed, or a
// transport that simply never advertised one) — this function does not
// distinguish among those; it only reports RESOLVED vs COULD-NOT-RESOLVE and
// lets each caller decide what COULD-NOT-RESOLVE means for it.
func resolveRemoteHeadBranch(ctx context.Context, dir string) (branch string, ok bool) {
	ref, err := runGitOutput(ctx, dir, nil, "symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		return "", false
	}
	_, branch, found := cutLast(ref, "/")
	if !found || branch == "" {
		return "", false
	}
	return branch, true
}

// ResolveBaseBranch resolves dir's remote's default branch for the WRITE
// FUNNEL (no-silent-yes-2026-08 P2b): the same refs/remotes/origin/HEAD read
// remoteHeadBranch performs, but returning COULD-NOT-RESOLVE as a typed,
// registered refusal (NoDefaultBranchError, REF-026) instead of guessing
// "main". D2 (DECISIONS.md) chose to DERIVE a space's base branch from this
// ref rather than mint a manifest key, precisely so one fact has one source;
// this is what that choice costs — a remote that answers with nothing has no
// answer to derive, and a caller about to PUSH must not silently guess one
// (that is the exact defect no-silent-yes-2026-08 exists to end: a space
// whose real default branch is "master" would otherwise get pushed at "main"
// unasked, which is how `a2a submit` was unusable for such a team at all).
//
// dir must already be a fetched mirror (the caller's own CloneOrFetch runs
// first); this performs no network call of its own.
func ResolveBaseBranch(ctx context.Context, dir string) (string, error) {
	branch, ok := resolveRemoteHeadBranch(ctx, dir)
	if !ok {
		return "", &NoDefaultBranchError{Dir: dir}
	}
	return branch, nil
}

// NoDefaultBranchError is ResolveBaseBranch's refusal when dir's mirror
// carries no resolvable refs/remotes/origin/HEAD — REF-026
// (schemas/errors/v1/registry.yaml, emitted_by: internal/space). Dir is the
// local mirror directory that was read; this package knows no other identity
// for the space than the mirror it was asked about, so a caller that wants
// the space's own id in a message wraps this error with it.
type NoDefaultBranchError struct {
	Dir string
}

func (e *NoDefaultBranchError) Error() string {
	return fmt.Sprintf(
		"space: REF-026: the remote mirrored at %s publishes no default branch "+
			"(refs/remotes/origin/HEAD) — refusing to guess a push target",
		e.Dir)
}

// cutLast splits s at its LAST occurrence of sep.
func cutLast(s, sep string) (before, after string, found bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

func dirIsEmptyOrAbsent(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return true, nil
		}
		return false, err
	}
	return len(entries) == 0, nil
}

func isGitRepo(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil && (info.IsDir() || info.Mode().IsRegular())
}

// runGit runs `git <args...>` with cwd=dir (dir=="" uses the process's
// own cwd) via explicit argv, returning the combined output on failure.
//
// LOCAL git only. Anything that contacts a remote goes through
// runNetworkGit instead, and TestNetworkGitVerbsRouteThroughRunNetworkGit
// fails the build if a network verb appears anywhere else in this package.
func runGit(ctx context.Context, dir string, args ...string) error {
	_, err := runGitOutput(ctx, dir, nil, args...)
	return err
}

// networkGitVerbs are the git subcommands that contact a remote. The
// package-level source gate reads this list, so adding a verb here is what
// brings it under the credential rule — there is no second place to update.
var networkGitVerbs = []string{"clone", "fetch", "pull", "push", "ls-remote", "remote"}

// runNetworkGit is the ONLY function in this package that may run a git
// command against a REMOTE, and the only reason it exists separately from
// runGit is to make that a countable, gate-checkable fact rather than a
// convention.
//
// It prepends the credential's args BEFORE the subcommand, which is not a
// style choice. `git clone -c http.extraheader=...` — the flag AFTER the
// subcommand — persists that config into the newly created repository, so the
// token would be written verbatim into <mirror>/.git/config. A mirror is
// machine-level shared state (mirror_root puts every project's clone of a
// space in one directory), so that file is readable by every project on the
// machine and survives the process by design. `git -c ... clone` applies the
// override to this invocation only. Embedding the token in the URL is worse
// still for the same reason: git writes it to remote.origin.url.
func runNetworkGit(ctx context.Context, dir string, credential host.Credential, args ...string) error {
	_, err := runGitOutput(ctx, dir, nil, append(host.GitAuthArgs(credential), args...)...)
	return err
}

// CloneOrigin reads remote.origin.url of the work tree at dir. It addresses
// dir/.git explicitly: the directory may sit inside another repository (a
// project's .a2a/cache), and discovery from a directory that is not a clone
// would answer for that repository instead.
func CloneOrigin(ctx context.Context, dir string) (string, error) {
	gitDir := filepath.Join(dir, ".git")
	if info, err := os.Stat(gitDir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s is not a git work tree", dir)
	}
	ctx, cancel := context.WithTimeout(ctx, cloneOriginTimeout)
	defer cancel()
	return runGitOutput(ctx, "", nil, "--git-dir="+gitDir, "config", "--local", "--get", "remote.origin.url")
}

// cloneOriginTimeout bounds CloneOrigin's one local git read.
const cloneOriginTimeout = 10 * time.Second

// runGitOutput runs `git <args...>` with cwd=dir and optional extraEnv,
// returning trimmed stdout on success. Explicit argv only, never sh -c.
//
// When ctx ends, git is asked to stop with a graceful signal and killed only
// after gitStopGrace (stopGitGracefully). exec.CommandContext's default is an
// immediate SIGKILL, which leaves git's own index.lock behind mid-checkout and
// refuses every later write to the mirror until a person deletes it
// (fb-20261204-1f37b6).
func runGitOutput(ctx context.Context, dir string, extraEnv []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	stopGitGracefully(cmd, gitStopGrace)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %v: %w: %s", host.RedactGitArgv(args), err, host.RedactGitOutput(stderr.String(), args))
	}
	return string(bytes.TrimSpace(out.Bytes())), nil
}
