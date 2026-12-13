package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ydnikolaev/go-foundation/units/adoption"
)

// whatsnewFixtureCorpus is a fixed, already version-ascending 3-entry
// corpus (mirrors adoption.Load's own postcondition) covering every impact
// (high/normal/low) and every Action.Scope (space/local/none) the render
// path branches on.
func whatsnewFixtureCorpus() []adoption.Release {
	return []adoption.Release{
		{
			Schema: "release-notes/v1", Version: "0.2.0", Released: "2026-01-01", Headline: "H2",
			Changes: []adoption.Change{
				{ID: "A", Kind: "feat", Impact: "low", Subject: "s2-low", Detail: "detail two",
					Action: adoption.Action{Scope: "none", Why: "w2"}},
			},
		},
		{
			Schema: "release-notes/v1", Version: "0.3.0", Released: "2026-02-01", Headline: "H3",
			Changes: []adoption.Change{
				{ID: "B", Kind: "fix", Impact: "high", Subject: "s3-high", Detail: "detail three high",
					Action: adoption.Action{Scope: "space", Why: "w3", Detect: []string{"a2a outbox --json"}, Run: []string{"a2a lifecycle ack X"}}},
				{ID: "C", Kind: "feat", Impact: "normal", Subject: "s3-normal", Detail: "detail three normal",
					Action: adoption.Action{Scope: "none", Why: "w3n"}},
			},
		},
		{
			Schema: "release-notes/v1", Version: "0.4.0", Released: "2026-03-01", Headline: "H4",
			Changes: []adoption.Change{
				{ID: "D", Kind: "feat", Impact: "normal", Subject: "s4-local", Detail: "detail four local",
					Action: adoption.Action{Scope: "local", Why: "w4"}},
			},
		},
	}
}

func whatsnewTestCommand(binaryVersion string, load func() ([]adoption.Release, error)) *WhatsnewCommand {
	c := NewWhatsnewCommand(binaryVersion, false)
	c.load = load
	c.loadCurrentIssues = func() ([]adoption.Change, error) { return nil, nil }
	return c
}

func fixedWhatsnewLoad() ([]adoption.Release, error) {
	return whatsnewFixtureCorpus(), nil
}

func TestWhatsnewSinceRangeBoundedByBinaryVersion(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("0.4.0", fixedWhatsnewLoad)
	var out, errOut bytes.Buffer
	code := c.Run(context.Background(), []string{"--since", "0.2.0"}, IO{Stdout: &out, Stderr: &errOut})
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut.String())
	}
	text := out.String()
	// newest-first: v0.4.0 must appear before v0.3.0.
	i4 := strings.Index(text, "v0.4.0")
	i3 := strings.Index(text, "v0.3.0")
	if i4 < 0 || i3 < 0 || i4 > i3 {
		t.Fatalf("expected v0.4.0 before v0.3.0 (newest-first), got:\n%s", text)
	}
	if strings.Contains(text, "v0.2.0") {
		t.Fatalf("since=0.2.0 must exclude v0.2.0 itself, got:\n%s", text)
	}
}

func TestWhatsnewNoSinceExactMatch(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("0.3.0", fixedWhatsnewLoad)
	var out, errOut bytes.Buffer
	code := c.Run(context.Background(), nil, IO{Stdout: &out, Stderr: &errOut})
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut.String())
	}
	text := out.String()
	if !strings.Contains(text, "v0.3.0") || !strings.Contains(text, "H3") {
		t.Fatalf("expected the exact 0.3.0 entry, got:\n%s", text)
	}
	if strings.Contains(text, "v0.2.0") || strings.Contains(text, "v0.4.0") {
		t.Fatalf("expected ONLY the exact match, got:\n%s", text)
	}
	// impact ordering within one release: high before normal.
	iHigh := strings.Index(text, "s3-high")
	iNormal := strings.Index(text, "s3-normal")
	if iHigh < 0 || iNormal < 0 || iHigh > iNormal {
		t.Fatalf("expected high-impact change before normal-impact change, got:\n%s", text)
	}
}

func TestWhatsnewNoSinceDevBuildIsEmpty(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("dev", fixedWhatsnewLoad)
	var out, errOut bytes.Buffer
	code := c.Run(context.Background(), nil, IO{Stdout: &out, Stderr: &errOut})
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "no release notes for version dev") {
		t.Fatalf("expected the empty-corpus message, got: %q", out.String())
	}
}

func TestWhatsnewSinceWorksOnDevBuildUnbounded(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("dev", fixedWhatsnewLoad)
	var out, errOut bytes.Buffer
	code := c.Run(context.Background(), []string{"--since", "0.2.0"}, IO{Stdout: &out, Stderr: &errOut})
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut.String())
	}
	text := out.String()
	if !strings.Contains(text, "v0.3.0") || !strings.Contains(text, "v0.4.0") {
		t.Fatalf("expected --since to be unbounded above on an unparseable (dev) binary version, got:\n%s", text)
	}
}

