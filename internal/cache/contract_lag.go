package cache

import (
	"context"
	"fmt"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
	"github.com/ydnikolaev/a2ahub/internal/contractlag"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/version"
)

// ContractLag answers "who is pinned below the provider's latest major, and is
// any of them past the grace the provider declared", for this system on both
// sides, over every connected space. It composes reads the store already has
// (the contract index, the registries' edges, the mirrors' sync facts) and walks
// nothing new; the verdict itself is contractlag's, so this method only builds
// the judge's input.
//
// It reads the mirror as it is on disk and never fetches: the report says when
// each space last synced, and a stale mirror is the caller's to refresh.
func (s *Store) ContractLag(ctx context.Context) (contractlag.Report, error) {
	contracts, err := s.Contracts(ctx, "")
	if err != nil {
		return contractlag.Report{}, fmt.Errorf("cache: contract lag: contracts: %w", err)
	}
	mirrors := s.spaceMirrorsSnapshot()
	projection := projectContractDependencies(mirrors, contracts)

	byID := make(map[dependencyContractKey]ContractInfo, len(contracts))
	for _, contract := range contracts {
		byID[dependencyContractKey{space: contract.Space, id: contract.ID}] = contract
	}
	canonical := make(map[string]func(string) string, len(mirrors))
	for _, mirror := range mirrors {
		canonical[mirror.SpaceID] = mirror.Manifest.CanonicalSystem
	}

	input := contractlag.Input{
		Complete:     projection.Complete,
		Degradations: lagDegradations(projection.Degradations),
		Spaces:       s.lagSpaceFacts(ctx),
	}
	for _, edge := range projection.Edges {
		pairing, lags := lagPairing(edge, byID[dependencyContractKey{space: edge.Space, id: edge.Contract}])
		if !lags {
			continue
		}
		if edge.From == s.ownSystem {
			consumer := pairing
			consumer.Side = contractlag.SideConsumer
			input.Pairings = append(input.Pairings, consumer)
		}
		if canon := canonical[edge.Space]; canon != nil && edge.To == canon(s.ownSystem) {
			provider := pairing
			provider.Side = contractlag.SideProvider
			input.Pairings = append(input.Pairings, provider)
		}
	}
	return contractlag.Judge(input, s.now()), nil
}

// lagPairing turns one dependency edge into the judge's pairing, and reports
// whether the edge lags at all. Every drift but missing and dangling can lag:
// a pin on a deprecated or retired major lags when a newer major is out, which a
// filter on `behind` would miss for the consumers furthest behind. A missing or
// dangling edge has no latest version to compare against and stays in
// `contract dependencies`.
func lagPairing(edge ContractDependencyEdge, contract ContractInfo) (contractlag.Pairing, bool) {
	if edge.Drift == DependencyDriftMissing || edge.Drift == DependencyDriftDangling {
		return contractlag.Pairing{}, false
	}
	pairing := contractlag.Pairing{
		Space: edge.Space, Contract: edge.Contract, Consumer: edge.From, Provider: edge.To,
		PinnedMajor: edge.PinnedMajor, LatestVersion: edge.ProviderVersion, Grace: contract.LagGrace,
	}
	above, latestMajor, err := latestMajorAbove(edge.PinnedMajor, edge.ProviderVersion)
	if err != nil {
		pairing.Fault = "could not be compared with the pin: " + err.Error()
		return pairing, true
	}
	if !above {
		return contractlag.Pairing{}, false
	}
	pairing.LatestMajor = latestMajor
	pairing.AboveSince = firstPublishedAbove(contract.Versions, edge.PinnedMajor)
	return pairing, true
}

// firstPublishedAbove is the moment the pin first fell behind: the earliest
// publish time among the versions whose major is above the pin. Zero when no
// such version has a recorded publish event.
func firstPublishedAbove(versions []ContractVersion, pinnedMajor int) time.Time {
	var first time.Time
	for _, candidate := range versions {
		major, err := version.Major(candidate.Version)
		if err != nil || major <= pinnedMajor || candidate.PublishedAt.IsZero() {
			continue
		}
		if first.IsZero() || candidate.PublishedAt.Before(first) {
			first = candidate.PublishedAt
		}
	}
	return first
}

func lagDegradations(in []ContractDependencyDegradation) []contractlag.Degradation {
	out := make([]contractlag.Degradation, 0, len(in))
	for _, degradation := range in {
		out = append(out, contractlag.Degradation{
			Space: degradation.Space, System: degradation.System, Path: degradation.Path,
			Code: degradation.Code, Reason: degradation.Reason,
		})
	}
	return out
}

// lagSpaceFacts maps the store's sync facts onto the judge's: the last sync is
// the mirror's age subtracted from now, zero for a mirror never synced.
func (s *Store) lagSpaceFacts(ctx context.Context) []contractlag.SpaceFact {
	facts := s.SpaceSyncFacts(ctx)
	now := s.now()
	out := make([]contractlag.SpaceFact, 0, len(facts))
	for _, fact := range facts {
		space := contractlag.SpaceFact{Space: fact.Space, Stale: fact.Stale}
		if fact.Synced {
			space.LastSync = now.Add(-fact.Age)
		}
		out = append(out, space)
	}
	return out
}

// attachContractPublishTimes stamps each version of the window with the time of
// the earliest publish event that named it.
func attachContractPublishTimes(fa foldedArtifact, versions []ContractVersion) {
	earliest := map[string]time.Time{}
	for _, event := range fa.Events {
		if event.Transition != fold.TPublish || event.Version == "" {
			continue
		}
		at, recorded := fa.EventAt[event.ULID]
		if !recorded || at.IsZero() {
			continue
		}
		if prior, seen := earliest[event.Version]; !seen || at.Before(prior) {
			earliest[event.Version] = at
		}
	}
	for i := range versions {
		versions[i].PublishedAt = earliest[versions[i].Version]
	}
}

// contractLagGraceFromRaw decodes the descriptor's x_lag_grace_days off its raw
// frontmatter, the way xBindingProbe decodes x_binding. It returns the raw value
// for contractlag.ParseGrace to judge: nil for an absent key, and for a
// frontmatter it cannot decode at all, which the walk has already reported as a
// skipped file.
func contractLagGraceFromRaw(raw []byte) any {
	fm, err := artifact.ParseFrontmatter(raw)
	if err != nil {
		return nil
	}
	var probe map[string]any
	if yaml.Unmarshal(fm.YAML, &probe) != nil {
		return nil
	}
	return contractlag.GraceValue(probe)
}
