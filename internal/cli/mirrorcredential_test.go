package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/internal/space"
)

// declaredHost is a Host that only declares whether it needs a credential.
type declaredHost struct {
	host.Host
	needsCredential bool
}

func (h declaredHost) Capabilities() host.Capabilities {
	return host.Capabilities{NeedsCredential: h.needsCredential}
}

// TestSyncResolvesACredentialOnlyForAHostThatNeedsOne: a space on this machine
// reads no credential on sync, and a hosted one reads it as before, as does a
// URL no host can be opened for.
func TestSyncResolvesACredentialOnlyForAHostThatNeedsOne(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		needs   bool
		openErr error
		want    int
	}{
		"needs none":  {needs: false, want: 0},
		"needs one":   {needs: true, want: 1},
		"cannot open": {openErr: errors.New("no host"), want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			resolved := 0
			var fetched host.Credential
			cmd := NewSyncCommand("", "", "", NewNoopPendingMarker())
			cmd.loadProjectConfig = func(string) (space.ProjectConfig, error) {
				return space.ProjectConfig{Spaces: []space.Ref{{ID: "s", RepoURL: "https://example.invalid/o/r"}}}, nil
			}
			cmd.resolveCredential = func(context.Context, string, space.CredentialReference) (host.Credential, error) {
				resolved++
				return host.Credential{Token: "TEST-SYNC-CREDENTIAL-DO-NOT-SHIP"}, nil
			}
			cmd.cloneOrFetch = func(_ context.Context, _, _ string, credential host.Credential) error {
				fetched = credential
				return errors.New("stop after the fetch")
			}
			cmd.refreshUpdate = func(context.Context) {}
			cmd.SetHostOpener(func(string) (host.Host, host.Repo, error) {
				return declaredHost{needsCredential: tc.needs}, host.Repo{}, tc.openErr
			})

			stdio := IO{Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard}
			cmd.Run(context.Background(), nil, stdio)

			if resolved != tc.want || (fetched.Token != "") != (tc.want == 1) {
				t.Fatalf("resolved %d times (fetched with a token: %t), want %d", resolved, fetched.Token != "", tc.want)
			}
		})
	}
}

func TestMirrorCredentialFollowsTheWritePrecedenceAndDegrades(t *testing.T) {
	t.Parallel()

	machine := space.MachineConfig{Credentials: map[string]string{"getvisa": "env:CUSTOM_TOKEN"}}

	t.Run("passes the configured reference through", func(t *testing.T) {
		t.Parallel()

		var gotEnvVar string
		var gotRef space.CredentialReference
		resolve := func(_ context.Context, envVar string, ref space.CredentialReference) (host.Credential, error) {
			gotEnvVar, gotRef = envVar, ref
			return host.Credential{Token: "resolved"}, nil
		}

		got := mirrorCredential(context.Background(), resolve, "getvisa", machine)

		if got.Token != "resolved" {
			t.Fatalf("credential = %+v, want the resolved token", got)
		}
		if want := space.CredentialEnvVar("getvisa"); gotEnvVar != want {
			t.Fatalf("explicit env var = %q, want %q — the override is precedence step (a)", gotEnvVar, want)
		}
		if gotRef.Kind != "env" || gotRef.Env != "CUSTOM_TOKEN" {
			t.Fatalf("machine reference = %+v, want the parsed env:CUSTOM_TOKEN entry", gotRef)
		}
	})

	t.Run("an unresolvable credential degrades to tokenless", func(t *testing.T) {
		t.Parallel()

		resolve := func(context.Context, string, space.CredentialReference) (host.Credential, error) {
			return host.Credential{}, errors.New("no credential configured")
		}
		if got := mirrorCredential(context.Background(), resolve, "getvisa", machine); got.Token != "" {
			t.Fatalf("credential = %+v, want empty", got)
		}
	})

	t.Run("an unparseable machine reference does not block the env override", func(t *testing.T) {
		t.Parallel()

		broken := space.MachineConfig{Credentials: map[string]string{"getvisa": "!!not-a-reference"}}
		resolve := func(_ context.Context, _ string, ref space.CredentialReference) (host.Credential, error) {
			if ref.Kind != "" {
				t.Errorf("a broken reference must be dropped, got %+v", ref)
			}
			return host.Credential{Token: "from-env"}, nil
		}
		if got := mirrorCredential(context.Background(), resolve, "getvisa", broken); got.Token != "from-env" {
			t.Fatalf("credential = %+v, want the env override to still win", got)
		}
	})
}

// TestMirrorRefreshingCommandsCarryACredentialResolver names the three
// commands that refresh a mirror today and asserts each wires a resolver.
// mirrorCredential returns the empty credential when its resolver is nil, so a
// command that forgets to wire one compiles, runs, passes every existing test,
// and silently fetches tokenless forever — precisely the state this repair
// exists to leave behind.
//
// It is NOT the guard, despite once claiming to be: this list is
// hand-maintained, so a FOURTH command never joins it. That is the hole
// TestMirrorRefreshingStructsWireACredentialResolver
// (mirrorcredential_ast_test.go) closes, by discovering the same invariant
// from the package's own sources. This test survives it as the readable
// statement of which commands exist and what each is for — the AST gate can
// say "every struct with cloneOrFetch", but it cannot say "sync, connect and
// doctor, and here is why each one refreshes a mirror".
func TestMirrorRefreshingCommandsCarryACredentialResolver(t *testing.T) {
	t.Parallel()

	if got := NewSyncCommand("p", "m", "r", NewNoopPendingMarker()).resolveCredential; got == nil {
		t.Error("sync refreshes every connected space's mirror but wires no credential resolver")
	}
	if got := NewConnectCommand("p", "m", "r").resolveCredential; got == nil {
		t.Error("connect performs the FIRST clone of a space — including a private one — but wires no credential resolver")
	}
	if got := NewDoctorCommand(host.FixedOpener(host.NewFakeHost()), "0.0.0", "p", "m", "r").resolveCredential; got == nil {
		t.Error("doctor's space-access check fetches every mirror but wires no credential resolver")
	}
}
