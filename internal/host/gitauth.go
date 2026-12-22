package host

import (
	"encoding/base64"
	"regexp"
	"slices"
	"strings"
)

// GitAuthArgs returns the git global flags that authenticate ONE git
// invocation as credential, or nil when credential is empty.
//
// Every git subprocess in this product that talks to a remote goes through
// these args — push, ls-remote, the recovery fetch, and (since the private-
// space repair) internal/space's mirror clone/fetch. It is exported because
// internal/space needs it: the mirror read path was the one network git call
// that carried no credential at all, which made a space unreadable the moment
// its repository stopped being public.
//
// Two properties this shape exists for, both of which are about the token
// never outliving the process:
//
//  1. `-c http.extraheader=...` is a per-invocation config override. It is
//     never written to any file and never becomes part of a remote URL that
//     git would echo back in an error message, print in `remote -v`, or store
//     in `remote.origin.url`.
//  2. The returned args MUST be placed BEFORE the git subcommand
//     (`git -c ... clone`, never `git clone -c ...`). Git's own rule is that
//     `-c` after `clone` is persisted into the NEW repository's config — which
//     on this product's machine-shared mirrors would leave the token sitting
//     in `<mirror>/.git/config` for every project on the machine to read.
//     Callers are responsible for the ordering; TestGitAuthArgs pins the
//     contract, and internal/space routes every network git call through one
//     function so there is a single place that can get it wrong.
//
// The empty credential returning nil is load-bearing, not a convenience: a
// public space must stay readable with no token at all, so "no credential"
// has to mean "run git tokenless", never "fail".
//
// The header is a secret: error text shows an argv only through RedactGitArgv
// and git's own output only through RedactGitOutput.
func GitAuthArgs(credential Credential) []string {
	if credential.Token == "" {
		return nil
	}
	basicAuth := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + credential.Token))
	return []string{"-c", "http.extraheader=AUTHORIZATION: basic " + basicAuth}
}

const redacted = "REDACTED"

// urlUserinfo matches an http(s) URL up to the last `@` of its authority.
var urlUserinfo = regexp.MustCompile(`(?i)(https?://)[^\s/?#"<>]*@`)

// RedactURL returns text with the userinfo of every http(s) URL in it masked,
// for error and output text only: the URL git is given keeps it. An scp or ssh
// address holds no secret and stays as it is.
func RedactURL(text string) string {
	return urlUserinfo.ReplaceAllString(text, "${1}"+redacted+"@")
}

var (
	// extraHeader matches an `http[.<url>].extraheader` setting; its second
	// group is the last word of the value, which is the secret itself.
	extraHeader         = regexp.MustCompile(`(?is)(http\.(?:.*\.)?extraheader=)(?:.*\s)?(\S+).*`)
	authorizationHeader = regexp.MustCompile(`(?i)(authorization:\s*(?:basic|bearer|token)\s+)\S+`)
)

// RedactGitArgv returns a copy of a git argv that error text may show: the
// subcommand and ordinary arguments as they are, the value of any
// http.extraheader config and the userinfo of any http(s) URL masked.
func RedactGitArgv(args []string) []string {
	shown := slices.Clone(args)
	for i, arg := range shown {
		shown[i] = RedactURL(extraHeader.ReplaceAllString(arg, "${1}"+redacted))
	}
	return shown
}

// RedactGitOutput masks, in what git itself printed, the credential args
// carried (encoded and decoded), any authorization header and the userinfo of
// any http(s) URL, which git can echo from a config the argv does not show.
func RedactGitOutput(output string, args []string) string {
	for _, arg := range args {
		setting := extraHeader.FindStringSubmatch(arg)
		if setting == nil {
			continue
		}
		output = strings.ReplaceAll(output, setting[2], redacted)
		pair, err := base64.StdEncoding.DecodeString(setting[2])
		if _, token, found := strings.Cut(string(pair), ":"); err == nil && found && token != "" {
			output = strings.ReplaceAll(output, token, redacted)
		}
	}
	return RedactURL(authorizationHeader.ReplaceAllString(output, "${1}"+redacted))
}
