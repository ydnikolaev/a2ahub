package template

import (
	"bytes"
	"errors"
	"io/fs"
	"reflect"
	"regexp"
	"strings"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
	"gopkg.in/yaml.v3"
)

// StripGuidance removes from an authored artifact's frontmatter every comment
// that came from the template it was drafted from, and nothing else.
//
// The template (the artifact's own `schema` + `type`, the same selection
// rawTemplate makes for Render) is guidance for the drafting agent. Once the
// artifact is submitted that guidance is ballast in every committed copy, so
// submit calls this before it validates anything. Two kinds of line go:
//
//   - a comment-only frontmatter line whose trimmed text equals a comment-only
//     line of the template (indentation is ignored: Render re-marshals through
//     yaml.v3, which re-indents continuation comments);
//   - a trailing ` # ...` comment on a line whose key matches a key the
//     template carries the same comment text on (spacing before the `#` is
//     ignored for the same reason).
//
// A comment the template does not carry is the author's and stays; the body
// and the delimiters are never touched. The edit is on the raw bytes, line by
// line, so the author's own formatting survives. Quoted values and block
// scalars are content, never comments. The function is idempotent, and an
// artifact whose type or generation has no template (or no parseable
// frontmatter) is returned unchanged with a nil error: submit's own
// validation judges those.
//
// Before returning changed bytes it decodes the frontmatter both ways and
// compares them. A difference means the line scanner misread the document (a
// comment-like line inside a multi-line quoted scalar), and the input is
// returned unchanged: the strip is cosmetic, so a misread document never blocks
// a submit and the strip never edits data. The one error it returns is for a
// template the binary itself embeds and cannot read (an unreadable embedded
// file, or one whose frontmatter does not parse): that is a defect of this
// build, not of the author's document, and it is reported rather than hidden.
func StripGuidance(raw []byte) ([]byte, error) {
	const op = "StripGuidance"
	fm, ok := parsedFrontmatter(raw)
	if !ok {
		return raw, nil
	}
	typ, envelopeSchema, ok := templateSelectors(fm.YAML)
	if !ok {
		return raw, nil
	}
	tplRaw, err := rawTemplate(typ, envelopeSchema)
	if err != nil {
		if errors.Is(err, ErrUnknownType) || errors.Is(err, ErrUnsupportedEnvelopeSchema) || errors.Is(err, fs.ErrNotExist) {
			return raw, nil
		}
		return nil, &Error{Op: op, Input: typ, Err: err}
	}
	tplFM, err := artifact.ParseFrontmatter(tplRaw)
	if err != nil {
		return nil, &Error{Op: op, Input: typ, Err: ErrMalformedTemplate}
	}
	guidance := collectGuidance(tplFM.YAML)

	stripped, changed := stripLines(fm.YAML, guidance)
	if !changed {
		return raw, nil
	}
	if !sameDecodedYAML(fm.YAML, stripped) {
		return raw, nil
	}

	// fm.YAML is a sub-slice of raw that starts right after the opening
	// delimiter; splice the new block in so delimiters and body stay byte
	// identical rather than re-serializing them.
	start := bytes.Index(raw, fm.YAML)
	if start < 0 {
		return raw, nil
	}
	out := make([]byte, 0, len(raw))
	out = append(out, raw[:start]...)
	out = append(out, stripped...)
	out = append(out, raw[start+len(fm.YAML):]...)
	return out, nil
}

// parsedFrontmatter reports whether raw has a frontmatter block the strip can
// read. One it cannot read is submit's validation's to judge, so for the strip
// it is "nothing to strip", not an error.
func parsedFrontmatter(raw []byte) (artifact.Frontmatter, bool) {
	fm, err := artifact.ParseFrontmatter(raw)
	return fm, err == nil
}

// templateSelectors reads the two keys that pick a template, `type` and
// `schema`. It is a transient read, not a carrier: the values go straight to
// rawTemplate, which refuses an unknown type itself. ok is false when the
// block does not decode.
func templateSelectors(block []byte) (typ, envelopeSchema string, ok bool) {
	var head map[string]any
	if yaml.Unmarshal(block, &head) != nil {
		return "", "", false
	}
	if s, isString := head["type"].(string); isString {
		typ = s
	}
	if s, isString := head["schema"].(string); isString {
		envelopeSchema = s
	}
	return typ, envelopeSchema, true
}

// guidance is what a template says in comments: the comment-only lines
// (trimmed) and, per key, the trailing comments.
type guidance struct {
	commentLines map[string]struct{}
	trailing     map[string]map[string]struct{}
}

// yamlLine is one frontmatter line as the scanner understands it.
type yamlLine struct {
	text string // the line without its newline (a trailing \r is kept apart)
	cr   bool
	// content is true inside a block scalar: its lines are data, never comments.
	content     bool
	commentOnly bool
	code        string // the line before its trailing comment, right-trimmed
	comment     string // the trailing comment, from its `#`; "" if none
	key         string // the mapping key the line opens, "" if none
}

func collectGuidance(yamlBlock []byte) guidance {
	g := guidance{
		commentLines: map[string]struct{}{},
		trailing:     map[string]map[string]struct{}{},
	}
	for _, l := range scanLines(yamlBlock) {
		switch {
		case l.content:
		case l.commentOnly:
			g.commentLines[l.comment] = struct{}{}
		case l.comment != "" && l.key != "":
			set := g.trailing[l.key]
			if set == nil {
				set = map[string]struct{}{}
				g.trailing[l.key] = set
			}
			set[l.comment] = struct{}{}
		}
	}
	return g
}