func TestWhatsnewCurrentIssuesSurviveAnEmptySinceRange(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("0.4.0", fixedWhatsnewLoad)
	c.loadCurrentIssues = func() ([]adoption.Change, error) {
		return []adoption.Change{{
			ID: "KI-MACOS-ADHOC-SIGNING", Kind: adoption.KindKnownIssue,
			Impact: "normal", Subject: "macOS may ask once", Detail: "ad-hoc signed",
			Action: adoption.Action{Scope: "none", Why: "approve only the verified release"},
		}}, nil
	}

	var out, errOut bytes.Buffer
	code := c.Run(context.Background(), []string{"--since", "0.4.0", "--json"}, IO{Stdout: &out, Stderr: &errOut})
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut.String())
	}
	var decoded []adoption.Release
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("decode JSON: %v\n%s", err, out.String())
	}
	if len(decoded) != 1 || decoded[0].Version != "0.4.0" ||
		len(decoded[0].Changes) != 1 || decoded[0].Changes[0].ID != "KI-MACOS-ADHOC-SIGNING" {
		t.Fatalf("standing issue disappeared from empty range: %#v", decoded)
	}
}

func TestWhatsnewJSONShape(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("0.4.0", fixedWhatsnewLoad)
	var out, errOut bytes.Buffer
	code := c.Run(context.Background(), []string{"--since", "0.2.0", "--json"}, IO{Stdout: &out, Stderr: &errOut})
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut.String())
	}
	var decoded []adoption.Release
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("expected valid JSON: %v\noutput: %s", err, out.String())
	}
	if len(decoded) != 2 {
		t.Fatalf("expected 2 entries, got %d: %#v", len(decoded), decoded)
	}
	// Regression guard (S8 audit LOW): --json is the agent-facing machine
	// contract — it must emit snake_case keys and NEVER the internal Raw
	// byte blob. adoption.Release.Raw carries json:"-"; this pins that a
	// future tag removal would break the test, not silently leak.
	js := out.String()
	for _, forbidden := range []string{`"Raw"`, `"raw"`, `"Schema"`, `"Changes"`} {
		if strings.Contains(js, forbidden) {
			t.Errorf("--json leaked %s (want snake_case, no Raw): %s", forbidden, js)
		}
	}
	if !strings.Contains(js, `"schema"`) || !strings.Contains(js, `"headline"`) {
		t.Errorf("--json missing expected snake_case keys: %s", js)
	}
}

func TestWhatsnewJSONEmptyIsArrayNotNull(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("dev", fixedWhatsnewLoad)
	var out, errOut bytes.Buffer
	code := c.Run(context.Background(), []string{"--json"}, IO{Stdout: &out, Stderr: &errOut})
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut.String())
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("expected a bare [] for the empty case, got: %q", out.String())
	}
}

func TestWhatsnewUsageErrorOnPositionalArg(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("0.4.0", fixedWhatsnewLoad)
	var out, errOut bytes.Buffer
	code := c.Run(context.Background(), []string{"unexpected"}, IO{Stdout: &out, Stderr: &errOut})
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "usage: a2a whatsnew") {
		t.Fatalf("expected a usage message, got: %q", errOut.String())
	}
}

func TestWhatsnewUsageErrorOnBadFlag(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("0.4.0", fixedWhatsnewLoad)
	var out, errOut bytes.Buffer
	code := c.Run(context.Background(), []string{"--nonsense"}, IO{Stdout: &out, Stderr: &errOut})
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
}

func TestWhatsnewLoadError(t *testing.T) {
	t.Parallel()
	wantErr := errors.New("corpus load boom")
	c := whatsnewTestCommand("0.4.0", func() ([]adoption.Release, error) { return nil, wantErr })
	var out, errOut bytes.Buffer
	code := c.Run(context.Background(), nil, IO{Stdout: &out, Stderr: &errOut})
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "whatsnew:") || !strings.Contains(errOut.String(), "corpus load boom") {
		t.Fatalf("expected an actionable error message, got: %q", errOut.String())
	}
}

func TestWhatsnewActionScopeRendering(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("0.3.0", fixedWhatsnewLoad)
	var out, errOut bytes.Buffer
	code := c.Run(context.Background(), nil, IO{Stdout: &out, Stderr: &errOut})
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut.String())
	}
	text := out.String()
	// scope: space (s3-high) renders why/detect/run.
	if !strings.Contains(text, "→ why: w3") {
		t.Fatalf("expected the scope:space directive's why line, got:\n%s", text)
	}
	if !strings.Contains(text, "detect: a2a outbox --json") {
		t.Fatalf("expected the scope:space directive's detect line, got:\n%s", text)
	}
	if !strings.Contains(text, "run: a2a lifecycle ack X") {
		t.Fatalf("expected the scope:space directive's run line, got:\n%s", text)
	}
	// scope: none (s3-normal) must NOT render a why line for w3n.
	if strings.Contains(text, "why: w3n") {
		t.Fatalf("scope:none must not render an action directive, got:\n%s", text)
	}
}

