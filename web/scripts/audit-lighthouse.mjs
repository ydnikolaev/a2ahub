import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { createServer } from 'node:net';
import process from 'node:process';
import lighthouse from 'lighthouse';
import * as chromeLauncher from 'chrome-launcher';
import { chromium } from '@playwright/test';

// CHROME wins: `devkit browser run` sets it to the host's pinned headless shell.
// Without it, Playwright's pinned Chromium, as in CI. Chosen and checked before
// the port and the preview server: a refusal leaves nothing running, where
// chrome-launcher would die with a bare `spawn … ENOENT`.
const browserPath = process.env.CHROME || chromium.executablePath();
const browserSource = process.env.CHROME ? 'CHROME' : "Playwright's pinned Chromium";
if (!existsSync(browserPath)) {
  console.error(
    `UNMEASURED — no browser at ${browserPath} (from ${browserSource}), so nothing was audited; run `
    + '`devkit browser run --timeout 1800 -- npm --prefix web run check:quality:host`.',
  );
  process.exit(1);
}
console.log(`browser: ${browserPath} (${browserSource})`);

const host = '127.0.0.1';
const port = await new Promise((resolve, reject) => {
  const reservation = createServer();
  reservation.once('error', reject);
  reservation.listen(0, host, () => {
    const address = reservation.address();
    reservation.close((error) => {
      if (error) reject(error);
      else resolve(address.port);
    });
  });
});
const origin = `http://${host}:${port}`;
const routes = process.env.A2A_LIGHTHOUSE_ROUTES?.split(',').filter(Boolean)
  ?? [
    '/',
    '/features.html',
    '/docs.html',
    '/docs/overview.html',
    '/install.html',
    '/security.html',
    '/reliability.html',
    '/changelog.html',
    '/roadmap.html',
  ];
const runsPerRoute = Number.parseInt(process.env.A2A_LIGHTHOUSE_RUNS ?? '3', 10);
const thresholds = {
  performance: 0.80,
  accessibility: 0.95,
  'best-practices': 0.90,
  seo: 0.95,
};
const median = (values) => values.slice().sort((left, right) => left - right)[Math.floor(values.length / 2)];

// --ignore-lock: see playwright.config.mjs. Without it, Astro 7.4 detaches the
// server under a coding agent, and killing `server` below leaves it running.
// The binary, not `npm run preview`: SIGTERM to npm did not reach astro in the
// parity container, and the open pipes then kept this script alive for an hour.
const server = spawn(new URL('../node_modules/.bin/astro', import.meta.url).pathname, ['preview', '--host', host, '--port', String(port), '--ignore-lock'], {
  cwd: new URL('..', import.meta.url),
  stdio: ['ignore', 'pipe', 'pipe'],
});

let serverOutput = '';
server.stdout.on('data', (chunk) => { serverOutput += chunk; });
server.stderr.on('data', (chunk) => { serverOutput += chunk; });

async function waitForServer() {
  for (let attempt = 0; attempt < 80; attempt += 1) {
    if (server.exitCode !== null) throw new Error(`Astro preview exited before it became ready:\n${serverOutput}`);
    try {
      const response = await fetch(origin);
      if (response.ok) return;
    } catch {}
    await new Promise((resolve) => setTimeout(resolve, 250));
  }
  throw new Error(`Astro preview did not start:\n${serverOutput}`);
}

