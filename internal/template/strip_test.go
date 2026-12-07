package template_test

import (
	"bytes"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
	"github.com/ydnikolaev/a2ahub/internal/template"
	"gopkg.in/yaml.v3"
)

// draftFor renders a fresh draft the way the verb does (RenderNew) or at an
// explicit generation (Render), and reports false when that generation has no
// template for the type (v2 ships for only four types).
func draftFor(t *testing.T, typ, generation string) ([]byte, bool) {
	t.Helper()
	in := fixedInput(typ, idFor(typ))
	if generation == "new" {
		out, err := template.RenderNew(in, isJSONSchemaFixture)
		if err != nil {
			t.Fatalf("RenderNew(%q): %v", typ, err)
		}
		return out, true
	}
	in.EnvelopeSchema = generation
	out, err := template.Render(in)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false
		}
		t.Fatalf("Render(%q, %q): %v", typ, generation, err)
	}
	return out, true
}

func frontmatterOf(t *testing.T, raw []byte) artifact.Frontmatter {
	t.Helper()
	fm, err := artifact.ParseFrontmatter(raw)
	if err != nil {
		t.Fatalf("ParseFrontmatter: %v\n%s", err, raw)
	}
	return fm
}

func decodeYAML(t *testing.T, raw []byte) any {
	t.Helper()
	var v any
	if err := yaml.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode: %v\n%s", err, raw)
	}
	return v
}

// leftoverComments lists every frontmatter line that still carries a comment.
// The templates' own values contain no ` #`, so after stripping a fresh draft
// the list must be empty; a survivor means yaml.v3 changed a comment's text or
// position between template and draft.
func leftoverComments(fm artifact.Frontmatter) []string {
	var left []string
	for _, line := range strings.Split(string(fm.YAML), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || strings.Contains(line, " #") {
			left = append(left, line)
		}
	}
	return left
}

func TestStripGuidanceFreshDraftsLoseEveryTemplateComment(t *testing.T) {
	t.Parallel()
	generations := []string{"new", "envelope/v1", "envelope/v2"}
	ran := 0
	for _, typ := range template.Types() {
		for _, generation := range generations {
			t.Run(typ+"/"+generation, func(t *testing.T) {
				t.Parallel()
				draft, ok := draftFor(t, typ, generation)
				if !ok {
					return
				}
				// A body that looks like template guidance must survive: the
				// strip is frontmatter-only.
				draft = append(draft, "\n# proposed_change: \"<structured summary>\"   # REQUIRED when category is contract-change or process-change\nkeep # this\n"...)

				stripped, err := template.StripGuidance(draft)
				if err != nil {
					t.Fatalf("StripGuidance: %v", err)
				}
				before, after := frontmatterOf(t, draft), frontmatterOf(t, stripped)
				if left := leftoverComments(after); len(left) != 0 {
					t.Errorf("template comments survived the strip (%d):\n%s", len(left), strings.Join(left, "\n"))
				}
				if !bytes.Equal(before.Body, after.Body) {
					t.Errorf("body changed:\nwant %q\ngot  %q", before.Body, after.Body)
				}
				if !reflect.DeepEqual(decodeYAML(t, before.YAML), decodeYAML(t, after.YAML)) {
					t.Errorf("the stripped frontmatter decodes differently from the draft's")
				}
				if len(after.YAML) >= len(before.YAML) {
					t.Errorf("nothing was stripped from a fresh %s/%s draft (%d -> %d bytes)", typ, generation, len(before.YAML), len(after.YAML))
				}

				again, err := template.StripGuidance(stripped)
				if err != nil {
					t.Fatalf("second StripGuidance: %v", err)
				}
				if !bytes.Equal(again, stripped) {
					t.Errorf("a second pass changed the bytes:\nfirst  %q\nsecond %q", stripped, again)
				}
			})
			ran++
		}
	}
	if ran < 8*3 {
		t.Fatalf("table ran %d cases, want at least %d", ran, 8*3)
	}
}

func TestStripGuidanceKeepsWhatTheAuthorWrote(t *testing.T) {
	t.Parallel()
	draft, ok := draftFor(t, "work_request", "envelope/v2")
	if !ok {
		t.Fatal("work_request has no envelope/v2 template")
	}
	text := string(draft)
	// A comment-only line of the author's, between template lines.
	text = strings.Replace(text, "priority: p3\n", "# author: this one is mine\npriority: p3 # author: trailing note\n", 1)
	// A key the template carries a trailing comment on, with different text.
	text = strings.Replace(text, "needed_by: <YYYY-MM-DD> # ", "needed_by: <YYYY-MM-DD> # author override of: ", 1)

	stripped, err := template.StripGuidance([]byte(text))
	if err != nil {
		t.Fatalf("StripGuidance: %v", err)
	}
	got := string(stripped)
	for _, want := range []string{
		"# author: this one is mine\n",
		"priority: p3 # author: trailing note\n",
		"needed_by: <YYYY-MM-DD> # author override of: ",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the author's comment %q was removed:\n%s", want, got)
		}
	}
	if strings.Contains(got, "# REQUIRED when category") {
		t.Errorf("a template comment survived:\n%s", got)
	}
}

