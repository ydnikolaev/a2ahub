// size: small
package notification_test

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/notification"
)

// exitStatus stands for *exec.ExitError without starting a process.
type exitStatus int

func (e exitStatus) Error() string { return "exit status " + strconv.Itoa(int(e)) }
func (e exitStatus) ExitCode() int { return int(e) }

var (
	errExit3   = fmt.Errorf("A2ANotifier failed: %w", exitStatus(3))
	errKilled  = fmt.Errorf("A2ANotifier failed: %w", exitStatus(-1))
	errTimeout = errors.New("A2ANotifier timed out")
)

const repair = "run `a2a notifications install --channel macos` from the project root to repair it"

func document(cliVersion, handshake string) []byte {
	return []byte(`{"product_version":"1.2.0","protocol_version":1,"permission":"authorized",` +
		`"login_item":"enabled","cli_path":"/opt/a2a","cli_version":"` + cliVersion +
		`","cli_handshake":"` + handshake + `"}`)
}

func answered(handshake, detail string) notification.ComponentHealth {
	return notification.ComponentHealth{
		Version: "1.2.0", Protocol: 1, Permission: "authorized", LoginItem: "enabled",
		Handshake: handshake, Detail: detail,
	}
}

func failed(err error) notification.ComponentHealth {
	return notification.ComponentHealth{Handshake: "failed", Detail: err.Error()}
}

func TestReadAppStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		raw  []byte
		err  error
		want notification.ComponentHealth
	}{
		{"exit 3 with a document", document("1.2.0", "mismatch"), errExit3,
			answered("mismatch", "the macOS companion is configured for a2a 1.2.0, but a2a 1.2.3 is running; "+repair)},
		{"mismatch at the running version names the configured path", document("1.2.3", "mismatch"), errExit3,
			answered("mismatch", "the macOS companion is configured for a2a 1.2.3, the version running, "+
				"but /opt/a2a did not answer with it; "+repair)},
		{"exit 3 with junk", []byte("A2A Notifier: invalid configuration"), errExit3, failed(errExit3)},
		{"exit 3 with a document that has no handshake", []byte(`{}`), errExit3, failed(errExit3)},
		{"exit 3 with a document that says ok", document("1.2.3", "ok"), errExit3, answered("failed", errExit3.Error())},
		{"exit 0", document("1.2.3", "ok"), nil, answered("ok", "")},
		{"timeout", document("1.2.0", "mismatch"), errTimeout, failed(errTimeout)},
		{"killed by a signal", document("1.2.0", "mismatch"), errKilled, failed(errKilled)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var got notification.ComponentHealth
			notification.ReadAppStatus(&got, tc.raw, tc.err, "1.2.3")
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("health = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestExtensionMismatchNamesTheRepairForThatProfile(t *testing.T) {
	t.Parallel()
	got := notification.ExtensionMismatch("My Work", "/Apps/Visual Studio Code.app/bin/code", "1.2.0", "v1.2.3")
	want := "the VS Code extension is built for a2a 1.2.0, but a2a 1.2.3 is running; run " +
		"`a2a notifications install --channel vscode --profile 'My Work' --code '/Apps/Visual Studio Code.app/bin/code'` " +
		"from the project root to repair it"
	if got != want {
		t.Fatalf("detail = %q, want %q", got, want)
	}
}
