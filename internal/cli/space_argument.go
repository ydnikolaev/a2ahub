// What the `space` verbs print of a space argument. An operator can type a
// repository URL where an id belongs, so no message repeats an argument as
// typed.
package cli

import (
	"fmt"
	"strings"

	"github.com/ydnikolaev/a2ahub/internal/host"
)

// spaceRefuseAddress refuses a URL given where verb takes a space id, showing
// it without its userinfo, and returns 1; any other argument returns 0. It runs
// before a path is built from the argument: cleaning a path rewrites `://`, and
// the URL would no longer be recognised when the path is printed.
func spaceRefuseAddress(stdio IO, verb, arg string) int {
	if !strings.Contains(arg, "://") {
		return 0
	}
	return spaceRefuse(stdio, verb,
		fmt.Sprintf("%q is a repository URL, not a space id", host.RedactURL(arg)),
		"pass the space's id (the `space:` field of its space.yaml) instead, then re-run `a2a "+verb+"`")
}

// spaceUnknown is the refusal of a --space that does not name the connected
// space; it returns the exit code 1.
func spaceUnknown(stdio IO, verb, given, connected string) int {
	_, _ = fmt.Fprintf(stdio.Stderr, "%s: unknown space %q (connected space is %q)\n", verb, host.RedactURL(given), connected)
	return 1
}
