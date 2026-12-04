package main

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

const dataResolutionPackage = "DP-beta-20261204-ab12"

// seedPackage plants "<system>/data/<DP-id>/manifest.json" in spaceID's
// mirror — the shape a delivered data package has there.
func (r contractResolutionRig) seedPackage(t *testing.T, spaceID, system string) {
	t.Helper()
	r.write(t, spaceID, filepath.ToSlash(filepath.Join(system, "data", dataResolutionPackage, "manifest.json")), "{}\n")
}

// resolveData runs resolveDataSpaceRef over args, counting refresh calls.
func (r contractResolutionRig) resolveData(args []string, refreshOnMiss bool) (space.Ref, int, error) {
	refreshes := 0
	ref, err := resolveDataSpaceRef(context.Background(), r.cfg, space.MachineConfig{}, r.root, args[0], args, refreshOnMiss,
		func(context.Context) error { refreshes++; return nil }, io.Discard)
	return ref, refreshes, err
}

func TestResolveTargetSpaceRefDataPackage(t *testing.T) {
	t.Parallel()

	t.Run("one connected space is cfg.Spaces[0] whether or not the mirror holds the package", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha")
		ref, err := resolveTargetSpaceRef(rig.cfg, space.MachineConfig{}, rig.root, dataResolutionPackage)
		if err != nil || ref.ID != "alpha" {
			t.Fatalf("resolveTargetSpaceRef = %q, %v; want alpha", ref.ID, err)
		}
	})

	t.Run("several spaces resolve to the one that holds the package, not the first", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.seedPackage(t, "bravo", "beta")
		ref, err := resolveTargetSpaceRef(rig.cfg, space.MachineConfig{}, rig.root, dataResolutionPackage)
		if err != nil || ref.ID != "bravo" {
			t.Fatalf("resolveTargetSpaceRef = %q, %v; want bravo", ref.ID, err)
		}
	})

	t.Run("a lifecycle verb handed a package held by several spaces refuses", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.seedPackage(t, "alpha", "beta")
		rig.seedPackage(t, "bravo", "beta")
		_, err := resolveTargetSpaceRef(rig.cfg, space.MachineConfig{}, rig.root, dataResolutionPackage)
		var ambiguous *cache.DataPackageAmbiguousError
		if !errors.As(err, &ambiguous) {
			t.Fatalf("err = %v, want *cache.DataPackageAmbiguousError", err)
		}
	})
}

