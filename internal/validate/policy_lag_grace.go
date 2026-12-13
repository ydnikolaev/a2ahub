package validate

import (
	"fmt"

	"github.com/ydnikolaev/a2ahub/internal/contractlag"
)

// checkLagGrace is POL-030: a contract descriptor's x_lag_grace_days is the
// provider's own grace, in whole days, between a new major going out and a
// consumer still pinned below it being late (contract-lag-2026-12). The key
// rides the envelope's open x_ namespace, so no schema judges it; this policy
// does, with the one grammar contractlag.ParseGrace owns (a whole number, 0 to
// contractlag.MaxGraceDays), the same function the read side judges the value
// with, so a value the validator accepts is a value the lag read can use.
//
// An absent key is silent (a contract that declares no grace has none), and so
// is every type but contract: the key means nothing on any other artifact.
func checkLagGrace(typ string, instance any) []Violation {
	if typ != "contract" {
		return nil
	}
	root, ok := instance.(map[string]any)
	if !ok {
		return nil
	}
	raw := contractlag.GraceValue(root)
	if _, _, err := contractlag.ParseGrace(raw); err != nil {
		return []Violation{{
			Code:     "POL-030",
			Class:    ClassPolicy,
			Path:     contractlag.GraceKey,
			Message:  fmt.Sprintf("%s is not a grace this contract can declare: %v", contractlag.GraceKey, err),
			Severity: SeverityReject,
		}}
	}
	return nil
}
