package main

import (
	"context"
	"io"

	"github.com/ydnikolaev/a2ahub/internal/cli"
)

// runContractLag wires `a2a contract lag`. It is intercepted before
// resolveContractDeps for the reason verify-published is: ContractCommand is
// bound to ONE space, and this read asks about every connected space on this
// system's behalf. It builds the read store (buildStore, the one read-side
// builder) and never calls SyncIfStale: the verb reads the local mirror and
// says when each space last synced, so a stale mirror is `a2a sync`'s to fix,
// never a fetch hidden inside a read that promises it made none.
func runContractLag(ctx context.Context, p paths, args []string, stdout, stderr io.Writer) int {
	store, err := buildStore(ctx, p)
	if err != nil {
		return failf(stderr, "a2a contract lag: %v", err)
	}
	return cli.NewContractLagCommand(store).Run(ctx, args, stdio(stdout, stderr))
}