// stripLines applies g to yamlBlock and reports whether anything was removed.
func stripLines(yamlBlock []byte, g guidance) ([]byte, bool) {
	var out strings.Builder
	changed := false
	lines := scanLines(yamlBlock)
	for i, l := range lines {
		eol := "\n"
		if i == len(lines)-1 {
			eol = "" // the split's last element is whatever follows the final newline
		}
		cr := ""
		if l.cr {
			cr = "\r"
		}
		switch {
		case l.content:
			out.WriteString(l.text + cr + eol)
		case l.commentOnly:
			if _, ok := g.commentLines[l.comment]; ok {
				changed = true
				continue
			}
			out.WriteString(l.text + cr + eol)
		case l.comment != "" && l.key != "":
			if _, ok := g.trailing[l.key][l.comment]; ok {
				changed = true
				out.WriteString(l.code + cr + eol)
				continue
			}
			out.WriteString(l.text + cr + eol)
		default:
			out.WriteString(l.text + cr + eol)
		}
	}
	return []byte(out.String()), changed
}

// keyAt is a mapping key and the column it sits at.
type keyAt struct {
	indent int
	key    string
}

var blockScalarHeader = regexp.MustCompile(`^[|>][0-9+-]*$`)

// scanLines splits a frontmatter block into lines and classifies each one.
// It tracks block scalars (`key: |`, `>-`, ...) so their lines are content.
func scanLines(yamlBlock []byte) []yamlLine {
	rawLines := strings.Split(string(yamlBlock), "\n")
	out := make([]yamlLine, 0, len(rawLines))
	blockParentIndent := -1 // >= 0 while inside a block scalar
	var owners []keyAt      // the keys that enclose the current line, outermost first
	for _, rl := range rawLines {
		l := yamlLine{text: rl}
		if strings.HasSuffix(l.text, "\r") {
			l.cr = true
			l.text = strings.TrimSuffix(l.text, "\r")
		}
		trimmed := strings.TrimLeft(l.text, " \t")
		indent := len(l.text) - len(trimmed)

		if blockParentIndent >= 0 {
			if trimmed == "" || indent > blockParentIndent {
				l.content = true
				out = append(out, l)
				continue
			}
			blockParentIndent = -1
		}

		if strings.HasPrefix(trimmed, "#") {
			l.commentOnly = true
			l.comment = strings.TrimRight(trimmed, " \t")
			out = append(out, l)
			continue
		}

		code, comment := splitTrailingComment(l.text)
		l.code, l.comment = code, comment
		l.key = mappingKey(code)
		switch trimmedCode := strings.TrimLeft(code, " \t"); {
		case l.key != "":
			for len(owners) > 0 && owners[len(owners)-1].indent >= indent {
				owners = owners[:len(owners)-1]
			}
			owners = append(owners, keyAt{indent: indent, key: l.key})
		case strings.HasPrefix(trimmedCode, "- ") || trimmedCode == "-":
			// A list item belongs to the key that opens its list. Render
			// re-indents list items, so the owner is found by nesting, not by
			// column: the nearest enclosing key that is not deeper.
			for k := len(owners) - 1; k >= 0; k-- {
				if owners[k].indent <= indent {
					l.key = owners[k].key + "[]"
					break
				}
			}
		}
		if mappingKey(code) != "" {
			if value := valueAfterKey(code); blockScalarHeader.MatchString(value) {
				blockParentIndent = indent
			}
		}
		out = append(out, l)
	}
	return out
}

// splitTrailingComment finds the YAML comment on a line: a `#` that starts
// the line or follows whitespace, outside any quoted scalar. A quote only
// opens a scalar where YAML allows one (after `:`, `-`, `?`, `,`, `[`, `{` or
// at the start), so an apostrophe inside a plain scalar does not hide a
// comment. code is returned right-trimmed; comment is trimmed and starts at
// its `#`.
func splitTrailingComment(s string) (code, comment string) {
	inDouble, inSingle := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inDouble:
			switch c {
			case '\\':
				i++
			case '"':
				inDouble = false
			}
		case inSingle:
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
				} else {
					inSingle = false
				}
			}
		case c == '"' && opensQuotedScalar(s, i):
			inDouble = true
		case c == '\'' && opensQuotedScalar(s, i):
			inSingle = true
		case c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t'):
			return strings.TrimRight(s[:i], " \t"), strings.TrimRight(s[i:], " \t")
		}
	}
	return strings.TrimRight(s, " \t"), ""
}

func opensQuotedScalar(s string, i int) bool {
	j := i - 1
	for j >= 0 && (s[j] == ' ' || s[j] == '\t') {
		j--
	}
	if j < 0 {
		return true
	}
	return strings.IndexByte(":-?,[{", s[j]) >= 0
}

// mappingKey returns the plain key a `key: value` line opens (also behind
// `- ` list markers), or "" when the line is not of that shape.
func mappingKey(code string) string {
	s := strings.TrimLeft(code, " \t")
	for strings.HasPrefix(s, "- ") {
		s = strings.TrimLeft(s[2:], " \t")
	}
	idx := strings.IndexByte(s, ':')
	if idx <= 0 || (idx+1 < len(s) && s[idx+1] != ' ' && s[idx+1] != '\t') {
		return ""
	}
	key := s[:idx]
	if strings.ContainsAny(key, " \t\"'[]{},#") {
		return ""
	}
	return key
}

func valueAfterKey(code string) string {
	s := strings.TrimLeft(code, " \t")
	for strings.HasPrefix(s, "- ") {
		s = strings.TrimLeft(s[2:], " \t")
	}
	idx := strings.IndexByte(s, ':')
	if idx < 0 {
		return ""
	}
	return strings.TrimSpace(s[idx+1:])
}

func sameDecodedYAML(before, after []byte) bool {
	var a, b any
	if yaml.Unmarshal(before, &a) != nil || yaml.Unmarshal(after, &b) != nil {
		return false
	}
	return reflect.DeepEqual(a, b)
}
