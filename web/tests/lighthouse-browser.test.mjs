import assert from 'node:assert/strict';
import test from 'node:test';
import { pickBrowser } from '../scripts/lighthouse-browser.mjs';

const pinned = '/pinned/chromium';
const only = (...present) => (path) => present.includes(path);

test('CHROME wins over the pinned Chromium', () => {
  const browser = pickBrowser({ env: { CHROME: '/host/shell' }, fallback: pinned, exists: only('/host/shell', pinned) });
  assert.deepEqual(browser, { path: '/host/shell', source: 'CHROME' });
});

test('with CHROME unset or empty the pinned Chromium is used', () => {
  for (const env of [{}, { CHROME: '' }]) {
    const browser = pickBrowser({ env, fallback: pinned, exists: only(pinned) });
    assert.deepEqual(browser, { path: pinned, source: "Playwright's pinned Chromium" });
  }
});

test('a missing browser is one UNMEASURED line naming the path and the way out', () => {
  // A CHROME that points nowhere is refused, never replaced by the pinned one.
  for (const [env, present, missing] of [
    [{ CHROME: '/gone/shell' }, only(pinned), '/gone/shell'],
    [{}, only(), pinned],
  ]) {
    assert.throws(() => pickBrowser({ env, fallback: pinned, exists: present }), ({ message }) => {
      assert.match(message, /^UNMEASURED /);
      assert.ok(message.includes(missing), message);
      assert.match(message, /devkit browser run --timeout 1800 -- npm --prefix web run check:quality:host/);
      assert.doesNotMatch(message, /playwright install|\n/);
      return true;
    });
  }
});
