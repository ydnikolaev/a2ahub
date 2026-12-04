package space

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// GitLockStaleAfter is how old one of git's own lock files in a mirror must be
// before a2a doctor reports it as left behind by a crashed git
// (fb-20261120-b546bc).
//
// Git lock files carry no pid, so age is the only evidence a2a has: a live git
// cannot be told apart from a dead one. Every git call a2a makes in a mirror
// (checkout, reset, fetch of a space repository) holds its lock for
// milliseconds to seconds, and a2a's own bounded wait for a contended lock is
// indexLockWaitBudget (2s). Ten minutes is far above the longest a healthy
// holder keeps one, including a fetch over a slow link, and short enough that
// a lock a crash left behind is reported the same morning rather than after
// the 13 hours the report lost. A younger lock is ordinary contention and is
// never a doctor failure. Nothing here deletes a lock: a wrongly deleted lock
// corrupts a live git operation, a wrongly kept one only costs a re-run.
const GitLockStaleAfter = 10 * time.Minute

// GitLockAge reports how long the lock file at path has existed, measured from
// its mtime against now. ok is false when the file cannot be read, so a caller
// words that as "age unknown" instead of inventing a number.
func GitLockAge(path string, now time.Time) (age time.Duration, ok bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	return max(now.Sub(info.ModTime()), 0), true
}

// DescribeGitLocks renders each lock path with its age, in HeldGitLocks order,
// for the refusal and the doctor row to share one wording. Ages below an hour
// read to the second, longer ones to the minute: "9m12s" and "216h0m0s", never
// a rounding that turns a young lock into "0s".
func DescribeGitLocks(paths []string, now time.Time) string {
	parts := make([]string, 0, len(paths))
	for _, path := range paths {
		age, ok := GitLockAge(path, now)
		if !ok {
			parts = append(parts, path+" (age unknown)")
			continue
		}
		if age >= time.Hour {
			age = age.Round(time.Minute)
		} else {
			age = age.Round(time.Second)
		}
		parts = append(parts, fmt.Sprintf("%s (held for %s)", path, age))
	}
	return strings.Join(parts, ", ")
}

// StaleGitLocks returns the held git lock files in dir older than
// GitLockStaleAfter, in HeldGitLocks order. A lock whose age cannot be read is
// not returned: it may have been released between the listing and the stat,
// and a doctor FAIL needs evidence.
func StaleGitLocks(dir string, now time.Time) []string {
	var stale []string
	for _, path := range HeldGitLocks(dir) {
		if age, ok := GitLockAge(path, now); ok && age >= GitLockStaleAfter {
			stale = append(stale, path)
		}
	}
	return stale
}

// gitLockLeftoverError is the refusal runGitRetryLocked returns when a git lock
// file is still on disk after the whole wait. It leads with the file and its
// age, because the sentinel's own text ("locked by a concurrent git process;
// re-run") blames a process that, in fb-20261120-b546bc, did not exist: a
// zero-byte config.lock left by a killed git refused every submit for 13 hours
// while the message said to re-run. errors.Is(err, ErrMirrorLocked) and
// errors.Is(err, cause) both still hold.
type gitLockLeftoverError struct {
	locks  string // DescribeGitLocks output, captured when the refusal was built
	waited time.Duration
	cause  error
}

func (e *gitLockLeftoverError) Unwrap() []error { return []error{ErrMirrorLocked, e.cause} }

func (e *gitLockLeftoverError) Error() string {
	return fmt.Sprintf("git lock file still present after waiting %s: %s — git removes its own lock when it finishes, "+
		"so if no git process is running in this mirror it was left by a crashed git: delete it and re-run (%v)",
		e.waited, e.locks, e.cause)
}
