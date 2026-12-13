// size: small
package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// TestContractLagUnbuildableStoreExitsUnmeasured holds REQ-5's exit mapping at
// the wiring: a read store that cannot be built (a machine config that is not
// a readable file) measured nothing, so the verb exits 3 (unmeasured), never
// the 1 a script reads as "a pairing is past its grace".
func TestContractLagUnbuildableStoreExitsUnmeasured(t *testing.T) {
	t.Parallel()
	// A directory is not a readable config file: the load fails with an error
	// that is not "does not exist", which buildStore refuses.
	p := paths{projectConfig: "no-such-project-config.yaml", machineConfig: ".", projectRoot: "."}
	var stdout, stderr bytes.Buffer
	code := runContractLag(context.Background(), p, nil, &stdout, &stderr)
	if code != 3 {
		t.Fatalf("exit = %d, want 3 (unmeasured); stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "contract lag") {
		t.Fatalf("stderr does not name the verb: %q", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty on a refusal", stdout.String())
	}
}
