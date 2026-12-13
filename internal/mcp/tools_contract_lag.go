package mcp

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ydnikolaev/a2ahub/internal/contractlag"
)

// ContractLagReader is the cache read behind a2a_contract action=lag: the one
// report over the local mirror, both sides. The CLI's `a2a contract lag` reads
// the same method of the same store, so the two surfaces cannot answer
// differently.
type ContractLagReader interface {
	ContractLag(ctx context.Context) (contractlag.Report, error)
}

// ContractLagInput is a2a_contract action=lag's structured input: the
// discriminator only. The read covers every connected space, so it takes no
// space, and it fetches nothing, so it takes no refresh flag.
type ContractLagInput struct {
	// Action is a2a_contract's own discriminator, never read here; see
	// ContractNewInput's identical field for why it exists.
	Action string `json:"action,omitempty"`
}

// NewContractLagHandler serves action=lag over reader (exported so cmd/a2a's
// parity test can hold it against the CLI verb over one fake report). It is a
// read over the local mirror, so it stays available when the write tools are
// not (the degraded registry): it needs no funnel and no credential. The result is the contractlag.Report
// itself, whose verdict (clean, objections, unmeasured) is the field a caller
// branches on, the way the CLI branches on the exit code.
func NewContractLagHandler(reader ContractLagReader) HandlerFunc {
	return func(ctx context.Context, args json.RawMessage) (any, string, error) {
		var in ContractLagInput
		if err := decodeStrict(args, &in, "contract lag", 0); err != nil {
			return nil, "", err
		}
		if reader == nil {
			return nil, "", fmt.Errorf("contract lag: the cache read is not configured")
		}
		report, err := reader.ContractLag(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("contract lag: %w", err)
		}
		return report, "", nil
	}
}
