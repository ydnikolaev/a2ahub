package devkitspace

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/schema"
	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/internal/validate"
)

// canonicalHistory is the validator `a2a html` resolves contract versions with
// (cmd/a2a: contractHistoryDocumentEngine): the descriptor and the publish event
// must both pass the canonical engine.
type canonicalHistory struct{ engine *validate.Engine }

func (v canonicalHistory) ValidateHistoricalContractDocuments(ctx context.Context, documents space.ContractHistoryDocuments) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	descriptor, err := v.engine.ValidateDraft(validate.Draft{Path: documents.Descriptor.Path, Raw: documents.Descriptor.Raw})
	if err != nil {
		return err
	}
	if !descriptor.Valid {
		return fmt.Errorf("descriptor violations: %v", descriptor.Violations)
	}
	event, err := v.engine.ValidateEvent(documents.PublishEvent.Raw, "0.0.0")
	if err != nil {
		return err
	}
	if !event.Valid {
		return fmt.Errorf("event violations: %v", event.Violations)
	}
	return nil
}

// TestDefaultOptionsBuildTheSameHistoryAsBeforeContracts pins the tips the
// generator produced before the Contracts option existed (measured against the
// pre-option generator, 2026-12-07): a space without contracts must not move,
// or every baseline taken on it stops being comparable.
func TestDefaultOptionsBuildTheSameHistoryAsBeforeContracts(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		opts Options
		tip  string
	}{
		"small":  {Options{Participants: 4, Documents: 40, Commits: 90, Seed: 7}, "af90ed8f5d5f0fe670f6a4a56c2dd73a52ae5d41"},
		"devkit": {DevkitScale(), "ba323dbb14574d8f77994b74138947bd6fef9ff6"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := Build(t, t.TempDir(), tc.opts)
			if got := gitOut(t, s.OriginDir, "rev-parse", "main"); got != tc.tip {
				t.Errorf("tip = %s, want %s", got, tc.tip)
			}
			if len(s.ContractIDs) != 0 || s.Published != 0 {
				t.Errorf("a space without the option has contracts %v / %d publications", s.ContractIDs, s.Published)
			}
		})
	}
}

func TestContractsOptionPublishesEveryVersionThroughARealPublishEvent(t *testing.T) {
	t.Parallel()
	const contracts, versions = 4, 3
	opts := Options{Participants: 6, Documents: 40, Commits: 90, Seed: 7, Contracts: contracts, ContractVersions: versions}
	root := t.TempDir()
	s := Build(t, root, opts)
	if len(s.ContractIDs) != contracts || s.Published != contracts*versions {
		t.Fatalf("Space has %d contracts / %d publications, want %d / %d", len(s.ContractIDs), s.Published, contracts, contracts*versions)
	}
	if got := gitOut(t, s.OriginDir, "rev-list", "--count", "main"); got != strconv.Itoa(s.Commits) || s.Commits != opts.Commits+contracts*versions {
		t.Errorf("commits reachable = %s, Space.Commits = %d, want %d", got, s.Commits, opts.Commits+contracts*versions)
	}
	_, _ = Connect(t, root, s)
	mirror := root + "/project/.a2a/cache/mirrors/" + s.ID

	corpus, err := schema.Load()
	if err != nil {
		t.Fatalf("load schema corpus: %v", err)
	}
	validator := canonicalHistory{engine: validate.New(corpus)}
	want := []string{"1.0.0", "1.1.0", "1.2.0"}
	for _, id := range s.ContractIDs {
		var got []string
		err := space.VisitContractVersions(t.Context(), mirror, id, want, validator, func(resolution *space.HistoricalResolution) error {
			// Err == nil is the point: an unresolvable package would let the
			// dashboard render "unavailable" and still look fine to a timing.
			if resolution.Err != nil {
				return fmt.Errorf("%s@%s: %w", id, resolution.Version, resolution.Err)
			}
			got = append(got, resolution.Version)
			return nil
		})
		if err != nil {
			t.Fatalf("resolve %s: %v", id, err)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s resolved %v, want %v", id, got, want)
		}
	}
}

func TestContractsOptionIsDeterministicAndValidated(t *testing.T) {
	t.Parallel()
	opts := Options{Participants: 5, Documents: 30, Commits: 70, Seed: 3, Contracts: 2, ContractVersions: 2}
	a := Build(t, t.TempDir(), opts)
	b := Build(t, t.TempDir(), opts)
	if ha, hb := gitOut(t, a.OriginDir, "rev-parse", "main"), gitOut(t, b.OriginDir, "rev-parse", "main"); ha != hb {
		t.Errorf("same options built different histories: %s vs %s", ha, hb)
	}
	if _, err := newGenerator(Options{Participants: 5, Documents: 30, Commits: 70, Seed: 3, Contracts: 2}); err == nil {
		t.Error("contracts without versions were accepted")
	}
}
