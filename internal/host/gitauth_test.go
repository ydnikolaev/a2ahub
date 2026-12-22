package host

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGitAuthArgsEmptyCredentialIsTokenless(t *testing.T) {
	t.Parallel()

	if got := GitAuthArgs(Credential{}); got != nil {
		t.Fatalf("GitAuthArgs(empty) = %q, want nil — a public repo must stay reachable with no token", got)
	}
}

func TestGitAuthArgsCarriesTheTokenOnlyInAPerInvocationOverride(t *testing.T) {
	t.Parallel()

	const token = "ghp_example_token_value"
	got := GitAuthArgs(Credential{Token: token})

	if len(got) != 2 {
		t.Fatalf("GitAuthArgs = %q, want exactly 2 args", got)
	}
	if got[0] != "-c" {
		t.Fatalf("GitAuthArgs[0] = %q, want %q", got[0], "-c")
	}
	const prefix = "http.extraheader=AUTHORIZATION: basic "
	if !strings.HasPrefix(got[1], prefix) {
		t.Fatalf("GitAuthArgs[1] = %q, want prefix %q", got[1], prefix)
	}

	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(got[1], prefix))
	if err != nil {
		t.Fatalf("credential arg is not base64: %v", err)
	}
	if want := "x-access-token:" + token; string(decoded) != want {
		t.Fatalf("decoded credential = %q, want %q", decoded, want)
	}

	// The token must ride in the header and nowhere else. A URL-embedded
	// token would be written to remote.origin.url by git and echoed back in
	// its own error messages.
	for _, arg := range got {
		if strings.Contains(arg, token) && !strings.HasPrefix(arg, prefix) {
			t.Fatalf("arg %q carries the raw token outside the encoded header", arg)
		}
	}
}

// The renderer keeps an argv and git's own output readable while the
// credential GitAuthArgs put there stays out of both.
func TestRedactGitKeepsTheCredentialOutOfArgvAndOutput(t *testing.T) {
	t.Parallel()

	const token = "TEST-REDACT-CREDENTIAL-DO-NOT-SHIP"
	encoded := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	auth := func() []string { return GitAuthArgs(Credential{Token: token}) }
	const answer = "fatal: repository not found"

	for name, args := range map[string][]string{
		"clone":          append(auth(), "clone", "https://example.invalid/o/r", "/tmp/m"),
		"after -C":       append(append([]string{"-C", "/tmp/m"}, auth()...), "fetch", "origin"),
		"url scoped key": {"-c", "http.https://example.invalid/.ExtraHeader=AUTHORIZATION: basic " + encoded, "push", "origin"},
		"joined flag":    {"--config=http.extraheader=AUTHORIZATION: basic " + encoded, "clone"},
	} {
		before := slices.Clone(args)
		shown := strings.Join(RedactGitArgv(args), " ")
		output := RedactGitOutput("trace: "+strings.Join(args, " ")+"\nsent "+encoded+" for "+token+"\n"+answer, args)
		for _, secret := range []string{token, encoded} {
			if strings.Contains(shown, secret) || strings.Contains(output, secret) {
				t.Errorf("%s: the credential is still shown:\n%s\n%s", name, shown, output)
			}
		}
		for _, arg := range args {
			if !strings.Contains(arg, encoded) && !strings.Contains(shown, arg) {
				t.Errorf("%s: %q is gone from %q", name, arg, shown)
			}
		}
		if !strings.Contains(output, answer) {
			t.Errorf("%s: git's answer is gone from %q", name, output)
		}
		if !slices.Equal(args, before) {
			t.Errorf("%s: rendering changed the argv git runs with", name)
		}
	}

	if got := RedactGitOutput("> Authorization: Basic c2VjcmV0", nil); strings.Contains(got, "c2VjcmV0") {
		t.Errorf("a header the argv did not carry is still shown: %q", got)
	}
}

