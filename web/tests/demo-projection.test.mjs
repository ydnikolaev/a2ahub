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
  // One packed form: gzip+base64 of the plain array, never the array itself.
  assert.equal(typeof changelog.releaseNotes, 'string');
  assert.deepEqual(JSON.parse(gunzipSync(Buffer.from(changelog.releaseNotes, 'base64')).toString('utf8')), demo.releaseNotes);
  assert.equal(projectDemo(demo, 'changelog').releaseNotes, changelog.releaseNotes, 'packing is deterministic');
  assert.equal(projectDemo({ ...demo, releaseNotes: changelog.releaseNotes }, 'changelog').releaseNotes, changelog.releaseNotes, 'an already packed field passes through');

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
  assert.equal(full.releaseNotes, changelog.releaseNotes);
  for (const key of Object.keys(demo).filter((field) => field !== 'releaseNotes')) assert.strictEqual(full[key], demo[key], key);
  assert.equal(typeof full.documents, 'string');
  assert.ok(full.windows.documents, 'the full projection carries windows.documents');
});

test('unknown demo projections fail the build instead of shipping an accidental full fixture', () => {
  assert.throws(() => projectDemo(demo, 'typo'), /unknown demo projection "typo"/);
});
