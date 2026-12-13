package livee2e

import (
	"os"
	"testing"
)

// envFreshRun is set by scripts/verify.sh to a value unique to each invocation
// of the live and logic tiers (run_live_tests, run_logic_tests).
const envFreshRun = "A2A_LIVE_E2E_FRESH_RUN"

// TestFreshRunKey makes this package's results uncacheable BY DECLARATION.
//
// Go's test cache keys on the test binary and on the environment and files a
// test reads. Neither tier here is judged by that key: the live tier talks to a
// real provider, and the logic tier drives a binary it builds with `go build`
// from packages (cmd/a2a, internal/mcp, ...) the test binary does not import,
// so a source change there leaves the key untouched and a cached pass would
// vouch for code it never ran. Reading a per-run value puts that value in the
// key, so every verify.sh run re-executes. Plain `go test` leaves the variable
// unset, so the key is stable and Go's cache answers as usual.
func TestFreshRunKey(t *testing.T) {
	t.Parallel()
	_ = os.Getenv(envFreshRun) // reason: the read itself is the cache-key input; the value is unused
}
