import { gzipSync } from 'node:zlib';

export const demoProjectionFields = Object.freeze({
  homepage: Object.freeze([
    'meta', 'generatedAt', 'self', 'tooling', 'spaces', 'nodes',
    'contractEdges', 'exchangeEdges', 'inbox', 'outbox', 'contracts', 'vocabulary'
  ]),
  changelog: Object.freeze(['meta', 'releaseNotes']),
  'dashboard-example': Object.freeze([
    'meta', 'generatedAt', 'self', 'tooling', 'spaces', 'nodes',
    'contractEdges', 'exchangeEdges', 'inbox', 'outbox', 'artifactDetails',
    'flags', 'unavailable', 'windows', 'vocabulary'
  ])
});

// The full catalogue is 96 entries — 9 KiB gzip, against a 35 KiB HTML budget
// the homepage already spends 25 KiB of. A page that resolves one family does
// not need the other eleven, so a projection may narrow the catalogue to the
// families its own component graph looks up. The `unknown` fallback always
// survives: a narrowed catalogue must still be able to say "not in the
// catalogue" rather than render an empty label.
//
// This list is a DECLARATION, and a declaration drifts. `vocabulary-projection`
// in tests/design-source.test.mjs recomputes the families from the page's
// transitive dc-import graph and fails when they disagree, so a component that
// starts resolving a new family cannot silently fall back to "Unknown value" —
// which is exactly how the homepage map lost every label between 2026-08-14
// and 2026-08-25.
export const demoVocabularyFamilies = Object.freeze({
  homepage: Object.freeze(['dependency-drift'])
});

function narrowVocabulary(vocabulary, families) {
  if (!vocabulary || !Array.isArray(vocabulary.entries)) return vocabulary;
  const keep = new Set(families);
  return { ...vocabulary, entries: vocabulary.entries.filter((entry) => keep.has(entry && entry.family)) };
}

// The release notes travel PACKED everywhere the dashboard reads them: the JSON
// text of the array, gzip-compressed and base64-encoded, decoded once in the
// browser by PackedBlock.dc.html. The Go side packs the same way for the real
// render (internal/html/documents.go); this is the site's producer, because the
// public corpus overwrites the fixture's notes with the three it expands. One
// form, so a value that is already a string is the packed form and passes
// through. The header is the library default, which carries no name or comment
// and, since Node's zlib writes mtime 0, no timestamp either: same notes, same
// bytes, so the generated page does not change between builds.
function packReleaseNotes(notes: unknown): string {
  if (typeof notes === 'string') return notes;
  return gzipSync(Buffer.from(JSON.stringify(notes ?? []), 'utf8'), { level: 9 }).toString('base64');
}

export function projectDemo(demo, projection = 'full') {
  if (projection === 'full') return { ...demo, releaseNotes: packReleaseNotes(demo.releaseNotes) };
  const fields = demoProjectionFields[projection];
  if (!fields) throw new Error(`unknown demo projection "${projection}"`);
  const projected = Object.fromEntries(fields.map((field) => [field, demo[field]]));
  // The changelog route is the exception, and only it: it renders the notes on
  // the first React pass from the plain array, because a packed field decodes
  // asynchronously and the late render shifted the page (CLS 0.73 against the
  // 0.1 budget in tests/public-a11y.spec.mjs). The site has no serve ceiling to
  // pack for, and its transport is already gzip.
  if ('releaseNotes' in projected && projection !== 'changelog') projected.releaseNotes = packReleaseNotes(projected.releaseNotes);
  const families = demoVocabularyFamilies[projection];
  if (families && projected.vocabulary) projected.vocabulary = narrowVocabulary(projected.vocabulary, families);
  return projected;
}