// TestResolveDataSpaceRef is the follow-up to fb-20261204-a24f26: a DP id used
// to land `a2a data fetch`/`verify` in the first connected space, and an XC id
// did the same for `data pack`/`request`.
func TestResolveDataSpaceRef(t *testing.T) {
	t.Parallel()

	fetch := []string{"fetch", dataResolutionPackage, "--to", "/tmp/out"}

	t.Run("one connected space is untouched: cfg.Spaces[0], no refresh, even with nothing in the mirror", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha")
		ref, refreshes, err := rig.resolveData(fetch, true)
		if err != nil || ref.ID != "alpha" || refreshes != 0 {
			t.Fatalf("resolveData = %q, %d refreshes, %v; want alpha, 0, nil", ref.ID, refreshes, err)
		}
	})

	t.Run("fetch lands in the only space that holds the package", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.seedPackage(t, "bravo", "beta")
		ref, refreshes, err := rig.resolveData(fetch, true)
		if err != nil || ref.ID != "bravo" || refreshes != 0 {
			t.Fatalf("resolveData = %q, %d refreshes, %v; want bravo, 0, nil", ref.ID, refreshes, err)
		}
	})

	t.Run("verify resolves the same way", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.seedPackage(t, "bravo", "beta")
		ref, _, err := rig.resolveData([]string{"verify", dataResolutionPackage, "--record"}, true)
		if err != nil || ref.ID != "bravo" {
			t.Fatalf("resolveData = %q, %v; want bravo", ref.ID, err)
		}
	})

	t.Run("a package held by two spaces refuses, naming both and --space", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.seedPackage(t, "alpha", "beta")
		rig.seedPackage(t, "bravo", "beta")
		_, refreshes, err := rig.resolveData(fetch, true)
		wantErrContains(t, err, "data fetch:", dataResolutionPackage, "held by 2 connected spaces' mirrors (alpha, bravo)", "--space <id>")
		if refreshes != 0 {
			t.Fatalf("an ambiguous package was refreshed %d times; a fetch cannot cure ambiguity", refreshes)
		}
	})

	t.Run("a package no mirror holds refreshes exactly once, then refuses naming the spaces and --space", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		_, refreshes, err := rig.resolveData(fetch, true)
		wantErrContains(t, err, "data fetch:", "REF-025", dataResolutionPackage, "alpha, bravo", "a2a sync", "--space <id>")
		if refreshes != 1 {
			t.Fatalf("refreshes = %d, want exactly 1", refreshes)
		}
	})

	t.Run("a package that lands during the refresh resolves to its space", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		ref, err := resolveDataSpaceRef(context.Background(), rig.cfg, space.MachineConfig{}, rig.root, "fetch", fetch, true,
			func(context.Context) error { rig.seedPackage(t, "bravo", "beta"); return nil }, io.Discard)
		if err != nil || ref.ID != "bravo" {
			t.Fatalf("resolveDataSpaceRef = %q, %v; want bravo", ref.ID, err)
		}
	})

	t.Run("explicit --space wins without consulting any mirror", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.seedPackage(t, "alpha", "beta")
		rig.seedPackage(t, "bravo", "beta")
		for _, args := range [][]string{
			{"fetch", dataResolutionPackage, "--to", "/tmp/out", "--space", "bravo"},
			{"fetch", "--space=bravo", dataResolutionPackage, "--to", "/tmp/out"},
		} {
			ref, refreshes, err := rig.resolveData(args, true)
			if err != nil || ref.ID != "bravo" || refreshes != 0 {
				t.Fatalf("resolveData(%v) = %q, %d refreshes, %v; want bravo, 0, nil", args, ref.ID, refreshes, err)
			}
		}
	})

	t.Run("an unknown --space refuses, naming the connected ones", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		_, _, err := rig.resolveData([]string{"fetch", dataResolutionPackage, "--to", "/tmp/out", "--space", "nowhere"}, true)
		wantErrContains(t, err, "data fetch:", `--space "nowhere" is not a connected space`, "alpha, bravo")
	})

	t.Run("pack lands in the space that holds the contract, and stays offline", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.publish(t, "bravo")
		pack := []string{"pack", "--contract", "XC-beta-content-feed@1.0.0", "--from", "/tmp/src", "--profile", "synthetic", "--format", "json"}
		ref, refreshes, err := rig.resolveData(pack, false)
		if err != nil || ref.ID != "bravo" || refreshes != 0 {
			t.Fatalf("resolveData = %q, %d refreshes, %v; want bravo, 0, nil", ref.ID, refreshes, err)
		}
	})

	t.Run("pack of a contract no space holds refuses instead of guessing the first", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		pack := []string{"pack", "--contract", "XC-beta-content-feed@1.0.0", "--from", "/tmp/src", "--profile", "synthetic", "--format", "json"}
		_, refreshes, err := rig.resolveData(pack, false)
		wantErrContains(t, err, "data pack:", "XC-beta-content-feed", "spaces searched: alpha, bravo", "--space <id>")
		if refreshes != 0 {
			t.Fatalf("pack refreshed %d times; it must stay offline", refreshes)
		}
	})

	t.Run("request with the contract in two spaces refuses, naming both and --space", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.publish(t, "alpha")
		rig.publish(t, "bravo")
		request := []string{"request", "--producer", "beta", "--contract", "XC-beta-content-feed@1.0.0", "--interim-behavior", "wait"}
		_, _, err := rig.resolveData(request, true)
		wantErrContains(t, err, "data request:", "is published in 2 connected spaces (alpha, bravo)", "--space <id>")
	})

	t.Run("an XW id is still the id walk", func(t *testing.T) {
		t.Parallel()
		rig := newContractResolutionRig(t, "alpha", "bravo")
		rig.write(t, "bravo", "beta/exchanges/XW-beta-20261204-aaaa.md", "placeholder\n")
		ref, _, err := rig.resolveData([]string{"deliver", "--for", "XW-beta-20261204-aaaa", "--from", "/tmp/src"}, true)
		if err != nil || ref.ID != "bravo" {
			t.Fatalf("resolveData = %q, %v; want bravo", ref.ID, err)
		}
	})
}

func TestDataTargetArgsIgnoresSpaceFlagValue(t *testing.T) {
	t.Parallel()

	// A --space value must be skipped like any other flag value, or the verb's
	// routing id would be lost and the call would fall to cfg.Spaces[0].
	tests := map[string][]string{
		"fetch":   {"fetch", "--space", "bravo", dataResolutionPackage, "--to", "/x"},
		"verify":  {"verify", dataResolutionPackage, "--space=bravo"},
		"pack":    {"pack", "--space", "bravo", "--contract", "XC-beta-content-feed@1.0.0", "--from", "/x"},
		"request": {"request", "--space", "bravo", "--contract", "XC-beta-content-feed@1.0.0", "--producer", "beta"},
	}
	for name, args := range tests {
		got := dataTargetArgs(args)
		if len(got) != 1 {
			t.Fatalf("%s: dataTargetArgs(%v) = %v, want one routing id", name, args, got)
		}
	}
	if got := dataTargetArgs([]string{"fetch", "--space", "bravo", dataResolutionPackage}); len(got) != 1 || got[0] != dataResolutionPackage {
		t.Fatalf("fetch routes on %v, want [%s]", got, dataResolutionPackage)
	}
}
