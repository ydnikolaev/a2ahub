package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// contractResolutionRig is two (or more) connected spaces whose mirrors live
// project-relatively under one temp project root, with no git behind them:
// resolveContractSpaceRef only reads files, and FetchOnMiss stays false in
// these cases so nothing reaches a network or a remote.
type contractResolutionRig struct {
	root string
	cfg  space.ProjectConfig
}

func newContractResolutionRig(t *testing.T, spaceIDs ...string) contractResolutionRig {
	t.Helper()
	rig := contractResolutionRig{root: t.TempDir(), cfg: space.ProjectConfig{System: "axon"}}
	for _, id := range spaceIDs {
		ref := space.Ref{ID: id, RepoURL: "file:///nonexistent/" + id + ".git"}
		rig.cfg.Spaces = append(rig.cfg.Spaces, ref)
		if err := os.MkdirAll(rig.mirror(ref), 0o755); err != nil {
			t.Fatalf("mkdir mirror: %v", err)
		}
	}
	return rig
}

func (r contractResolutionRig) mirror(ref space.Ref) string {
	return space.ResolveMirrorLocation(r.root, ref, space.MachineConfig{})
}

func (r contractResolutionRig) write(t *testing.T, spaceID, rel, content string) {
	t.Helper()
	ref, ok := findSpace(r.cfg, spaceID)
	if !ok {
		t.Fatalf("rig has no space %q", spaceID)
	}
	full := filepath.Join(r.mirror(ref), filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// publish plants beta's content-feed descriptor in spaceID's mirror, at the
// path the contract verbs read it from.
func (r contractResolutionRig) publish(t *testing.T, spaceID string) {
	t.Helper()
	layout, err := space.NewLayout("beta")
	if err != nil {
		t.Fatal(err)
	}
	r.write(t, spaceID, layout.ProvidesContract("content-feed"), "openapi: 3.1.0\ninfo:\n  title: content-feed\n  version: 1.0.0\npaths: {}\n")
}

// adopt plants an axon consumes.yaml in spaceID's mirror listing the
// content-feed contract.
func (r contractResolutionRig) adopt(t *testing.T, spaceID string) {
	t.Helper()
	r.write(t, spaceID, "axon/consumes.yaml",
		"schema: consumes/v1\nsystem: axon\ndependencies:\n  - contract: XC-beta-content-feed\n    major: 1\n    since: \"2026-01-01\"\n")
}

func (r contractResolutionRig) resolve(action, explicit string) (space.Ref, error) {
	return r.resolveWithRefresh(action, explicit, nil)
}

func (r contractResolutionRig) resolveWithRefresh(action, explicit string, refresh func(context.Context) error) (space.Ref, error) {
	return resolveContractSpaceRef(context.Background(), r.cfg, space.MachineConfig{}, r.root, contractSpaceQuery{
		Action: action, ID: "XC-beta-content-feed", Explicit: explicit, Refresh: refresh,
	}, io.Discard)
}

// TestResolveContractSpaceRef is fb-20261204-a24f26's resolution rule: an
// XC id used to land every contract verb in the FIRST connected space, so
// `contract adopt` wrote consumes.yaml into a space that does not hold the
// contract, exit 0.
func TestResolveContractSpaceRef(t *testing.T) {
	t.Parallel()

	t.Run("adopt lands in the only space that holds the contract, not the first", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.publish(t, "bravo")
		ref, err := rig.resolve("adopt", "")
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if ref.ID != "bravo" {
			t.Fatalf("resolved %q, want bravo (the space whose mirror holds the descriptor)", ref.ID)
		}
	})

	t.Run("a contract published in several spaces refuses, naming them and --space", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.publish(t, "alpha")
		rig.publish(t, "bravo")
		_, err := rig.resolve("adopt", "")
		wantErrContains(t, err, "is published in 2 connected spaces (alpha, bravo)", "--space <id>")
	})

	t.Run("a contract in no space refuses, naming the spaces searched", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		_, err := rig.resolve("adopt", "")
		wantErrContains(t, err, "not published in any connected space's mirror", "spaces searched: alpha, bravo", "a2a sync", "--space <id>")
	})

	t.Run("--space wins over where the contract is", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.publish(t, "bravo")
		ref, err := rig.resolve("adopt", "alpha")
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if ref.ID != "alpha" {
			t.Fatalf("resolved %q, want alpha (named with --space)", ref.ID)
		}
	})

	t.Run("an unknown --space refuses, naming the connected spaces", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		_, err := rig.resolve("adopt", "charlie")
		wantErrContains(t, err, `--space "charlie" is not a connected space (connected: alpha, bravo)`)
	})

	t.Run("one connected space behaves as before, contract or not", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha")
		ref, err := rig.resolve("adopt", "")
		if err != nil || ref.ID != "alpha" {
			t.Fatalf("resolved %q, %v; want alpha with no error", ref.ID, err)
		}
	})

	t.Run("publishing a contract no space holds yet needs --space when several are connected", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		_, err := rig.resolve("publish", "")
		wantErrContains(t, err, "not in any connected space's mirror yet and 2 spaces are connected (alpha, bravo)", "--space <id>")
	})

	t.Run("publishing a new version goes to the space that already holds it", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.publish(t, "bravo")
		ref, err := rig.resolve("publish", "")
		if err != nil || ref.ID != "bravo" {
			t.Fatalf("resolved %q, %v; want bravo", ref.ID, err)
		}
	})

	t.Run("unadopt resolves by consumes.yaml, not by where the contract is", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.publish(t, "bravo")
		rig.adopt(t, "alpha") // the stray entry the defect wrote
		ref, err := rig.resolve("unadopt", "")
		if err != nil {
			t.Fatalf("resolve: %v", err)
		}
		if ref.ID != "alpha" {
			t.Fatalf("resolved %q, want alpha (the space whose consumes.yaml lists the id)", ref.ID)
		}
	})

	t.Run("unadopt listed nowhere is already not adopted", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.publish(t, "bravo")
		_, err := rig.resolve("unadopt", "")
		var notAdopted *contractNotAdoptedError
		if !errors.As(err, &notAdopted) {
			t.Fatalf("err = %v, want *contractNotAdoptedError", err)
		}
		wantErrContains(t, err, "already not adopted", "spaces searched: alpha, bravo")
	})

	t.Run("unadopt listed in several spaces refuses, naming them", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.adopt(t, "alpha")
		rig.adopt(t, "bravo")
		_, err := rig.resolve("unadopt", "")
		wantErrContains(t, err, "is listed in this system's consumes.yaml in 2 connected spaces (alpha, bravo)", "--space <id>")
	})

	t.Run("a miss refreshes the mirrors and asks again", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		refreshed := 0
		ref, err := rig.resolveWithRefresh("adopt", "", func(context.Context) error {
			refreshed++
			rig.publish(t, "bravo") // the fetch brings the publish in
			return nil
		})
		if err != nil || ref.ID != "bravo" || refreshed != 1 {
			t.Fatalf("resolved %q, %v after %d refreshes; want bravo after exactly one", ref.ID, err, refreshed)
		}
	})

	t.Run("unadopt after a failed refresh refuses instead of saying already not adopted", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		fetchErr := errors.New("space bravo: fetch refused")
		_, err := rig.resolveWithRefresh("unadopt", "", func(context.Context) error { return fetchErr })
		var notAdopted *contractNotAdoptedError
		if errors.As(err, &notAdopted) {
			t.Fatalf("a negative nobody could refresh read as already-not-adopted (exit 0): %v", err)
		}
		if !errors.Is(err, fetchErr) {
			t.Fatalf("err = %v, want it to wrap the fetch failure", err)
		}
		wantErrContains(t, err, "not every space could be refreshed", "--space <id>")
	})

	t.Run("a mirror that cannot be judged is an error, never a miss", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.adopt(t, "bravo")
		rig.write(t, "alpha", "axon/consumes.yaml", "schema: [not yaml\n")
		_, err := rig.resolve("unadopt", "")
		wantErrContains(t, err, `cannot judge space "alpha"`)
		var notAdopted *contractNotAdoptedError
		if errors.As(err, &notAdopted) {
			t.Fatalf("an unreadable registry read as already-not-adopted: %v", err)
		}
	})
}