// A refused push or remote read puts git's stderr into the error.
func TestAFailedPushOrRemoteReadNeverPrintsTheCredential(t *testing.T) {
	// reason: t.Setenv (PATH) cannot run in a parallel test.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	shimDir := filepath.Join(wd, "testdata", "failing-git")
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	const token = "TEST-REDACT-CREDENTIAL-DO-NOT-SHIP"
	encoded := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	credential := Credential{Token: token}
	_, pushErr := (gitOps{}).PushBranch(context.Background(), PushBranchRequest{
		RepoDir: shimDir, LocalRef: "HEAD", Branch: "b", RemoteURL: "https://example.invalid/o/r", Credential: credential,
	})
	_, readErr := (gitOps{}).ReadRemoteBranch(context.Background(), RemoteBranchRequest{
		RepoDir: shimDir, Branch: "b", RemoteURL: "https://example.invalid/o/r", Credential: credential,
	})
	for name, err := range map[string]error{"push": pushErr, "ls-remote": readErr} {
		if err == nil {
			t.Fatalf("%s: succeeded against a failing git", name)
		}
		if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), encoded) {
			t.Errorf("%s: the error carries the credential:\n%s", name, err)
		}
		if !strings.Contains(err.Error(), name) {
			t.Errorf("%s: the error does not name the subcommand:\n%s", name, err)
		}
	}
}

// TestGitAuthArgsReturnsAFreshSliceEachCall guards the aliasing bug every
// caller here is one line away from: each call site does
// `append(GitAuthArgs(c), subcommand...)`, and if two calls shared a backing
// array the second append would overwrite the first invocation's argv.
func TestGitAuthArgsReturnsAFreshSliceEachCall(t *testing.T) {
	t.Parallel()

	credential := Credential{Token: "t"}
	first := append(GitAuthArgs(credential), "clone")
	second := append(GitAuthArgs(credential), "fetch")

	if first[len(first)-1] != "clone" {
		t.Fatalf("first argv was clobbered by the second: %q", first)
	}
	if second[len(second)-1] != "fetch" {
		t.Fatalf("second argv is wrong: %q", second)
	}
}

// A token written into a repository URL (an operator's config, a mirror's
// remote.origin.url) is masked wherever git's argv or output is shown. The
// scheme, host and path stay readable; scp and ssh forms carry no secret.
func TestRedactGitMasksTheUserinfoOfAnHTTPURL(t *testing.T) {
	t.Parallel()

	const token = "TEST-FAKE-URL-TOKEN-DO-NOT-SHIP"
	for name, tc := range map[string]struct{ in, want string }{
		"token":             {"https://" + token + "@host/x.git", "https://REDACTED@host/x.git"},
		"user and token":    {"https://user:" + token + "@host/x.git", "https://REDACTED@host/x.git"},
		"at in password":    {"https://user:p@" + token + "@host/x.git", "https://REDACTED@host/x.git"},
		"http with port":    {"HTTP://" + token + "@host:8443/x", "HTTP://REDACTED@host:8443/x"},
		"quoted by git":     {"unable to access 'https://" + token + "@host/x.git/': 403", "unable to access 'https://REDACTED@host/x.git/': 403"},
		"url scoped config": {"url.https://" + token + "@host/.insteadOf=https://host/", "url.https://REDACTED@host/.insteadOf=https://host/"},
		"scp form":          {"git@host:path/x.git", "git@host:path/x.git"},
		"ssh":               {"ssh://git@host/path", "ssh://git@host/path"},
		"ordinary":          {"https://host/o/x.git", "https://host/o/x.git"},
		"then an address":   {`"https://host","a@b.invalid" https://host a@b.invalid`, `"https://host","a@b.invalid" https://host a@b.invalid`},
	} {
		if got := RedactURL(tc.in); got != tc.want {
			t.Errorf("%s: RedactURL = %q, want %q", name, got, tc.want)
		}
		if got := RedactGitArgv([]string{"clone", tc.in}); !slices.Equal(got, []string{"clone", tc.want}) {
			t.Errorf("%s: RedactGitArgv = %q, want the URL shown as %q", name, got, tc.want)
		}
		// `fetch origin` names no URL, and git still echoes the configured one.
		if got := RedactGitOutput("fatal: "+tc.in, []string{"fetch", "origin"}); got != "fatal: "+tc.want {
			t.Errorf("%s: RedactGitOutput = %q, want %q", name, got, "fatal: "+tc.want)
		}
	}

	// One value that is one URL is masked up to its last `@`, whatever the
	// password holds; a path that holds an `@` is over-masked with it.
	for name, password := range map[string]string{
		"slash": "pa/ss", "question mark": "pa?ss", "hash": "pa#ss", "angle": "a<b",
		"quote": `pa"ss`, "space": "pa ss", "newline": "pa\nss",
	} {
		value := "https://user:" + password + "@host/x.git"
		const want = "https://REDACTED@host/x.git"
		if got := RedactURL(value); got != want {
			t.Errorf("%s: RedactURL = %q, want %q", name, got, want)
		}
		args := []string{"clone", value}
		if got := RedactGitArgv(args); !slices.Equal(got, []string{"clone", want}) {
			t.Errorf("%s: RedactGitArgv = %q, want the URL shown as %q", name, got, want)
		}
		// git echoes the URL it was given, and may name the password alone.
		got := RedactGitOutput("fatal: unable to access '"+value+"/': bad "+password+"ing", args)
		wantOutput := "fatal: unable to access '" + want + "/': bad " + password + "ing"
		if len(password) >= minSecretLen {
			wantOutput = "fatal: unable to access '" + want + "/': bad REDACTEDing"
		}
		if got != wantOutput {
			t.Errorf("%s: RedactGitOutput = %q, want %q", name, got, wantOutput)
		}
	}
	if got := RedactURL("https://host/p@v1"); got != "https://REDACTED@v1" {
		t.Errorf("at in the path: RedactURL = %q, want it over-masked", got)
	}

	// A URL that names no repository ends up in the parse error.
	_, err := ParseLocator("https://" + token + "@example.invalid")
	if err == nil || strings.Contains(err.Error(), token) {
		t.Errorf("ParseLocator error = %v, want a refusal without the token", err)
	}
}

