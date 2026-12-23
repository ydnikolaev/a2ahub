package surface

import (
	"errors"
	"io/fs"
	"syscall"
)

// Sentinel errors, one per failure class (internal/host idiom). Callers use
// errors.Is against these; a typed *Error carries the operation and
// offending input on top.
var (
	// ErrForeignTarget is returned when the place an install or a link would
	// write already holds something a2ahub did not put there, and force is not
	// set. Nothing is written.
	ErrForeignTarget = errors.New("surface: the path holds something a2ahub did not install")
	// ErrNoFrontMatter is returned by LoadTree when SKILL.md has no front
	// matter to stamp the version into.
	ErrNoFrontMatter = errors.New("surface: SKILL.md has no front matter")
	// ErrOpenBlock is returned by WriteLine when a file holds the start marker
	// of the a2ahub block and no end marker: where the block ends is a guess,
	// so the file is left alone.
	ErrOpenBlock = errors.New("surface: the a2ahub block has a start marker and no end marker")
	// ErrNotRelease is returned by WriteLine for a binary whose version is not
	// X.Y.Z. Nothing is written.
	ErrNotRelease = errors.New("surface: the version is not a release version")
)

// Error is the small typed error every exported operation in this package
// returns on failure. It wraps one of the sentinels above or the failed file
// operation, so callers can use errors.Is/As; it never panics on bad input.
type Error struct {
	// Op names the failing operation (e.g. "Link").
	Op string
	// Input is the offending input, kept for diagnostics (may be empty).
	Input string
	// Err is the wrapped cause.
	Err error
}

func (e *Error) Error() string {
	if e.Input == "" {
		return "surface: " + e.Op + ": " + e.Err.Error()
	}
	return "surface: " + e.Op + ": " + e.Input + ": " + e.Err.Error()
}

func (e *Error) Unwrap() error { return e.Err }

// absent reports whether err says that nothing is at a path, also when a parent
// of the path is a file.
func absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