// targetContract asks resolveTargetSpaceRef for the rig's contract, as a
// lifecycle verb does.
func (r contractResolutionRig) targetContract() (space.Ref, error) {
	return resolveTargetSpaceRef(r.cfg, space.MachineConfig{}, r.root, "XC-beta-content-feed")
}

// TestResolveTargetSpaceRefContractID is A2AHUB-078: a lifecycle verb handed
// a contract id read the first connected space's mirror whichever space held
// the contract.
func TestResolveTargetSpaceRefContractID(t *testing.T) {
	t.Parallel()

	t.Run("held by the second space resolves there, not to the first", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.publish(t, "bravo")
		ref, err := rig.targetContract()
		if err != nil || ref.ID != "bravo" {
			t.Fatalf("resolveTargetSpaceRef = %q, %v; want bravo", ref.ID, err)
		}
	})

	t.Run("held by none refuses REF-025, naming the id and the spaces searched", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		_, err := rig.targetContract()
		var missing *cache.ArtifactSpaceNotFoundError
		if !errors.As(err, &missing) {
			t.Fatalf("err = %v, want *cache.ArtifactSpaceNotFoundError", err)
		}
		wantErrContains(t, err, "REF-025", "XC-beta-content-feed", "alpha, bravo")
	})

	t.Run("held by two refuses, naming them and no flag the verb lacks", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.publish(t, "alpha")
		rig.publish(t, "bravo")
		_, err := rig.targetContract()
		wantErrContains(t, err, "XC-beta-content-feed is published in 2 connected spaces (alpha, bravo)")
		if strings.Contains(err.Error(), "--space") {
			t.Fatalf("refusal %q names --space, which a lifecycle verb does not have", err)
		}
	})

	t.Run("one connected space is that space, contract or not", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha")
		ref, err := rig.targetContract()
		if err != nil || ref.ID != "alpha" {
			t.Fatalf("resolveTargetSpaceRef = %q, %v; want alpha", ref.ID, err)
		}
	})
}

