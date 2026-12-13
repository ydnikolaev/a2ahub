// size: small
package cli

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/contractlag"
	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

var doctorLagNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// doctorLagMirror is the one mirror path every case resolves to; no file is
// ever on disk, doctorLagDoctor serves the few the checks read.
const doctorLagMirror = "/unused/mirror"

// doctorLagDoctor is a doctor whose "contract lag" read returns the given
// report and error, over an in-memory mirror holding a readable space.yaml and
// the CI workflow file (files the other rows read).
func doctorLagDoctor(report contractlag.Report, readErr error) *DoctorCommand {
	files := map[string]string{
		filepath.Join(doctorLagMirror, "space.yaml"):                               reachableSpaceYAML,
		filepath.Join(doctorLagMirror, ".github", "workflows", "a2a-validate.yml"): "name: a2a-validate\n",
	}
	cmd := reachableDoctor(doctorLagMirror)
	cmd.readFile = func(path string) ([]byte, error) {
		if body, ok := files[path]; ok {
			return []byte(body), nil
		}
		return nil, fs.ErrNotExist
	}
	cmd.readContractLag = func(context.Context, string, []cache.SpaceMirror) (contractlag.Report, error) {
		return report, readErr
	}
	return cmd
}

func doctorLagReport(complete bool, grace any, publishedDaysAgo int) contractlag.Report {
	return contractlag.Judge(contractlag.Input{
		Complete: complete,
		Pairings: []contractlag.Pairing{{
			Side: contractlag.SideConsumer, Space: "getvisa", Contract: "XC-axon-ingest", Consumer: "seomatrix", Provider: "axon",
			PinnedMajor: 1, LatestVersion: "2.0.0", LatestMajor: 2,
			AboveSince: doctorLagNow.Add(-time.Duration(publishedDaysAgo) * 24 * time.Hour), Grace: grace,
		}},
	}, doctorLagNow)
}

// TestDoctorContractLagRow is the `contract lag` row's three outcomes (PASS,
// WARN, UNVERIFIED), and that the WARN and the UNVERIFIED name the verb.
func TestDoctorContractLagRow(t *testing.T) {
	t.Parallel()
	cfg := space.ProjectConfig{System: "seomatrix", Spaces: []space.Ref{{ID: "getvisa"}}}
	unmeasured := contractlag.Judge(contractlag.Input{Complete: false, Degradations: []contractlag.Degradation{{
		Space: "getvisa", System: "axon", Path: "axon/consumes.yaml", Code: "registry-unreadable", Reason: "bad yaml",
	}}}, doctorLagNow)
	noManifest := doctorLagDoctor(contractlag.Report{}, nil)
	noManifest.readFile = func(string) ([]byte, error) { return nil, fs.ErrNotExist }

	for _, tc := range []struct {
		name       string
		cmd        *DoctorCommand
		cfg        space.ProjectConfig
		want       doctorCheckStatus
		wantDetail []string
	}{
		{"zero connected spaces passes with no detail", newTestDoctorCommand(), space.ProjectConfig{}, doctorCheckPass, nil},
		{"a pairing within its grace: PASS", doctorLagDoctor(doctorLagReport(true, 30, 5), nil), cfg, doctorCheckPass, nil},
		{"a pairing past its grace: WARN naming it and the verb", doctorLagDoctor(doctorLagReport(true, 30, 31), nil), cfg, doctorCheckWarn,
			[]string{"XC-axon-ingest", "seomatrix", "past grace", "run `a2a contract lag`"}},
		{"a read that did not measure everything: UNVERIFIED, never PASS", doctorLagDoctor(unmeasured, nil), cfg, doctorCheckUnverified,
			[]string{"bad yaml", "a2a contract lag"}},
		{"a grace that cannot be judged: UNVERIFIED", doctorLagDoctor(doctorLagReport(true, "thirty", 31), nil), cfg, doctorCheckUnverified,
			[]string{"could not be judged"}},
		{"a read that failed: UNVERIFIED", doctorLagDoctor(contractlag.Report{}, errors.New("boom")), cfg, doctorCheckUnverified,
			[]string{"boom"}},
		{"a mirror that cannot be read: UNVERIFIED", noManifest, cfg, doctorCheckUnverified,
			[]string{"getvisa: space.yaml could not be read"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			status, detail := tc.cmd.doctorCheckContractLag(context.Background(), tc.cfg, space.MachineConfig{})
			if status != tc.want {
				t.Fatalf("status = %s (%q), want %s", status, detail, tc.want)
			}
			if tc.wantDetail == nil && detail != "" {
				t.Fatalf("detail = %q, want none", detail)
			}
			for _, want := range tc.wantDetail {
				if !strings.Contains(detail, want) {
					t.Errorf("detail = %q, want it to contain %q", detail, want)
				}
			}
		})
	}
}

// TestDoctorContractLagWarnKeepsExitZero runs the whole doctor: the row prints
// its WARN and the exit code stays 0, because the row is advisory.
func TestDoctorContractLagWarnKeepsExitZero(t *testing.T) {
	t.Parallel()
	cmd := doctorLagDoctor(doctorLagReport(true, 30, 31), nil)
	cmd.resolveCredential = func(context.Context, string, space.CredentialReference) (host.Credential, error) {
		return host.Credential{Token: "test-token"}, nil
	}
	cmd.loadProjectConfig = func(string) (space.ProjectConfig, error) {
		return space.ProjectConfig{System: "seomatrix", Spaces: []space.Ref{{ID: "getvisa", RepoURL: "https://example.invalid/getvisa.git"}}}, nil
	}
	cmd.loadMachineConfig = func(string) (space.MachineConfig, error) { return space.MachineConfig{}, nil }
	cmd.lookupGit = func() error { return nil }
	cmd.cloneOrFetch = func(context.Context, string, string, host.Credential) error { return nil }

	var stdout, stderr bytes.Buffer
	code := cmd.Run(context.Background(), nil, IO{Stdout: &stdout, Stderr: &stderr})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (an advisory row must not fail doctor); stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "contract lag: WARN: 1 pairing(s) past grace: XC-axon-ingest") {
		t.Fatalf("stdout missing the WARN line; got %q", stdout.String())
	}
}
