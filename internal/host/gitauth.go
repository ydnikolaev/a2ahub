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

const (
	redacted = "REDACTED"
	// minSecretLen is the shortest part of a URL's userinfo that is searched
	// for on its own: a shorter one would rewrite ordinary words.
	minSecretLen = 4
)

var (
	// valueURL matches a value that is one http(s) URL, up to its last `@`: a
	// password typed unencoded can hold any byte. Its groups are the scheme and
	// the userinfo.
	valueURL = regexp.MustCompile(`(?is)^(https?://)(.*)@`)
	// textURL matches a URL inside free text up to the last `@` of its
	// authority; it stops where an authority ends, so two URLs stay apart.
	textURL = regexp.MustCompile(`(?i)(https?://)[^\s/?#"<>]*@`)
)

// RedactURL returns value, a repository address, with the userinfo of an http(s)
// URL masked, for error and output text only: the URL git is given keeps it. A
// value that is one URL is masked from `://` to its last `@`, so a path holding
// an `@` is over-masked. An scp or ssh address holds no secret and stays as it
// is. git's own output is free text and goes through RedactGitOutput.
func RedactURL(value string) string {
	return redactTextURLs(valueURL.ReplaceAllString(value, "${1}"+redacted+"@"))
}

func redactTextURLs(text string) string {
	return textURL.ReplaceAllString(text, "${1}"+redacted+"@")
}

// redactArgUserinfo masks, in output, the userinfo of the URL that arg is, and
// its password part, as they are written in arg.
func redactArgUserinfo(output, arg string) string {
	url := valueURL.FindStringSubmatch(arg)
	if url == nil || url[2] == "" {
		return output
	}
	userinfo := url[2]
	output = strings.ReplaceAll(output, "://"+userinfo+"@", "://"+redacted+"@")
	_, password, _ := strings.Cut(userinfo, ":")
	for _, secret := range []string{strings.TrimSuffix(userinfo, ":"), password} {
		if len(secret) >= minSecretLen {
			output = strings.ReplaceAll(output, secret, redacted)
		}
	}
	return output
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
// carried (the header's, encoded and decoded, and a URL's userinfo), any
// authorization header and the userinfo of any http(s) URL, which git can echo
// from a config the argv does not show.
func RedactGitOutput(output string, args []string) string {
	for _, arg := range args {
		// Before the pattern below, which would cut a literal userinfo in two.
		output = redactArgUserinfo(output, arg)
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
	return redactTextURLs(authorizationHeader.ReplaceAllString(output, "${1}"+redacted))
}
