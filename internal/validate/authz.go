package validate

import "slices"

// checkAuthz is the V2 authz class (§10.3, §5.5): `from` must equal the
// caller's own configured system, with a decision-type exception (§5.2:
// `from` = drafting system, authz routed via the decision flow — G3's
// PR-identity check, out of this pure engine's reach; V2 only checks
// transition-table legality + actor-class shape for decisions, per §7).
// Reported under Class "referential" — see the Class type's doc comment
// for why there is no separate "authz" enum value.
//
// ownPreviousIDs are the ids ownSystem carried before a rename: a `from` that is
// one of them is still the caller's own, because an artifact drafted before the
// rename keeps the id it was minted under.
func checkAuthz(env envelope, ownSystem string, ownPreviousIDs []string) []Violation {
	if env.Type == "decision" {
		// decision-type exception (§5.2): authz for decisions is routed
		// via the decision flow (G3), never the generic from==section
		// check.
		return nil
	}
	if ownSystem == "" {
		// Defensive: ValidateForSubmit already rejects an empty
		// OwnSystem with ErrNoOwnSystem before reaching here (fail
		// closed), so this branch is unreachable from the V2 path. Kept
		// so a future direct caller of checkAuthz cannot fail-open.
		return nil
	}
	if env.From != ownSystem && !slices.Contains(ownPreviousIDs, env.From) {
		return []Violation{{
			Code:     "REF-005",
			Class:    ClassReferential,
			Path:     "from",
			Message:  "`from` does not match this system's configured own section",
			CCRef:    "CC-002",
			Severity: SeverityReject,
		}}
	}
	return nil
}

// checkAddressees is CC-008 (`to` includes an unknown system, or a system
// marked `left`) — checked against the local manifest cache via
// Resolver.System.
func checkAddressees(env envelope, resolver Resolver) []Violation {
	if resolver == nil {
		return nil
	}
	systems, isAll := toSystems(env.To)
	if isAll {
		return nil
	}
	var out []Violation
	for _, sys := range systems {
		member, left := resolver.System(sys)
		if !member {
			out = append(out, Violation{
				Code:     "REF-006",
				Class:    ClassReferential,
				Path:     "to",
				Message:  "`to` includes an unknown system: " + sys,
				CCRef:    "CC-008",
				Severity: SeverityReject,
			})
			continue
		}
		if left {
			out = append(out, Violation{
				Code:     "REF-006",
				Class:    ClassReferential,
				Path:     "to",
				Message:  "`to` includes a system marked `left`: " + sys,
				CCRef:    "CC-008",
				Severity: SeverityReject,
			})
		}
	}
	return out
}
