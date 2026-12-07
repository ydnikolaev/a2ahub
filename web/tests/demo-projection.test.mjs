import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { gunzipSync } from 'node:zlib';
import test from 'node:test';

import { projectDemo } from '../src/lib/demo-projection.ts';

const demo = JSON.parse(readFileSync(new URL('../src/generated/demo.json', import.meta.url), 'utf8'));

test('public routes receive only the carried demo fields they render', () => {
  const changelog = projectDemo(demo, 'changelog');
  assert.deepEqual(Object.keys(changelog), ['meta', 'releaseNotes']);
  assert.strictEqual(changelog.meta, demo.meta);
  // The changelog route renders the plain array on its first pass (no layout
  // shift); every dashboard projection carries the packed form.
  assert.strictEqual(changelog.releaseNotes, demo.releaseNotes);

  const dashboardExample = projectDemo(demo, 'dashboard-example');
  assert.deepEqual(Object.keys(dashboardExample), [
    'meta', 'generatedAt', 'self', 'tooling', 'spaces', 'nodes',
    'contractEdges', 'exchangeEdges', 'inbox', 'outbox', 'artifactDetails',
    'flags', 'unavailable', 'windows', 'vocabulary'
  ]);
  for (const key of Object.keys(dashboardExample)) assert.strictEqual(dashboardExample[key], demo[key], key);

  // The full projection is the demo with its release notes packed, and carries
  // the document block and its window for the dashboard's offline reading.
  const full = projectDemo(demo, 'full');
  assert.deepEqual(Object.keys(full), Object.keys(demo));
  // One packed form for the dashboard: gzip+base64 of the plain array.
  assert.equal(typeof full.releaseNotes, 'string');
  assert.deepEqual(JSON.parse(gunzipSync(Buffer.from(full.releaseNotes, 'base64')).toString('utf8')), demo.releaseNotes);
  assert.equal(projectDemo(demo, 'full').releaseNotes, full.releaseNotes, 'packing is deterministic');
  assert.equal(projectDemo({ ...demo, releaseNotes: full.releaseNotes }, 'full').releaseNotes, full.releaseNotes, 'an already packed field passes through');
  for (const key of Object.keys(demo).filter((field) => field !== 'releaseNotes')) assert.strictEqual(full[key], demo[key], key);
  assert.equal(typeof full.documents, 'string');
  assert.ok(full.windows.documents, 'the full projection carries windows.documents');
});

test('unknown demo projections fail the build instead of shipping an accidental full fixture', () => {
  assert.throws(() => projectDemo(demo, 'typo'), /unknown demo projection "typo"/);
});
