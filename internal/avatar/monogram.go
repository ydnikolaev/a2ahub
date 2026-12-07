package avatar

import (
	"sort"
	"strings"
	"unicode"
)

// unknownMonogram is what a system id with no letter or digit renders as.
const unknownMonogram = "?"

// Monograms derives the two-character fallback avatar label of every system id
// in systems, keyed by the id. The label comes from the SYSTEM id and from
// nothing else: the owner string a participant carries (`local:<system>`) is
// the same for every local system on a machine, which is how every local actor
// once read "LO" (federation-2026-12 P3, AC5).
//
// An id with two or more words (split on anything that is not a letter or
// digit) reads as the first letters of its first two words; any other id reads
// as its first two characters. Codes are made distinct across the set: ids are
// visited in sorted order, so the result does not depend on the caller's order,
// and an id whose preferred code is taken tries its first character with each
// later character, then every other character pair. When the id has too few
// characters to find a free pair it keeps its preferred code rather than
// invent letters it does not contain.
func Monograms(systems []string) map[string]string {
	ids := make([]string, 0, len(systems))
	seen := make(map[string]bool, len(systems))
	for _, id := range systems {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)

	out := make(map[string]string, len(ids))
	used := make(map[string]bool, len(ids))
	for _, id := range ids {
		code := distinctMonogram(id, used)
		used[code] = true
		out[id] = code
	}
	return out
}

func distinctMonogram(id string, used map[string]bool) string {
	chars := monogramRunes(id)
	if len(chars) == 0 {
		return unknownMonogram
	}
	preferred := preferredMonogram(id, chars)
	if !used[preferred] {
		return preferred
	}
	for i := 1; i < len(chars); i++ {
		if code := string([]rune{chars[0], chars[i]}); !used[code] {
			return code
		}
	}
	for i := 1; i < len(chars); i++ {
		for j := i + 1; j < len(chars); j++ {
			if code := string([]rune{chars[i], chars[j]}); !used[code] {
				return code
			}
		}
	}
	return preferred
}

func preferredMonogram(id string, chars []rune) string {
	words := strings.FieldsFunc(id, func(r rune) bool { return !isMonogramRune(r) })
	if len(words) >= 2 {
		return string([]rune{upperFirst(words[0]), upperFirst(words[1])})
	}
	if len(chars) == 1 {
		return string(chars)
	}
	return string(chars[:2])
}

func upperFirst(word string) rune {
	for _, r := range word {
		return unicode.ToUpper(r)
	}
	return []rune(unknownMonogram)[0]
}

func monogramRunes(id string) []rune {
	var out []rune
	for _, r := range id {
		if isMonogramRune(r) {
			out = append(out, unicode.ToUpper(r))
		}
	}
	return out
}

func isMonogramRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
