import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import test from 'node:test';

// The audit runs as a script, so its choice of browser is read off the script
// itself. Every case ends in the refusal, before a server or a browser starts:
// Playwright's browser directory points nowhere, whatever the host has.
const nowhere = '/nonexistent/playwright-browsers';

function refusal(chrome) {
  const env = { ...process.env, PLAYWRIGHT_BROWSERS_PATH: nowhere };
  delete env.CHROME;
  if (chrome !== undefined) env.CHROME = chrome;
  const run = spawnSync(process.execPath, ['scripts/audit-lighthouse.mjs'], {
    cwd: new URL('..', import.meta.url),
    env,
    encoding: 'utf8',
    timeout: 60_000,
  });
  assert.equal(run.status, 1, run.stderr);
  assert.equal(run.stdout, '');
  const line = run.stderr.trimEnd();
  assert.match(line, /^UNMEASURED .*devkit browser run --timeout 1800 -- npm --prefix web run check:quality:host/);
  assert.doesNotMatch(line, /playwright install|\n/);
  return line;
}

test('CHROME wins over the pinned Chromium, and a missing one is never replaced', () => {
  const line = refusal('/gone/shell');
  assert.ok(line.includes('no browser at /gone/shell (from CHROME)'), line);
  assert.ok(!line.includes(nowhere), line);
});

test('with CHROME unset or empty the pinned Chromium is chosen', () => {
  for (const chrome of [undefined, '']) {
    const line = refusal(chrome);
    assert.ok(line.includes(`no browser at ${nowhere}/`), line);
    assert.ok(line.includes("(from Playwright's pinned Chromium)"), line);
  }
});
