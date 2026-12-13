package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/contractlag"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// doctorMirrors resolves every connected space to a readable mirror for a
// doctor check that builds a throwaway read-only cache.Store. A space whose
// space.yaml cannot be read or parsed is left out of the mirrors and named in
// unverified, so a check that cares (the addressee and contract lag rows) can
// report it, and one that does not (skipped mirror files: "space access" and
// "versions" already report the same root cause) can drop it.
func (c *DoctorCommand) doctorMirrors(cfg space.ProjectConfig, machine space.MachineConfig) (mirrors []cache.SpaceMirror, unverified []string) {
	for _, ref := range cfg.Spaces {
		dir := c.resolveMirror(c.projectRoot, ref, machine)
		raw, err := c.readFile(filepath.Join(dir, "space.yaml"))
		if err != nil {
			unverified = append(unverified, ref.ID+": space.yaml could not be read from the mirror: "+err.Error())
			continue
		}
		manifest, err := space.ParseManifest(raw)
		if err != nil {
			unverified = append(unverified, ref.ID+": space.yaml could not be parsed")
			continue
		}
		mirrors = append(mirrors, cache.SpaceMirror{SpaceID: ref.ID, Dir: dir, Manifest: manifest})
	}
	return mirrors, unverified
}

// doctorContractLagReader is the seam under the row: the cache read over the
// resolved mirrors. Production builds a throwaway read-only Store; a test hands
// the row a report it chose.
type doctorContractLagReader func(ctx context.Context, ownSystem string, mirrors []cache.SpaceMirror) (contractlag.Report, error)

func readLocalContractLag(ctx context.Context, ownSystem string, mirrors []cache.SpaceMirror) (contractlag.Report, error) {
	report, err := cache.NewStore(ownSystem, "", mirrors, time.Now, 0).ContractLag(ctx)
	if err != nil {
		return contractlag.Report{}, fmt.Errorf("local mirror: %w", err)
	}
	return report, nil
}

// doctorCheckContractLag is the `contract lag` row: whether any pairing this
// system is on either side of is past the grace its provider declared. It asks
// the cache read `a2a contract lag` asks, over a throwaway read-only Store, so
// the row and the verb cannot disagree.
//
// Three outcomes, per anti-pattern 23 (a check that did not run is not a check
// that found nothing): PASS when every pairing was measured and none is past,
// WARN naming the pairings past grace, and UNVERIFIED when the read could not
// measure everything (a mirror, a registry, a version or a grace it could not
// judge). None changes the exit code: the operator running doctor may be the
// consumer who must move, or the provider whose grace is the question, and the
// verb itself is where the exit code carries the verdict.
func (c *DoctorCommand) doctorCheckContractLag(ctx context.Context, cfg space.ProjectConfig, machine space.MachineConfig) (doctorCheckStatus, string) {
	if len(cfg.Spaces) == 0 {
		return doctorCheckPass, ""
	}
	mirrors, unverified := c.doctorMirrors(cfg, machine)
	if len(mirrors) == 0 {
		return doctorCheckUnverified, strings.Join(unverified, "; ")
	}
	report, err := c.readContractLag(ctx, cfg.System, mirrors)
	if err != nil {
		return doctorCheckUnverified, "the contract lag could not be read: " + err.Error()
	}
	if past := report.PastSummary(); past != "" {
		return doctorCheckWarn, past + " — run `a2a contract lag`"
	}
	if notes := slices.Concat(unverified, contractLagUnmeasured(report)); len(notes) > 0 {
		return doctorCheckUnverified, strings.Join(notes, "; ") + " — run `a2a contract lag`"
	}
	return doctorCheckPass, ""
}

// contractLagUnmeasured names what a report could not measure: each input the
// read left out and the count of pairings it could not judge.
func contractLagUnmeasured(report contractlag.Report) []string {
	var notes []string
	for _, degradation := range report.Degradations {
		notes = append(notes, fmt.Sprintf("%s in %s/%s not read: %s", degradation.Code, degradation.Space, degradation.System, degradation.Reason))
	}
	if report.Unjudged > 0 {
		notes = append(notes, fmt.Sprintf("%d pairing(s) could not be judged", report.Unjudged))
	}
	if len(notes) == 0 && report.Verdict == contractlag.VerdictUnmeasured {
		notes = append(notes, "the read did not measure every pairing")
	}
	return notes
}
