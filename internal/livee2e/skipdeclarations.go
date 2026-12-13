package livee2e

// skipdeclarations.go is P8's AC5 registry (spec 08-paths.md §8 AC5, US-3):
// "every assertion that needs a live provider is declared as such, with the
// reason... zero silent skips." Same shape as this tier's other reasoned
// exemptions — undrivablePaths() (pathdrivability.go), undrivenScenarios()
// (scenariocoverage_test.go) and incidentReplays() (scenarios_incidents.go):
// a gap the tier cannot close is DECLARED, with a reason, never left silent.
//
// **Scope, decided and justified.** The universe this registry answers for
// is every `t.Skip`/`t.Skipf`/`t.SkipNow` call in this package's `*_test.go`
// files — the Go-language boundary for "this package's test surface" (only
// files ending `_test.go` are compiled as tests at all; a plain `.go` file
// that happens to take a `*testing.T` parameter, like pathdriver_live.go's
// helpers, is driven BY a test but is not itself one, and — checked, not
// assumed — carries no Skip call today). Not the whole repo: a skip in an
// unrelated package is not this phase's claim. Not one file: the tier is
// flat (`internal/livee2e` has no subpackages) and every `_test.go` file in
// it — tagged `livee2e` or not — is equally in scope, because
// skipdeclarations_test.go's scanner reads Go syntax, not build constraints,
// and a skip hidden behind a tag nobody runs by hand is exactly the silent
// one this gate exists to catch.
//
// **This file is deliberately UNTAGGED**, same reasoning pathdrivability.go's
// own doc comment gives for itself: it must run on the plain
// `go test ./internal/livee2e/...` suite `make ceiling-check` already executes on
// every commit, never only under a 20-minute `-tags=livee2e` run nobody
// triggers by hand.
//
// This file carries only the registry — pure data, no scanning. The static
// scanner that finds every actual Skip-family call lives in
// skipdeclarations_test.go, the same split scenariocoverage_test.go draws
// between its own pure parser (parseScenarioIDs) and pathdrivability.go's
// registry-only shape: keeping go/parser out of the shipped package.

// skipDeclaration pairs one Skip-family call site with the reason it exists.
// Keyed on (File, Func, Occurrence) rather than (File, Func) alone: a second
// Skip call added later inside an already-declared function must produce a
// NEW, undeclared key rather than silently matching the first declaration's
// reason — the exact silent-skip shape a coarser key would let through.
// Occurrence is 1-based, assigned in source (line) order within Func by the
// scanner in skipdeclarations_test.go.
type skipDeclaration struct {
	File       string
	Func       string
	Occurrence int
	Reason     string
}

// skipDeclarations is the reasoned registry: every Skip-family call this
// package's `_test.go` files actually contain, with the reason it exists.
// TestSkipDeclarationsCoverEverySkip (skipdeclarations_test.go) is the union
// gate — an undeclared site or a stale declaration reds it.
func skipDeclarations() []skipDeclaration {
	return []skipDeclaration{
		{
			File:       "protection_test.go",
			Func:       "TestChecklistDoesNotClaimAdminsAreBoundWhileTheyAreNot",
			Occurrence: 1,
			Reason: "NOT a live-provider skip — classified honestly rather than folded into " +
				"US-3's framing by default. This test asserts a POSITIVE claim (the checklist " +
				"states GitHub's own \"Bypassed rule violations\" wording) that is only true, " +
				"and only worth demanding, when ProtectionBody()[\"enforce_admins\"] is false — " +
				"that is the exact configuration under which an admin's direct push actually " +
				"succeeds (the 2026-07-26 incident this test's own doc comment records). When " +
				"enforce_admins reads true, admins genuinely ARE bound, the checklist is free to " +
				"say so, and there is nothing false left for this test to catch — the branch it " +
				"is testing FOR does not exist in that configuration. Skipping states that fact " +
				"rather than asserting a requirement that would fail the moment the space sensibly " +
				"hardens admin enforcement, which would make the gate red for the RIGHT config. " +
				"Declared here, keyed to its exact call site, so a future flip of enforce_admins " +
				"is never a silent hole: TestSkipDeclarationsCoverEverySkip pins that this exact " +
				"skip, and no other, is the one this reason covers.",
		},
		// The entry that used to live here, for privatecorpus_test.go's
		// skipWithoutPrivateCorpus, is GONE rather than stale-and-ignored:
		// release-loop-2026-08 P5 (spec 05 §11 Amendment A1) moved the actual
		// `t.Skip` call to testkit/privatecorpus.SkipWithoutPrivateCorpus — a
		// plain, non-`_test.go` file, exactly the pathdriver_live.go shape
		// this file's own doc comment already carves out of scope ("a plain
		// .go file that happens to take a *testing.T parameter... is driven
		// BY a test but is not itself one"). skipWithoutPrivateCorpus here is
		// now a thin delegate with no Skip call of its own, so
		// scanSkipSites(".") correctly finds nothing to declare for it —
		// keeping the old entry would have been the stale-declaration half
		// of the exact defect TestSkipDeclarationsCoverEverySkip exists to
		// catch.
	}
}