func TestStripGuidanceQuotesAndBlockScalarsAreContent(t *testing.T) {
	t.Parallel()
	draft, ok := draftFor(t, "work_request", "envelope/v2")
	if !ok {
		t.Fatal("work_request has no envelope/v2 template")
	}
	text := string(draft)
	needle := `interim_behavior: "<what you do until this is resolved>" # required when blocking: false`
	if !strings.Contains(text, needle) {
		t.Fatalf("fixture drifted: %q not in the rendered draft:\n%s", needle, text)
	}

	t.Run("a quoted value containing a hash is untouched while the real comment goes", func(t *testing.T) {
		t.Parallel()
		edited := strings.Replace(text, needle, `interim_behavior: "wait # for it" # required when blocking: false`, 1)
		stripped, err := template.StripGuidance([]byte(edited))
		if err != nil {
			t.Fatalf("StripGuidance: %v", err)
		}
		if !strings.Contains(string(stripped), "interim_behavior: \"wait # for it\"\n") {
			t.Errorf("want the quoted value kept and its template comment removed; got:\n%s", stripped)
		}
	})

	t.Run("a single-quoted value with an escaped quote and a hash is untouched", func(t *testing.T) {
		t.Parallel()
		edited := strings.Replace(text, needle, `interim_behavior: 'it''s # fine' # required when blocking: false`, 1)
		stripped, err := template.StripGuidance([]byte(edited))
		if err != nil {
			t.Fatalf("StripGuidance: %v", err)
		}
		if !strings.Contains(string(stripped), "interim_behavior: 'it''s # fine'\n") {
			t.Errorf("want the single-quoted value kept and its template comment removed; got:\n%s", stripped)
		}
	})

	t.Run("a hash line inside a block scalar is content", func(t *testing.T) {
		t.Parallel()
		// The block's second line is, character for character, a comment-only
		// line of the template. Outside a block scalar it would be removed.
		edited := strings.Replace(text, needle,
			"interim_behavior: |\n  wait\n  # proposed_change: \"<structured summary>\"   # REQUIRED when category is contract-change or process-change\n  done", 1)
		stripped, err := template.StripGuidance([]byte(edited))
		if err != nil {
			t.Fatalf("StripGuidance: %v", err)
		}
		before, after := frontmatterOf(t, []byte(edited)), frontmatterOf(t, stripped)
		if !reflect.DeepEqual(decodeYAML(t, before.YAML), decodeYAML(t, after.YAML)) {
			t.Errorf("block scalar content changed:\nbefore %v\nafter  %v", decodeYAML(t, before.YAML), decodeYAML(t, after.YAML))
		}
		if !strings.Contains(string(stripped), "  # proposed_change: \"<structured summary>\"   # REQUIRED when category is contract-change or process-change\n  done") {
			t.Errorf("the block scalar's # line was removed:\n%s", stripped)
		}
	})

	t.Run("the data safety net leaves a multi-line quoted scalar's document unchanged", func(t *testing.T) {
		t.Parallel()
		// The middle line is, character for character, a comment-only line of the
		// template, but inside a double-quoted scalar it is data. The line scanner
		// cannot know that; the decode comparison must.
		edited := strings.Replace(text, needle,
			"interim_behavior: \"one\n# refs:                                      # REQUIRED (with a pinned entry) when category is contract-change or process-change\ntwo\"", 1)
		stripped, err := template.StripGuidance([]byte(edited))
		if err != nil {
			t.Fatalf("StripGuidance: %v, want the input back with a nil error", err)
		}
		if string(stripped) != edited {
			t.Errorf("the document changed although the strip could not prove it kept the data:\n%s", stripped)
		}
	})
}

func TestStripGuidanceLeavesWhatItCannotJudgeUnchanged(t *testing.T) {
	t.Parallel()
	question, _ := draftFor(t, "question", "envelope/v1")
	cases := map[string][]byte{
		"unknown type":             []byte(strings.Replace(string(question), "type: question", "type: bogus", 1)),
		"unsupported generation":   []byte(strings.Replace(string(question), "schema: envelope/v1", "schema: envelope/v9", 1)),
		"type with no v2 template": []byte(strings.Replace(string(question), "schema: envelope/v1", "schema: envelope/v2", 1)),
		"no frontmatter":           []byte("just a body\n# a comment\n"),
		"malformed frontmatter":    []byte("---\nkey: [unclosed\n---\nbody\n"),
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := template.StripGuidance(in)
			if err != nil {
				t.Fatalf("StripGuidance: %v", err)
			}
			if !bytes.Equal(out, in) {
				t.Errorf("input was changed:\nwant %q\ngot  %q", in, out)
			}
		})
	}
}

func TestStripGuidanceKeepsCRLFLineEndings(t *testing.T) {
	t.Parallel()
	draft, _ := draftFor(t, "question", "envelope/v1")
	crlf := []byte(strings.ReplaceAll(string(draft), "\n", "\r\n"))
	out, err := template.StripGuidance(crlf)
	if err != nil {
		t.Fatalf("StripGuidance: %v", err)
	}
	after := frontmatterOf(t, out)
	if left := leftoverComments(after); len(left) != 0 {
		t.Errorf("template comments survived a CRLF strip:\n%q", left)
	}
	if bare := strings.Count(string(out), "\n") - strings.Count(string(out), "\r\n"); bare != 0 {
		t.Errorf("%d bare LF line endings in a CRLF artifact after the strip", bare)
	}
	if !bytes.Equal(frontmatterOf(t, crlf).Body, after.Body) {
		t.Errorf("body changed")
	}
}
