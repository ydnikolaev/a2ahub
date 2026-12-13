// size: small
package cli_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cli"
	"github.com/ydnikolaev/a2ahub/internal/schema"
	"github.com/ydnikolaev/a2ahub/internal/validate"
)

// TestValidateRefusesAnUnreadableLagGrace is POL-030 through `a2a validate`,
// its production entry point: the invalid fixture the registry names, judged
// as a draft, exits 1 and names the code and the key. The readable-grace side
// (0, 30, 3650, absent) is the policy's own table, TestLagGracePolicy.
func TestValidateRefusesAnUnreadableLagGrace(t *testing.T) {
	t.Parallel()
	draft := filepath.Join("..", "..", "schemas", "envelope", "v2", "fixtures", "invalid", "XC-axon-invalid-lag-grace.md")
	corpus, err := schema.Load()
	if err != nil {
		t.Fatalf("schema.Load: %v", err)
	}
	cmd := cli.NewValidateCommand(validate.New(corpus), "")

	io, out, errOut := newIO()
	code := cmd.Run(context.Background(), []string{draft}, io)
	if code != 1 {
		t.Fatalf("code = %d, want 1; stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	for _, want := range []string{"POL-030", "x_lag_grace_days"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report does not name %q; stdout=%s", want, out.String())
		}
	}
}