// Output that holds two URLs keeps them apart, and a short or empty part of a
// URL in args never rewrites unrelated text.
func TestRedactGitOutputKeepsURLsAndOrdinaryTextApart(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		args     []string
		in, want string
	}{
		"two credentialed URLs": {
			nil,
			"from https://a:one@first/x to https://b:two@second/y done",
			"from https://REDACTED@first/x to https://REDACTED@second/y done",
		},
		"a plain URL then a credentialed one": {
			nil,
			"see https://first/x then https://b:two@second/y",
			"see https://first/x then https://REDACTED@second/y",
		},
		"two URLs in args": {
			[]string{"push", "https://u:se/cret1@first/x", "https://u:se?cret2@second/y"},
			"'https://u:se/cret1@first/x' and 'https://u:se?cret2@second/y'",
			"'https://REDACTED@first/x' and 'https://REDACTED@second/y'",
		},
		"an at inside the password": {
			[]string{"clone", "https://user:ab@cd/ef@host/x"},
			"'https://user:ab@cd/ef@host/x'",
			"'https://REDACTED@host/x'",
		},
		"short password": {
			[]string{"clone", "https://u:e@host/x"},
			"fatal: the remote end hung up",
			"fatal: the remote end hung up",
		},
		"empty password": {
			[]string{"clone", "https://git:@host/x"},
			"git: fatal",
			"git: fatal",
		},
		"ordinary URL": {
			[]string{"clone", "https://host/o/x.git"},
			"unable to access 'https://host/o/x.git/'",
			"unable to access 'https://host/o/x.git/'",
		},
		"scp address": {
			[]string{"clone", "git@host:o/x.git"},
			"git@host: Permission denied for git@host:o/x.git",
			"git@host: Permission denied for git@host:o/x.git",
		},
	} {
		if got := RedactGitOutput(tc.in, tc.args); got != tc.want {
			t.Errorf("%s: RedactGitOutput = %q, want %q", name, got, tc.want)
		}
	}
}