func TestWhatsnewLocalScopeAlsoRenders(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("0.4.0", fixedWhatsnewLoad)
	var out, errOut bytes.Buffer
	code := c.Run(context.Background(), nil, IO{Stdout: &out, Stderr: &errOut})
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "→ why: w4") {
		t.Fatalf("expected scope:local to also render its why line, got:\n%s", out.String())
	}
}

func TestWhatsnewWrapDetailWrapsLongLines(t *testing.T) {
	t.Parallel()
	long := "one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen twenty"
	lines := whatsnewWrapDetail(long, "    ", 30)
	if len(lines) < 2 {
		t.Fatalf("expected the long detail to wrap across multiple lines, got %d: %v", len(lines), lines)
	}
	for _, l := range lines {
		if len(l) > 30+len("nineteen") {
			t.Errorf("line exceeds a reasonable bound: %q", l)
		}
		if !strings.HasPrefix(l, "    ") {
			t.Errorf("expected every wrapped line to carry the indent, got %q", l)
		}
	}
}

func TestWhatsnewWrapDetailEmpty(t *testing.T) {
	t.Parallel()
	if lines := whatsnewWrapDetail("", "  ", 76); lines != nil {
		t.Fatalf("expected nil for empty detail, got %v", lines)
	}
}

func TestWhatsnewImpactOrderUnknownImpactSortsLast(t *testing.T) {
	t.Parallel()
	// 3 is the size of notes' own impact vocabulary (high/normal/low); an
	// unknown impact ranks after all of them. Asserted as a literal now that
	// the rank map lives in internal/notes and is not exported.
	if got := whatsnewImpactOrder("weird"); got != 3 {
		t.Fatalf("whatsnewImpactOrder(weird) = %d, want 3 (sorts after every known impact)", got)
	}
	if whatsnewImpactOrder("low") >= whatsnewImpactOrder("weird") {
		t.Fatalf("expected an unrecognized impact to sort after low")
	}
}

func TestWhatsnewSynopsisAndName(t *testing.T) {
	t.Parallel()
	c := NewWhatsnewCommand("0.4.0", false)
	if c.Name() != "whatsnew" {
		t.Fatalf("Name() = %q", c.Name())
	}
	if c.Synopsis() == "" {
		t.Fatal("expected a non-empty synopsis")
	}
}

// whatsnewUnreleasedCorpus is a released 0.3.0 plus a 0.4.0 note authored
// ahead of its tag: the corpus a local delivery build (stamped 0.3.0) carries.
func whatsnewUnreleasedCorpus() ([]adoption.Release, error) {
	corpus := whatsnewFixtureCorpus()
	corpus[2].Released = adoption.Unreleased
	return corpus, nil
}

func TestWhatsnewNoSinceLocalBuildAlsoShowsUnreleasedNotes(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("0.3.0", whatsnewUnreleasedCorpus)
	c.local = true
	var out, errOut bytes.Buffer
	if code := c.Run(context.Background(), nil, IO{Stdout: &out, Stderr: &errOut}); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut.String())
	}
	text := out.String()
	i4, i3 := strings.Index(text, "v0.4.0 (unreleased)"), strings.Index(text, "v0.3.0")
	if i4 < 0 || i3 < 0 || i4 > i3 {
		t.Fatalf("a local build lists its unreleased 0.4.0 note, marked, before 0.3.0:\n%s", text)
	}
	if strings.Contains(text, "v0.2.0") {
		t.Fatalf("a released, older version stays out:\n%s", text)
	}
}

func TestWhatsnewNoSinceLocalBuildJSONCarriesUnreleasedNotes(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("0.3.0", whatsnewUnreleasedCorpus)
	c.local = true
	var out, errOut bytes.Buffer
	if code := c.Run(context.Background(), []string{"--json"}, IO{Stdout: &out, Stderr: &errOut}); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut.String())
	}
	var got []adoption.Release
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("json: %v\n%s", err, out.String())
	}
	if len(got) != 2 || got[0].Version != "0.3.0" || got[1].Version != "0.4.0" || got[1].Released != adoption.Unreleased {
		t.Fatalf("want 0.3.0 then the unreleased 0.4.0, got %+v", got)
	}
}

func TestWhatsnewNoSinceReleaseBuildHidesUnreleasedNotes(t *testing.T) {
	t.Parallel()
	c := whatsnewTestCommand("0.3.0", whatsnewUnreleasedCorpus)
	var out, errOut bytes.Buffer
	if code := c.Run(context.Background(), nil, IO{Stdout: &out, Stderr: &errOut}); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut.String())
	}
	if text := out.String(); strings.Contains(text, "v0.4.0") || !strings.Contains(text, "v0.3.0") {
		t.Fatalf("a release build shows only its own release:\n%s", text)
	}
}
