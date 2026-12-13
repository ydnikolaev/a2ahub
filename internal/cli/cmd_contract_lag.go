// cmd_contract_lag.go — contract-lag-2026-12 LAG-READ: `a2a contract lag`, the
// read that answers "who is pinned below the provider's latest major, and is
// any of them past the grace the provider declared", for this system on both
// sides. It reads the local mirror and never fetches: the report says when
// each space last synced, and a stale mirror is the caller's to refresh with
// `a2a sync`. Every fact and the verdict come from the cache read and the pure
// internal/contractlag judge; this file is the transport (flags, the two
// renders and the exit code).
package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"

	"github.com/ydnikolaev/a2ahub/internal/contractlag"
)

// contract lag exit-code vocabulary, the `work status` precedent: the verdict
// reaches the process boundary, so a script that reads only `$?` is told apart
// a clean read, a measured objection and a read that did not measure
// (schemas/verdict-exit-codes.yaml, `contract lag`). A usage error is 2.
//   - 0: clean: every pairing measured, none past its grace.
//   - contractLagExitObjections: at least one pairing is past the grace its
//     provider declared. Measured, and it wins over an incomplete read.
//   - contractLagExitUnmeasured: the read could not judge everything (a
//     registry or space it could not read, or a pairing whose version or grace
//     could not be judged) and found nothing past. Never read as clean.
const (
	contractLagExitObjections = 1
	contractLagExitUsage      = 2
	contractLagExitUnmeasured = 3
)

// ContractLagReader is the consumer-side view of the cache read the command
// needs: the one report, over the local mirror, both sides.
type ContractLagReader interface {
	ContractLag(ctx context.Context) (contractlag.Report, error)
}

// ContractLagCommand is the `a2a contract lag` transport.
type ContractLagCommand struct{ reader ContractLagReader }

// NewContractLagCommand constructs the command. reader must not be nil (rails
// anti-pattern #10).
func NewContractLagCommand(reader ContractLagReader) *ContractLagCommand {
	return &ContractLagCommand{reader: reader}
}

// Name implements cli.Command.
func (c *ContractLagCommand) Name() string { return "contract-lag" }

// Synopsis implements cli.Command.
func (c *ContractLagCommand) Synopsis() string {
	return "report the pairings pinned below a provider's latest contract major, and which are past the provider's grace (--json)"
}

// Run implements cli.Command. Exit 0 clean, 1 a pairing past its grace, 2
// usage, 3 the read did not measure everything.
func (c *ContractLagCommand) Run(ctx context.Context, args []string, stdio IO) int {
	fs := flag.NewFlagSet("contract lag", flag.ContinueOnError)
	fs.SetOutput(stdio.Stderr)
	asJSON := fs.Bool("json", false, "emit JSON")
	positionals, err := parseArgsAnyOrder(fs, args)
	if err != nil {
		return contractLagExitUsage
	}
	if len(positionals) != 0 {
		_, _ = fmt.Fprintln(stdio.Stderr, "usage: a2a contract lag [--json]")
		return contractLagExitUsage
	}
	report, err := c.reader.ContractLag(ctx)
	if err != nil {
		return contractLagRefuse(stdio, "read the contract lag from the local mirror", err.Error(), "run `a2a sync`, then retry; if it persists this is a bug in a2a itself, file one")
	}
	if *asJSON {
		if encodeErr := json.NewEncoder(stdio.Stdout).Encode(report); encodeErr != nil {
			return contractLagRefuse(stdio, "encode the contract lag as JSON", encodeErr.Error(), "this is likely a bug in a2a itself, file one")
		}
	} else {
		for _, line := range report.Lines() {
			_, _ = fmt.Fprintln(stdio.Stdout, line)
		}
	}
	switch report.Verdict {
	case contractlag.VerdictObjections:
		return contractLagExitObjections
	case contractlag.VerdictUnmeasured:
		return contractLagExitUnmeasured
	}
	return 0
}

// contractLagRefuse writes a Refusal (every refusal goes through NewRefusal,
// never a raw error passthrough) and exits as unmeasured: a read that failed
// outright measured nothing, which is neither a clean pass nor an objection.
func contractLagRefuse(stdio IO, attempted, found, nextStep string) int {
	refusal, buildErr := NewRefusal("contract lag: "+attempted, found, nextStep)
	if buildErr != nil {
		_, _ = fmt.Fprintln(stdio.Stderr, "contract lag: internal error building a refusal (empty next step); this is a bug in a2a itself, file one")
		return contractLagExitUnmeasured
	}
	_, _ = fmt.Fprintln(stdio.Stderr, refusal)
	return contractLagExitUnmeasured
}

// RefuseContractLagUnbuilt refuses an unbuildable read store: exit 3 (unmeasured), never 1.
func RefuseContractLagUnbuilt(stdio IO, err error) int {
	return contractLagRefuse(stdio, "open the local mirror", err.Error(), "fix the config it names, then retry")
}

var _ Command = (*ContractLagCommand)(nil)