let chrome;
let failed = false;
try {
  await waitForServer();
  for (const route of routes) {
    const samples = Object.fromEntries(Object.keys(thresholds).map((category) => [category, []]));
    const clsSamples = [];
    for (let run = 0; run < runsPerRoute; run += 1) {
      chrome = await chromeLauncher.launch({
        // CHROME when set (`devkit browser run`), else Playwright's pinned
        // Chromium, as in web/playwright.config.mjs. Never the system Chrome: it
        // leaves a code-sign clone in $TMPDIR on every launch.
        chromePath: browserPath,
        chromeFlags: ['--headless=new', '--no-sandbox', '--disable-gpu'],
      });
      let result;
      try {
        result = await lighthouse(`${origin}${route}`, {
          port: chrome.port,
          output: 'json',
          logLevel: 'error',
          onlyCategories: Object.keys(thresholds),
        });
      } finally {
        await chrome.kill();
        chrome = undefined;
      }
      if (!result?.lhr) throw new Error(`Lighthouse returned no report for ${route} run ${run + 1}`);

      // A REPORT IS NOT A MEASUREMENT. When Lighthouse cannot load the page it
      // still returns an lhr — with every category scored 0 and every metric
      // n/a — and comparing those zeros against the thresholds below announces
      // "performance 0 (min 80)" about a page nobody looked at.
      //
      // Found 2026-08-21, the first time `npm run check:quality` ran as a
      // member of the composed ship gate: every route reported 0/0/0/0 in the
      // container and the gate read it as a quality verdict. The discriminator
      // Lighthouse itself provides is runtimeError; the all-zero shape is the
      // belt for a version that stops setting it.
      const runtimeError = result.lhr.runtimeError;
      const everyScoreZero = Object.keys(thresholds)
        .every((category) => (result.lhr.categories[category]?.score ?? 0) === 0);
      if (runtimeError?.code && runtimeError.code !== 'NO_ERROR') {
        throw new Error(
          `UNMEASURED — Lighthouse could not load ${origin}${route} (run ${run + 1}): ` +
          `${runtimeError.code}: ${runtimeError.message}. ` +
          `This is a fact about the runner, not about the page: no threshold below was evaluated.`,
        );
      }
      if (everyScoreZero) {
        throw new Error(
          `UNMEASURED — Lighthouse scored ${origin}${route} (run ${run + 1}) at 0 in EVERY category, ` +
          `which is what an unloaded page looks like, not what a bad page looks like. ` +
          `Refusing to report it as a quality verdict.`,
        );
      }
      const performanceScore = result.lhr.categories.performance?.score ?? 0;
      if (performanceScore < thresholds.performance) {
        const metrics = ['first-contentful-paint', 'largest-contentful-paint', 'total-blocking-time', 'cumulative-layout-shift', 'speed-index']
          .map((id) => `${id}=${result.lhr.audits[id]?.displayValue ?? 'n/a'}`)
          .join(', ');
        console.warn(`${route} run ${run + 1} performance ${Math.round(performanceScore * 100)}: ${metrics}`);
        const layoutAuditIds = Object.keys(result.lhr.audits).filter((id) => id.includes('layout'));
        console.warn(`layout audits: ${layoutAuditIds.join(', ')}`);
        for (const id of layoutAuditIds) {
          const audit = result.lhr.audits[id];
          if (audit?.details) console.warn(`${id}: ${JSON.stringify(audit.details).slice(0, 3000)}`);
        }
      }
      for (const category of Object.keys(thresholds)) samples[category].push(result.lhr.categories[category]?.score ?? 0);
      clsSamples.push(result.lhr.audits['cumulative-layout-shift']?.numericValue ?? Number.POSITIVE_INFINITY);
    }
    const summary = Object.fromEntries(Object.entries(thresholds).map(([category, minimum]) => {
      const score = median(samples[category]);
      if (score < minimum) failed = true;
      const observed = samples[category].map((sample) => Math.round(sample * 100)).join('/');
      return [category, `${Math.round(score * 100)} median [${observed}] (min ${Math.round(minimum * 100)})`];
    }));
    const cls = median(clsSamples);
    if (cls > 0.1) failed = true;
    const clsObserved = clsSamples.map((sample) => Number.isFinite(sample) ? sample.toFixed(3) : 'missing').join('/');
    console.log(`${route}: ${Object.entries(summary).map(([name, score]) => `${name} ${score}`).join(' · ')} · CLS ${cls.toFixed(3)} median [${clsObserved}] (max 0.100)`);
  }
} finally {
  if (chrome) await chrome.kill();
  server.kill('SIGTERM');
}

if (failed) process.exit(1);