// A mirror that cannot answer is not a mirror without the contract, and one
// that is only stale is fetched once before the refusal.
func TestResolveTargetSpaceRefContractIDUnjudgedOrStale(t *testing.T) {
	t.Parallel()

	t.Run("an unreadable descriptor is an error, never a miss", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.publish(t, "bravo")
		// A file where the contract's directory belongs: the stat fails with
		// something other than "does not exist".
		rig.write(t, "alpha", "beta/provides/content-feed", "not a directory\n")
		_, err := rig.targetContract()
		wantErrContains(t, err, `cannot judge space "alpha"`, "XC-beta-content-feed")
		var missing *cache.ArtifactSpaceNotFoundError
		if errors.As(err, &missing) {
			t.Fatalf("an unreadable mirror read as a miss: %v", err)
		}
	})

	t.Run("a miss refreshes the mirrors once and asks again", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		refreshed := 0
		ref, err := resolveTargetSpaceRefRefreshing(context.Background(), rig.cfg, space.MachineConfig{}, rig.root, "XC-beta-content-feed",
			func(context.Context) error {
				refreshed++
				rig.publish(t, "bravo") // the fetch brings the publish in
				return nil
			}, io.Discard)
		if err != nil || ref.ID != "bravo" || refreshed != 1 {
			t.Fatalf("resolved %q, %v after %d refreshes; want bravo after exactly one", ref.ID, err, refreshed)
		}
	})
}

func wantErrContains(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("err = nil, want an error containing %q", parts)
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("err = %q, want it to contain %q", err.Error(), part)
		}
	}
}
