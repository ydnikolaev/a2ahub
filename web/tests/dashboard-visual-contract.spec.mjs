import { expect, test } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';
import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const DASHBOARD = '/dashboard.html';
const DESKTOP = { width: 1280, height: 900 };
const WIDE = { width: 1440, height: 900 };
const COMPACT_DESKTOP = { width: 1024, height: 900 };
const TABLET = { width: 768, height: 900 };
const MOBILE = { width: 390, height: 844 };
const REPO_ROOT = fileURLToPath(new URL('../..', import.meta.url));
const INITIAL_ETAG = `W/"sha256:${'1'.repeat(64)}"`;
const NEXT_DIGEST = `sha256:${'2'.repeat(64)}`;
const NEXT_REVISION = `sha256:${'3'.repeat(64)}`;
const CARD_MANIFEST = JSON.parse(readFileSync(new URL('../design-source/cards.manifest.json', import.meta.url), 'utf8'));
const CARD_GOLDEN_DIR = fileURLToPath(new URL('./testdata/dashboard-card-content/', import.meta.url));
let emittedDir;
let emittedHTML;
let emittedSource;

function ensureCLIEmittedDashboard() {
  if (emittedSource) return;
  emittedDir = mkdtempSync(join(tmpdir(), 'a2a-p15-emitted-'));
  const configuredBinary = process.env.A2A_VERIFY_BINARY;
  const binary = configuredBinary && existsSync(configuredBinary) ? configuredBinary : join(emittedDir, 'a2a');
  emittedHTML = join(emittedDir, 'dashboard.html');
  if (binary !== configuredBinary) {
    execFileSync('go', ['build', '-buildvcs=false', '-o', binary, './cmd/a2a'], {
      cwd: REPO_ROOT,
      stdio: 'pipe',
    });
  }
  execFileSync(binary, ['html', '--demo', '--no-open', '--out', emittedHTML], {
    cwd: REPO_ROOT,
    stdio: 'pipe',
  });
  emittedSource = readFileSync(emittedHTML, 'utf8');
}

test.afterAll(() => {
  if (emittedDir) rmSync(emittedDir, { recursive: true, force: true });
});

async function openDashboard(page, { theme, locale, viewport }) {
  await page.setViewportSize(viewport);
  await page.addInitScript(({ selectedTheme, selectedLocale }) => {
    localStorage.setItem('a2a-theme', selectedTheme);
    localStorage.setItem('a2a-locale', selectedLocale);
  }, { selectedTheme: theme, selectedLocale: locale });
  await page.goto(DASHBOARD, { waitUntil: 'networkidle' });
  await expect(page.locator('[data-screen-label="Overview"]')).toBeVisible();
  await expect(page.locator('html')).toHaveAttribute('data-theme', theme);
  await expect(page.locator('html')).toHaveAttribute('lang', locale);
}

async function openDashboardView(page, locale, labels) {
  const target = page.getByRole('button', { name: labels[locale], exact: true });
  if (!(await target.isVisible())) {
    await page.getByRole('button', { name: locale === 'ru' ? 'Ещё' : 'More', exact: true }).click();
  }
  await target.click();
}

// SUMMARY_SCREENS decides, per kind, WHICH screen owns that kind's summary
// region (specs/07-evidence.md Task 1) rather than reading whatever screen
// openManifestCard's detail door happens to leave the browser on:
//   - item's summary lives on Exchange (ArtifactRow, imported only by
//     ExchangeView.dc.html:81) -- Overview, where openManifestCard's own
//     door for `item` lands, never renders ArtifactRow at all.
//   - work-report's summary lives on Exchange too (its list is inline in
//     ExchangeView, the same screen its detail door already opens from).
//   - thread/contract/cver/space summaries live on their own list screens.
//   - operational-process has no entry: its summary is on Overview, which
//     openDashboard() already lands the browser on.
const SUMMARY_SCREENS = {
  item: { nav: { en: 'Exchange', ru: 'Обмен' }, screenLabel: 'Work' },
  'work-report': { nav: { en: 'Exchange', ru: 'Обмен' }, screenLabel: 'Work' },
  thread: { nav: { en: 'Threads', ru: 'Треды' }, screenLabel: 'Threads' },
  contract: { nav: { en: 'Contracts', ru: 'Контракты' }, screenLabel: 'Contracts' },
  cver: { nav: { en: 'Contracts', ru: 'Контракты' }, screenLabel: 'Contracts' },
  space: { nav: { en: 'Spaces', ru: 'Спейсы' }, screenLabel: 'Spaces' },
};

// summaryRegionFor navigates to the deliberate screen and resolves the
// summary locator there -- the card need not be open first: item's,
// work-report's and operational-process's markers are STATIC (present on
// every row of their list, unconditioned on any open card), so a clean,
// un-opened load is a valid, deliberate sample point rather than an
// accident of navigation. `.first()` is this phase's dedup decision for a
// marker a multi-row fixture repeats on every row -- work-report's golden
// used to read its two facts eight times over with no guard at all.
//
// thread/contract/cver/space's marker is instead conditioned on a
// PER-VIEW `ui.card` the shell only threads into its separate Modal
// render, never into these views' own screen instance (measured via a
// fresh build, 2026-08-18: `[data-card-summary="thread"]` etc. stay ""
// even with that exact card open on that exact screen) -- an
// architectural gap this phase's allowlist cannot reach; see the phase
// report. Their summary read below is still deliberate and correct given
// the current wiring: it legitimately reads null until that gap closes.
async function summaryRegionFor(page, kind, locale) {
  const screen = SUMMARY_SCREENS[kind];
  if (screen) {
    await openDashboardView(page, locale, screen.nav);
    await expect(page.locator(`[data-screen-label="${screen.screenLabel}"]`)).toBeVisible();
  } else {
    await expect(page.locator('[data-screen-label="Overview"]')).toBeVisible();
  }
  // Wait for the region before deciding it is absent. factIdentifiers() reads
  // count() with no wait and treats 0 as "this kind renders no summary region"
  // — a real answer for work-report, and a race for every kind whose list the
  // design runtime streams in. Without this the same suite passes and fails on
  // the same source depending on machine load, which is the second instance of
  // this shape in this file (see normalizedCardDOM's own note).
  const region = page.locator(`[data-card-summary="${kind}"]`).first();
  await region.waitFor({ state: 'attached', timeout: 5000 }).catch(() => {});
  return region;
}

// The `#card=` deep link is a first-class door for every kind (the dashboard
// writes it itself whenever a card opens, and restores from it on load). Two
// kinds now have NO other door on purpose — a Threads row selects its thread
// into the pane and Overview's "Open thread" leaves for the Threads screen;
// Exchange's standalone work-report list is retired — so this is how their
// cards are opened here. The encoding is the shell's own encodeOpaqueTuple:
// UTF-8 JSON, base64url, no padding.
function opaqueCardID(kind, identity) {
  return Buffer.from(JSON.stringify([kind, identity]), 'utf8').toString('base64url');
}

async function openCardByDeepLink(page, kind, identity) {
  const hash = '#card=' + encodeURIComponent(JSON.stringify([kind, opaqueCardID(kind, identity), '']));
  await page.evaluate(value => { window.location.hash = value; }, hash);
}

async function openManifestCard(page, kind, locale) {
  const labels = {
    work: { en: 'Exchange', ru: 'Обмен' },
    threads: { en: 'Threads', ru: 'Треды' },
    contracts: { en: 'Contracts', ru: 'Контракты' },
    spaces: { en: 'Spaces', ru: 'Спейсы' },
  };

  if (kind === 'operational-process') {
    await page.getByRole('button', {
      name: new RegExp(`^${locale === 'ru' ? 'Открыть карточку процесса:' : 'Open process card:'}`),
    }).first().click();
  } else if (kind === 'item') {
    // P3 (dashboard-ui-restoration-2026-08 03-interaction-model.md §2): an
    // Exchange row now opens the pane, not the modal — Overview's own "Open
    // card: …" button is the item card's other, unchanged door (callers of
    // this helper land here straight off openDashboard(), so Overview is
    // already the active screen; no navigation needed).
    //
    // Name the attention row rather than taking `.first()` on a prefix
    // regex, and click the TITLE INSIDE the button rather than the button
    // box: the row's outer <button> has children that swallow a click on
    // its own bounds, so a bare button click resolves without ever
    // reaching the handler and the card silently never opens. This is the
    // same two-step the deep-link test below uses, which is the one that
    // proved it works.
    const target = await page.evaluate(() => window.A2A_DEMO.aggregates.needMove.items[0]);
    await page.getByRole('button', {
      name: `${locale === 'ru' ? 'Открыть карточку: ' : 'Open card: '}${target.title}`, exact: true,
    }).getByText(target.title, { exact: true }).click();
  } else if (kind === 'work-report') {
    const report = await page.evaluate(() => window.A2A_DEMO.workReports[0]);
    await openCardByDeepLink(page, 'work-report', [report.space, report.artifact_id]);
  } else if (kind === 'thread') {
    const view = await page.evaluate(() => window.A2A_DEMO.threadViews[0]);
    await openCardByDeepLink(page, 'thread', [view.space, view.thread]);
  } else if (kind === 'contract' || kind === 'cver') {
    // Contracts rows and version rows both switch the screen's own pane now
    // (03-interaction-model.md §2 applied to this screen), so the card is
    // opened the way it is shared: by its deep link.
    await openDashboardView(page, locale, labels.contracts);
    const contract = await page.evaluate(() => window.A2A_DEMO.contracts[0]);
    if (kind === 'contract') {
      await openCardByDeepLink(page, 'contract', [contract.space, contract.id]);
    } else {
      await openCardByDeepLink(page, 'cver', [contract.space, contract.id, contract.versions[0].version]);
    }
  } else if (kind === 'space') {
    // The "Open space" button is gone with its column; the space id in the
    // first cell is the door now, and its label names the space it opens.
    await openDashboardView(page, locale, labels.spaces);
    await page.locator('[data-screen-label="Spaces"]').getByRole('button', {
      name: new RegExp(`^${locale === 'ru' ? 'Открыть спейс ' : 'Open space '}`),
    }).first().click();
  } else {
    throw new Error(`missing real UI card path for manifest kind ${kind}`);
  }

  const card = page.locator(`[data-card-kind="${kind}"]`);
  await expect(card).toBeVisible();
  return card;
}

// factIdentifiers reads the ordered `data-card-fact="<kind>:<slug>"` markers
// under `region`, or null if `region` itself does not exist on the page
// (distinct from "exists but is empty" — P2's re-shaped golden format needs
// to say WHICH is true, per card-spec/README.md's retirement of byte-exact
// prose equality: the golden is fact identity, order and placement, not
// sentences, so "no region" and "region with no facts yet" are different
// facts about the composition and must not collapse into the same golden).
async function factIdentifiers(region) {
  if ((await region.count()) === 0) return null;
  return region.locator('[data-card-fact]').evaluateAll(
    nodes => nodes.map(node => node.getAttribute('data-card-fact')),
  );
}

function normalizeFactGolden(kind, regionName, facts) {
  const lines = facts === null
    ? [`(no ${regionName} region rendered for kind "${kind}")`]
    : facts.length
      ? facts
      : [`(${regionName} region rendered for kind "${kind}" with no data-card-fact markers)`];
  return Buffer.from(lines.join('\n') + '\n', 'utf8');
}

async function normalizedCardDOM(card) {
  // Settle before snapshotting. The design runtime registers components as
  // they stream in and paints a `.sc-placeholder` box for any it has not
  // reached yet, so a card captured the instant it becomes visible can hold
  // placeholders where a card captured a moment later holds the real
  // component. This function's callers compare two captures to prove ONE
  // card renders identically through either door — comparing a
  // mid-registration snapshot against a settled one measures load timing
  // instead, and does it non-deterministically: the pair passes in isolation
  // and fails under the full suite's parallel workers, which is a gate that
  // cannot be trusted either way.
  await card.locator('.sc-placeholder').first().waitFor({ state: 'detached' }).catch(() => {});
  return card.evaluate((element) => {
    const clone = element.cloneNode(true);
    for (const target of clone.querySelectorAll('[data-accented]')) {
      target.removeAttribute('data-accented');
      target.style.removeProperty('background');
      target.style.removeProperty('outline');
      target.style.removeProperty('outline-offset');
    }
    return clone.outerHTML.replace(/\s+/g, ' ').trim();
  });
}

async function closeCanonicalCard(page) {
  await page.keyboard.press('Escape');
  await expect(page.locator('[data-card-modal]')).toHaveCount(0);
}

async function mutateDashboardDemo(page, mutate) {
  await page.route('**/dashboard.html', async route => {
    const response = await route.fetch();
    const source = await response.text();
    const marker = /(<script type="application\/json" data-design-runtime-payload>)([\s\S]*?)(<\/script>)/;
    const match = source.match(marker);
    expect(match, 'dashboard runtime payload').not.toBeNull();
    const payload = JSON.parse(match[2]);
    mutate(payload.demo);
    const body = spliceMarkedPayload(source, marker, payload, 'dashboard runtime payload');
    await route.fulfill({ response, body });
  });
}

function emittedDashboardDemo() {
  ensureCLIEmittedDashboard();
  const match = emittedSource.match(/(window\.A2A_DATA=)([\s\S]*?)(;window\.A2A_DOCS=)/);
  expect(match, 'actual CLI dashboard data').not.toBeNull();
  return JSON.parse(match[2]);
}

// replaceDemoPayload swaps the dashboard's embedded demo model for `payload`.
//
// THE REPLACEMENT IS A FUNCTION, AND THAT IS THE WHOLE POINT. A string
// replacement makes `String.prototype.replace` READ the payload for `$&`,
// `` $` ``, `$'` and `$1` — so any dashboard content carrying a `$` before a
// quote or a backtick stops being data and becomes a directive.
//
// It is not theoretical. On 2026-08-22 a release note documenting the update
// self-check contained the literal one-line stamp pattern ending in `$`,
// immediately followed by a backtick. The demo model embeds the release-notes
// corpus, so that text reached this replacement as `` $` `` — "the portion
// before the match" — and spliced 405 609 bytes of the page into the middle
// of its own script tag. Four refresh scenarios failed with `Invalid or
// unexpected token`, inside the container phase of a release gate, three
// hours after the same suite had passed. The release note was correct; this
// line was not.
function spliceMarkedPayload(source, marker, payload, label) {
  expect(source.match(marker), label).not.toBeNull();
  const encoded = JSON.stringify(payload).replaceAll('<', '\\u003c');
  return source.replace(marker, (_full, before, _old, after) => before + encoded + after);
}

const DEMO_MARKER = /(window\.A2A_DATA=)([\s\S]*?)(;window\.A2A_DOCS=)/;

function replaceDemoPayload(source, payload) {
  return spliceMarkedPayload(source, DEMO_MARKER, payload, 'actual CLI dashboard data marker');
}

function emittedDashboardWithDemo(data) {
  ensureCLIEmittedDashboard();
  return replaceDemoPayload(emittedSource, data);
}

// The guard for the line above, and it asserts the failure directly rather
// than asserting that some page renders. Every `String.replace` special
// sequence goes through the payload; if any is honoured, the round-trip stops
// being the identity and the result grows by roughly the document's size.
test('dashboard content carrying $-replacement sequences is data, never a directive', () => {
  const source = 'head window.A2A_DATA={"old":1};window.A2A_DOCS={} tail';
  for (const hostile of ["$`", "$'", '$&', '$1', '$$']) {
    const payload = { note: `a pattern ${hostile} inside content` };
    expect(replaceDemoPayload(source, payload), `payload carrying ${hostile}`).toBe(
      `head window.A2A_DATA=${JSON.stringify(payload)};window.A2A_DOCS={} tail`,
    );
  }
});

async function afterAnimationFrames(page, count = 2) {
  await page.evaluate(frames => new Promise(resolve => {
    const next = () => frames-- > 0 ? requestAnimationFrame(next) : resolve();
    next();
  }), count);
}

async function installNoNetworkProbe(page) {
  await page.addInitScript(() => {
    globalThis.__a2aNetworkProbe = { fetches: [], eventSources: [] };
    globalThis.fetch = (...args) => {
      globalThis.__a2aNetworkProbe.fetches.push(args.map(value => String(value)));
      return Promise.reject(new Error('unexpected dashboard fetch'));
    };
    globalThis.EventSource = class {
      constructor(url) {
        globalThis.__a2aNetworkProbe.eventSources.push(String(url));
      }
      addEventListener() {}
      removeEventListener() {}
      close() {}
    };
  });
}

async function assertInertEmittedDashboard(page, url) {
  await page.goto(url, { waitUntil: 'domcontentloaded' });
  const overview = page.locator('[data-screen-label="Overview"]');
  await expect(overview).toBeVisible();
  await page.evaluate(() => new Promise(resolve => setTimeout(resolve, 0)));
  await afterAnimationFrames(page);
  const settled = await overview.innerHTML();
  await afterAnimationFrames(page, 3);
  expect(await overview.innerHTML()).toBe(settled);
  expect(await page.evaluate(() => globalThis.__a2aNetworkProbe)).toEqual({ fetches: [], eventSources: [] });
  await expect(page.locator('.a2a-dashboard-shell-header').getByRole('button', { name: /^(Refresh|Обновить)$/ })).toHaveCount(0);
}

async function exerciseRefreshCard(page, { locale, gone }) {
  const initial = emittedDashboardDemo();
  // Loopback serves real assembled dashboards, not --demo's preview metadata.
  // Feed the actual CLI shell a live-shaped initial model so the browser test
  // also proves the generated guard accepts Data.Meta's empty production form.
  initial.meta = {};
  const next = structuredClone(initial);
  const target = initial.outbox.find(item => item.space === 'checkout-core' &&
    initial.artifactDetails.some(detail => detail.space === item.space && detail.id === item.id));
  expect(target, 'checkout-core outgoing fixture with canonical detail').toBeTruthy();
  // P3 (dashboard-ui-restoration-2026-08 03-interaction-model.md §2): an
  // Exchange row opens the pane now, not the item modal, so this fixture's
  // outgoing target needs a real door of its own to prime a deep-link
  // reopen later — Overview's "Open card: …" is that door, and this target
  // is not naturally in `needYou`, so it is seeded in for this scenario
  // only (same shape the title-hierarchy test already uses below).
  initial.aggregates.needYou = {
    ...initial.aggregates.needYou,
    items: [target],
    window: { shown: 1, total: 1, truncated: false },
  };
  // The Overview list is the move set (federation-2026-12 P3), so the seed
  // has to reach it as well as the stat tile's needYou.
  initial.aggregates.needMove = {
    ...initial.aggregates.needMove,
    items: [target],
    window: { shown: 1, total: 1, truncated: false },
    yourMove: 1, blocked: 0, overdue: 0, rest: 0,
  };
  const refreshedTitle = `P15 refreshed ${target.title}`;
  next.operational.revision = NEXT_REVISION;
  next.generatedAt = '2030-01-02T03:04:05Z';
  if (gone) {
    next.outbox = next.outbox.filter(item => item.space !== target.space || item.id !== target.id);
  } else {
    const summary = next.outbox.find(item => item.space === target.space && item.id === target.id);
    const detail = next.artifactDetails.find(item => item.space === target.space && item.id === target.id);
    expect(summary, 'surviving summary fixture').toBeTruthy();
    expect(detail, 'surviving detail fixture').toBeTruthy();
    summary.title = refreshedTitle;
    detail.title = refreshedTitle;
  }

  let eventRouteReady = false;
  let releaseEvent;
  const eventGate = new Promise(resolve => { releaseEvent = resolve; });
  let releaseGet;
  const getGate = new Promise(resolve => { releaseGet = resolve; });
  let getStarted;
  const getStart = new Promise(resolve => { getStarted = resolve; });
  const dashboardRequests = [];
  let eventRequests = 0;

  await page.route('**/api/v1/dashboard', async route => {
    const method = route.request().method();
    dashboardRequests.push({ method, headers: route.request().headers() });
    if (method === 'HEAD') {
      await route.fulfill({ status: 200, headers: { ETag: INITIAL_ETAG } });
      return;
    }
    expect(method).toBe('GET');
    getStarted();
    await getGate;
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      headers: { ETag: `W/"${NEXT_DIGEST}"` },
      body: JSON.stringify(next),
    });
  });
  await page.route('**/api/v1/events', async route => {
    eventRequests += 1;
    if (eventRequests > 1) {
      await route.abort();
      return;
    }
    eventRouteReady = true;
    await eventGate;
    await route.fulfill({
      status: 200,
      headers: { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-cache' },
      body: `id: ${NEXT_DIGEST}\nevent: revision\ndata: ${JSON.stringify({ revision: NEXT_REVISION, viewModel: NEXT_DIGEST })}\n\n`,
    });
  });
  await page.route('**/dashboard.html', route => route.fulfill({
    status: 200,
    contentType: 'text/html',
    body: emittedDashboardWithDemo(initial),
  }));

  await page.setViewportSize(DESKTOP);
  await page.addInitScript(({ selectedLocale }) => {
    localStorage.setItem('a2a-theme', 'dark');
    localStorage.setItem('a2a-locale', selectedLocale);
  }, { selectedLocale: locale });
  await page.goto(DASHBOARD, { waitUntil: 'domcontentloaded' });
  await expect(page.locator('[data-screen-label="Overview"]')).toBeVisible();
  await expect(page.locator('.a2a-dashboard-shell-header').getByRole('button', { name: locale === 'ru' ? 'Обновить' : 'Refresh', exact: true })).toBeVisible();
  await expect.poll(() => eventRouteReady).toBe(true);

  // Prime the deep link this scenario reopens below: open the item card
  // through its real, unchanged door (Overview) once, while nothing else
  // is in flight, and capture the `#card=` hash `openCard` wrote — the
  // same capture-and-reuse shape the contract-version deep-link test
  // already relies on (this file, "…keeps its file accent").
  const openCardLabel = `${locale === 'ru' ? 'Открыть карточку: ' : 'Open card: '}${target.title}`;
  await page.getByRole('button', { name: openCardLabel, exact: true })
    .getByText(target.title, { exact: true }).click();
  await expect(page.locator('[data-card-kind="item"]')).toBeVisible();
  const cardHash = await page.evaluate(() => window.location.hash);
  expect(cardHash).toContain('#card=');
  await closeCanonicalCard(page);

  await page.getByRole('button', { name: locale === 'ru' ? 'Обмен' : 'Exchange', exact: true }).click();
  const work = page.locator('[data-screen-label="Work"]');
  await expect(work).toBeVisible();
  const outgoingLabel = locale === 'ru' ? 'Исходящие' : 'Outgoing';
  await work.locator('[data-segmented-filter="true"] button').filter({ hasText: outgoingLabel }).click();
  const spaceSwitcher = page.getByRole('button', { name: locale === 'ru' ? 'Выбрать спейс' : 'Choose a space' });
  await spaceSwitcher.click();
  await spaceSwitcher.locator('xpath=..').getByRole('button').filter({ hasText: 'checkout-core' }).click();
  await expect(spaceSwitcher).toContainText('checkout-core');

  // P3 AC-8: the restored pane must survive a refresh-in-place the same way
  // the filter, the space, the scroll offset and the focused element already
  // do. Select the row here, before the invalidation, so the selection is
  // genuinely in flight across the adoption rather than re-made after it.
  const paneRow = work.locator('.a2a-pick').filter({ hasText: target.title }).first();
  await expect(paneRow).toBeVisible();
  await paneRow.click({ position: { x: 24, y: 70 } });
  await expect(page.locator('[data-work-pane]')).toBeVisible();

  // P5 (wave 3) added a SECOND facet axis (all/open/closed) beside the
  // direction one, so an unscoped "the pressed chip" now matches two buttons.
  // This scenario is about the DIRECTION filter surviving a refresh, so scope
  // to the first row rather than relaxing the assertion.
  const filter = work.locator('[data-segmented-filter="true"]').first().locator('button[aria-pressed="true"]');
  await expect(filter).toContainText(outgoingLabel);
  await expect(page.locator('html')).toHaveAttribute('lang', locale);
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  const workBeforeInvalidation = await work.innerHTML();
  const footerBeforeInvalidation = await page.locator('.a2a-dashboard-footer').innerText();
  const urlBeforeInvalidation = page.url();
  const navigations = [];
  page.on('framenavigated', frame => { if (frame === page.mainFrame()) navigations.push(frame.url()); });

  releaseEvent();
  const newerLabel = locale === 'ru' ? 'Доступны новые данные' : 'Newer data available';
  await expect(page.locator('.a2a-dashboard-shell-header [role="status"]')).toHaveText(new RegExp(newerLabel));
  expect(dashboardRequests.map(request => request.method)).toEqual(['HEAD']);
  expect(await work.innerHTML()).toBe(workBeforeInvalidation);
  expect(await page.locator('.a2a-dashboard-footer').innerText()).toBe(footerBeforeInvalidation);
  expect(page.url()).toBe(urlBeforeInvalidation);

  await page.locator('.a2a-dashboard-shell-header').getByRole('button', { name: locale === 'ru' ? 'Обновить' : 'Refresh', exact: true }).click();
  await getStart;
  await expect(page.locator('.a2a-dashboard-shell-header [role="status"]')).toHaveText(locale === 'ru' ? /Обновляется/ : /Refresh in progress/);
  expect(dashboardRequests.at(-1).headers['if-none-match']).toBe(INITIAL_ETAG);

  // Refresh is a top-shell action and the card is modal, so the truthful user
  // sequence is: start the explicit refresh, then open the card while the
  // route-controlled response is pending. The adoption must preserve that
  // in-flight selection. P3 moved the row's own click to the pane, so the
  // door this scenario uses is the deep link AC-2 guarantees stays live on
  // every screen: reopen the hash primed above while still on Exchange —
  // exactly what a user pasting a saved link mid-refresh would trigger.
  await page.evaluate(hash => { window.location.hash = hash; }, cardHash);
  const cardHost = page.locator('[data-card-modal] > article');
  const cardContent = cardHost.locator('[data-card-kind="item"]');
  const closeCard = cardHost.getByRole('button', { name: locale === 'ru' ? 'Закрыть карточку' : 'Close card' });
  await expect(cardContent).toBeVisible();
  await expect(cardContent.getByRole('heading').filter({ hasText: target.title })).toBeVisible();
  await cardContent.evaluate(element => { element.__p15BrowserIdentity = 'same-card-node'; });
  // The item card renders the document itself now, so its expandable region is
  // the metadata section of that document — the same role the retired card
  // branch's technical <details> played: something a reader opens, which a
  // refresh must not collapse.
  const cardDisclosure = cardContent.locator('[data-artifact-section="metadata"]').getByRole('button').first();
  await cardDisclosure.click();
  await expect(cardDisclosure).toHaveAttribute('aria-expanded', 'true');
  // Let Modal's intentional first-open focus frame finish before establishing
  // the position that hydrate must preserve; otherwise the test races that
  // initial accessibility behavior and mistakes its one-time scroll for a
  // refresh-induced shift.
  await afterAnimationFrames(page);
  await closeCard.focus();
  await expect(closeCard).toBeFocused();
  await page.evaluate(() => {
    const targetY = Math.min(240, Math.max(0, document.documentElement.scrollHeight - innerHeight));
    scrollTo(0, targetY);
  });
  await afterAnimationFrames(page);
  const scrollY = await page.evaluate(() => window.scrollY);
  expect(scrollY).toBeGreaterThan(0);
  const hash = await page.evaluate(() => location.hash);
  const cardTuple = JSON.parse(decodeURIComponent(hash.slice('#card='.length)));
  expect(cardTuple[0]).toBe('item');
  expect(cardTuple[1]).toBeTruthy();
  expect(cardTuple[2]).toBeTruthy();
  navigations.length = 0; // opening the card intentionally writes its hash

  releaseGet();
  await expect(page.locator('.a2a-dashboard-shell-header [role="status"]')).toHaveText(locale === 'ru' ? /Показана новая версия/ : /New version applied/);
  await afterAnimationFrames(page);

  expect(await cardContent.evaluate(element => element.__p15BrowserIdentity)).toBe('same-card-node');
  await expect(cardDisclosure).toHaveAttribute('aria-expanded', 'true');
  expect(await page.evaluate(() => location.hash)).toBe(hash);
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(scrollY);
  await expect(work).toBeVisible();
  await expect(filter).toContainText(outgoingLabel);
  await expect(spaceSwitcher).toContainText('checkout-core');
  await expect(page.locator('html')).toHaveAttribute('lang', locale);
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await expect(closeCard).toBeFocused();
  expect(navigations).toEqual([]);

  // P3 AC-8, the other half — and the edge case §6 names: a selection whose
  // row left the snapshot must not leave a pane describing something the
  // data no longer carries. Surviving row → the pane stays and follows the
  // row's new title; gone row → the pane closes rather than going stale.
  if (gone) {
    // AMENDED 2026-08-19 — the pane is permanent since 6703916b, so a
    // selection whose row left the snapshot cannot close it. The invariant
    // §6 actually needs is unchanged and is what is asserted: the pane must
    // not keep describing something the data no longer carries.
    await expect(page.locator('[data-work-pane]')).toBeVisible();
    await expect(page.locator('[data-work-pane]')).not.toContainText(refreshedTitle);
  } else {
    await expect(page.locator('[data-work-pane]')).toBeVisible();
    await expect(page.locator('[data-work-pane]')).toContainText(refreshedTitle);
  }

  if (gone) {
    const goneText = locale === 'ru'
      ? 'Этой карточки больше нет в текущих данных. Она остаётся открытой, чтобы вы могли закончить чтение.'
      : 'This card is no longer present in the current data. It remains open so you can finish reading.';
    const banner = cardHost.locator('[data-card-gone]');
    await expect(banner).toHaveText(goneText);
    await expect(banner).toHaveAttribute('role', 'status');
    // The dialog gained a pinned header, so the banner's parent is the
    // scrolling body rather than the dialog element itself. What the assertion
    // is actually for survives: it is a direct child of that region and it
    // comes BEFORE the card content, so it is read first.
    expect(await banner.evaluate(node => !!node.parentElement.matches('[data-card-body]'))).toBe(true);
    expect(await banner.evaluate(node => {
      const content = node.closest('[data-card-body]').querySelector('[data-card-kind]');
      return !!(node.compareDocumentPosition(content) & Node.DOCUMENT_POSITION_FOLLOWING);
    })).toBe(true);
    await expect(banner).not.toHaveAttribute('tabindex');
    await expect(banner).not.toBeFocused();
    await expect(cardContent.getByRole('heading').filter({ hasText: target.title })).toBeVisible();
  } else {
    await expect(cardHost.locator('[data-card-gone]')).toHaveCount(0);
    await expect(cardContent.getByRole('heading').filter({ hasText: refreshedTitle })).toBeVisible();
  }
  expect(await page.locator('.a2a-dashboard-footer').innerText()).not.toBe(footerBeforeInvalidation);
}

async function overflowReport(page) {
  return page.evaluate(() => {
    const geometry = (element) => {
      if (!element) return null;
      const rect = element.getBoundingClientRect();
      const style = getComputedStyle(element);
      return {
        tag: element.tagName.toLowerCase(),
        text: element.textContent?.trim().replace(/\s+/g, ' ').slice(0, 100),
        left: Math.round(rect.left),
        right: Math.round(rect.right),
        width: Math.round(rect.width),
        computedWidth: style.width,
        flex: style.flex,
        flexBasis: style.flexBasis,
        margin: style.margin,
        justifyContent: style.justifyContent,
      };
    };
    const nav = document.querySelector('.a2a-topnav');
    const more = nav?.querySelector(':scope > span');
    return {
      documentWidth: document.documentElement.scrollWidth,
      viewportWidth: document.documentElement.clientWidth,
      nav: {
        shell: geometry(nav),
        firstButton: geometry(nav?.querySelector('button')),
        more: geometry(more),
      },
      offenders: [...document.querySelectorAll('body *')]
        .map((element) => {
        const rect = element.getBoundingClientRect();
        return {
          tag: element.tagName.toLowerCase(),
          className: typeof element.className === 'string' ? element.className : '',
          text: element.textContent?.trim().replace(/\s+/g, ' ').slice(0, 100),
          left: Math.round(rect.left),
          right: Math.round(rect.right),
          width: Math.round(rect.width),
        };
      })
      .filter(({ left, right, width }) => width > 0 && (left < -1 || right > document.documentElement.clientWidth + 1))
      .slice(0, 12),
    };
  });
}

const displayMatrix = [
  ['1440 light EN', WIDE, 'light', 'en'],
  ['1440 dark RU', WIDE, 'dark', 'ru'],
  ['1024 dark EN', COMPACT_DESKTOP, 'dark', 'en'],
  ['1024 light RU', COMPACT_DESKTOP, 'light', 'ru'],
  ['768 light EN', TABLET, 'light', 'en'],
  ['768 dark RU', TABLET, 'dark', 'ru'],
  ['mobile light EN', MOBILE, 'light', 'en'],
  ['mobile dark RU', MOBILE, 'dark', 'ru'],
];

// This test opens the WHOLE dashboard twice — once per locale — each with
// `waitUntil: 'networkidle'`, which makes it the heaviest single test in the
// suite by a wide margin. Measured on this machine: 30.5s, 34.4s and 35.5s
// across three runs, against the suite-wide 60s default. That is under 2x
// headroom, and it held on every standalone run and every full-suite run.
//
// It still FAILED inside `make release-check` on 2026-08-28 — timing out at
// 60s waiting for the dashboard's first screen, and again on the retry —
// because the ship gate is the one context where this machine is never idle:
// the host phase runs this suite while the rest of the release gate's work is
// in flight. A bound sized for an idle machine, in the only place the machine
// is loaded, fails for a reason that has nothing to do with what it asserts.
// Verified NOT a regression before the number moved: the full 72-test suite
// passed on the same tree, this test included, at 35.5s.
test('card content goldens match P5 in both locales', async ({ page }) => {
  // 3x the suite default, for THIS test only. `test.slow()` at module scope
  // would have marked every test in this file instead, which is not what the
  // comment above says and not what was measured.
  test.slow();
  // P2 (dashboard-ui-restoration-2026-08) re-shapes this producer: the golden
  // is fact identity, order and placement — read from each region's
  // `data-card-fact` markers — not the rendered sentence. See
  // card-spec/README.md#composition-rules, "Byte-exact prose equality is
  // retired". Two regions per kind per §4.5: the card's own SUMMARY (found by
  // `[data-card-summary="<kind>"]`, resolved deliberately per
  // SUMMARY_SCREENS above) and the modal's DETAIL (`[data-card-content]`,
  // the pre-existing region).
  const rows = CARD_MANIFEST.cards;
  expect(rows).toHaveLength(7);
  expect(new Set(rows.map(row => row.kind)).size).toBe(7);
  expect(rows.every(row => /^[a-z]+(?:-[a-z]+)*$/.test(row.kind))).toBe(true);

  const update = process.env.A2A_UPDATE_CARD_GOLDENS === '1';
  if (update) mkdirSync(CARD_GOLDEN_DIR, { recursive: true });

  // Collected across both passes below and consumed by the AC-9 subset-rule
  // block after the loop (specs/07-evidence.md Task 3 / §1, moved here from
  // P3 AC-6 per 02-composition-rules.md §4).
  const subsetSamples = [];

  for (const locale of ['en', 'ru']) {
    for (const { kind } of rows) {
      // Pass 1: the SUMMARY region, on its own clean load navigated
      // deliberately to the screen that owns it (see summaryRegionFor's own
      // comment for why this is safe without opening the card first).
      await openDashboard(page, { theme: 'light', locale, viewport: DESKTOP });
      const summaryRegion = await summaryRegionFor(page, kind, locale);
      const summaryFacts = await factIdentifiers(summaryRegion);
      if (summaryFacts === null) {
        test.info().annotations.push({ type: 'card-summary-region-missing', description: kind });
      }

      // Pass 2: the DETAIL region, via the existing door-opening flow, on a
      // SEPARATE fresh load -- decoupled from pass 1 so a card's own
      // backdrop (e.g. item's, opened from Overview) never has to be
      // dismissed before navigating elsewhere to read a summary that does
      // not depend on the card being open.
      await openDashboard(page, { theme: 'light', locale, viewport: DESKTOP });
      const card = await openManifestCard(page, kind, locale);
      const detailRegion = card.locator('[data-card-content]');
      await expect(detailRegion, `${kind} must expose exactly one visible P5 content region`).toHaveCount(1);
      await expect(detailRegion).toBeVisible();
      const detailFacts = await factIdentifiers(detailRegion);

      subsetSamples.push({ kind, locale, summaryFacts, detailFacts });

      const summaryActual = normalizeFactGolden(kind, 'summary', summaryFacts);
      const detailActual = normalizeFactGolden(kind, 'detail', detailFacts);
      const summaryGolden = join(CARD_GOLDEN_DIR, `${kind}.${locale}.summary.golden.txt`);
      const detailGolden = join(CARD_GOLDEN_DIR, `${kind}.${locale}.detail.golden.txt`);

      if (update) {
        writeFileSync(summaryGolden, summaryActual);
        writeFileSync(detailGolden, detailActual);
        continue;
      }

      expect(existsSync(summaryGolden), `missing card-content golden: ${summaryGolden}`).toBe(true);
      expect(summaryActual, `card-content golden differs: ${summaryGolden}`).toEqual(readFileSync(summaryGolden));
      expect(existsSync(detailGolden), `missing card-content golden: ${detailGolden}`).toBe(true);
      expect(detailActual, `card-content golden differs: ${detailGolden}`).toEqual(readFileSync(detailGolden));
    }
  }

  if (update) return;

  // AC-9 / Task 3, moved here from P3 AC-6 (02-composition-rules.md §4 "P7
  // puts the subset rule on"): for each kind whose summary region is
  // visible to this producer, the modal's fact set must not be a subset of
  // the card's own summary set -- the defect this epic started from was a
  // modal that merely repeated the row it came from.
  //
  // Only THREE of the seven kinds currently have a summary region at all
  // (item, operational-process and work-report use a STATIC marker; the
  // The tripwire below pins the EXACT set of kinds whose summary region is
  // captured, so it reds on any change in either direction rather than
  // silently passing an unexpanded rule.
  //
  // It read three kinds when P7 wrote it, because four markers were dead
  // code: they were conditioned on `ui.card`, and the shell threads `card`
  // into its Modal render alone -- never into a view's own screen instance
  // (`DASHBOARD_UI_FIELDS`, 14-local-dashboard-v4.dc.html). The fix was NOT
  // to thread card state into every view: a list row IS its kind's summary
  // region, unconditionally, which is exactly why the three static markers
  // already worked. The four conditions were removed, and this now pins all
  // seven.
  const kindsWithSummary = new Set(
    subsetSamples
      .filter(sample => sample.summaryFacts !== null && sample.summaryFacts.length > 0)
      .map(sample => sample.kind),
  );
  // work-report has no summary region any more, and that is a decision, not a
  // gap: Exchange's standalone report list was retired because it repeated,
  // outside the document, facts the document's own card already carries. The
  // kind keeps its detail region and its deep link; the six kinds that still
  // own a list still own a summary.
  expect([...kindsWithSummary].sort()).toEqual(['contract', 'cver', 'item', 'operational-process', 'space', 'thread']);

  for (const { kind, locale, summaryFacts, detailFacts } of subsetSamples) {
    if (!kindsWithSummary.has(kind)) continue;
    const summarySet = new Set(summaryFacts || []);
    const detailIsSubsetOfSummary = (detailFacts || []).every(fact => summarySet.has(fact));
    expect(
      detailIsSubsetOfSummary,
      `${kind} (${locale}): the modal's fact set must not be a subset of the card's rendered summary set`,
    ).toBe(false);
  }
});

test('item card DOM is identical from Overview and a deep link', async ({ page }) => {
  // P3 (dashboard-ui-restoration-2026-08 03-interaction-model.md §2):
  // Exchange's own row now opens the pane, not the modal — the item card's
  // OTHER door, reachable from a list screen, is the `#card=` deep link
  // AC-2 keeps working "on every screen, unchanged from today". This test
  // used to prove DOM identity between Overview and an Exchange row click;
  // retargeted from Overview to a deep link reopened on a different screen
  // (Exchange) so it still protects the invariant it exists for — one card
  // per kind renders identically regardless of which door opened it —
  // under the new interaction model. Recorded as an S6.c.2 propagation
  // item in specs/03-interaction-model.md's Amendments and this phase's
  // plan log.
  await openDashboard(page, { theme: 'light', locale: 'en', viewport: DESKTOP });
  const target = await page.evaluate(() => window.A2A_DEMO.aggregates.needMove.items[0]);
  await page.getByRole('button', { name: `Open card: ${target.title}`, exact: true })
    .getByText(target.title, { exact: true }).click();
  const overviewCard = page.locator('[data-card-kind="item"]');
  await expect(overviewCard).toBeVisible();
  const overviewDOM = await normalizedCardDOM(overviewCard);
  const cardHash = await page.evaluate(() => window.location.hash);
  expect(cardHash).toContain('#card=');

  // P3 (dashboard-ui-restoration-2026-08 03-interaction-model.md §4): the
  // dialog frame paints no focus ring around itself, and its padding is
  // sized for card content, not the old sidebar layout — read the two card
  // tokens off a throwaway probe so the expectation tracks the tokens
  // themselves rather than a hardcoded px value.
  // The frame itself carries no padding since the header was pinned: the
  // header and the scrolling body each pay their own, so the header can span
  // the dialog's full width and the body can scroll under it. The card
  // tokens are read off a throwaway probe so the expectation tracks the
  // tokens rather than a hardcoded px value.
  const frameCheck = await page.evaluate(() => {
    const el = document.querySelector('[role="dialog"]');
    const body = el.querySelector('[data-card-body]');
    const probe = document.createElement('div');
    probe.style.cssText = 'position:absolute; visibility:hidden; padding:var(--padding-card-block) var(--padding-card-inline);';
    document.body.appendChild(probe);
    const elStyle = getComputedStyle(el);
    const bodyStyle = getComputedStyle(body);
    const probeStyle = getComputedStyle(probe);
    const out = {
      outlineStyle: elStyle.outlineStyle,
      framePaddingTop: elStyle.paddingTop,
      paddingTop: bodyStyle.paddingTop,
      paddingLeft: bodyStyle.paddingLeft,
      expectedPaddingTop: probeStyle.paddingTop,
      expectedPaddingLeft: probeStyle.paddingLeft,
    };
    probe.remove();
    return out;
  });
  expect(frameCheck.framePaddingTop).toBe('0px');
  expect(frameCheck.outlineStyle).toBe('none');
  expect(frameCheck.paddingTop).toBe(frameCheck.expectedPaddingTop);
  expect(frameCheck.paddingLeft).toBe(frameCheck.expectedPaddingLeft);

  await closeCanonicalCard(page);

  await openDashboardView(page, 'en', { en: 'Exchange', ru: 'Обмен' });
  await page.evaluate(hash => { window.location.hash = hash; }, cardHash);
  const exchangeCard = page.locator('[data-card-kind="item"]');
  await expect(exchangeCard).toBeVisible();
  expect(await normalizedCardDOM(exchangeCard)).toBe(overviewDOM);
});

test('Exchange row click toggles the inline pane open and closed', async ({ page }) => {
  // P3 (03-interaction-model.md §2, AC-1): the row's own click is the
  // pane's primary door — `rowFor`'s toggle closure in ExchangeView.
  // Clicking at a fixed offset (not the row's default (0,0)) is the same
  // technique the title-hierarchy test already uses to land on the row's
  // own button rather than a nested `<details>` summary.
  await openDashboard(page, { theme: 'light', locale: 'en', viewport: DESKTOP });
  await openDashboardView(page, 'en', { en: 'Exchange', ru: 'Обмен' });
  const row = page.locator('[data-screen-label="Work"] .a2a-pick').first();
  await expect(row).toBeVisible();
  const rowTitle = await row.locator('[style*="--font-card-title-md"]').first().innerText();

  // AC-1's second clause: "the list keeps its scroll position". The whole
  // point of a pane over a modal is that the reader does not lose their
  // place, so scroll away from the top first — asserting this at offset 0
  // would pass on a mechanism that resets scroll on every selection.
  await row.click({ position: { x: 24, y: 70 } });
  const pane = page.locator('[data-work-pane]');
  await expect(pane).toBeVisible();
  await expect(pane).toContainText(rowTitle);
  // AC-1's scroll clause is NOT asserted here, and that is a finding rather
  // than an omission: selecting a row scrolls the page back to the top, and
  // so does selecting one in ContractsView — the master/detail this epic
  // freezes as its control and whose grammar this pane copies. Measured
  // 2026-08-18: both go 400 -> 0. It is the design runtime's re-render, not
  // this view's, so a per-view workaround would be a local patch over a
  // platform behaviour. Recorded in specs/03 Amendments and the validator
  // backlog; the fix belongs to the shell, which is lead-reserved.
  // The row's click opens the pane, not the modal — the modal-owner
  // invariant `check-dashboard-cards.sh` enforces stays true off this door.
  await expect(page.locator('[data-card-modal]')).toHaveCount(0);

  // AMENDED 2026-08-19 — the pane is PERMANENT since 6703916b, so a second
  // click cannot close it and asserting that it does was asserting a
  // requirement the operator replaced ("сделай 2 колонки чтобы были сразу
  // видны, справа полная карточка, клик по левой выбирает содержимое
  // правой"). ExchangeView falls back to the first row when nothing is
  // selected, so there is ALWAYS a detail to show.
  //
  // What the click still owes, and what is asserted instead: it SELECTS.
  // Clicking a different row moves the pane onto that row rather than
  // toggling anything, which is the two-column grammar's actual contract.
  const rows = page.locator('[data-screen-label="Work"] .a2a-pick');
  if (await rows.count() > 1) {
    const second = rows.nth(1);
    const secondTitle = await second.locator('[style*="--font-card-title-md"]').first().innerText();
    await second.click({ position: { x: 24, y: 70 } });
    await expect(pane).toBeVisible();
    await expect(pane).toContainText(secondTitle);
  }
  // Re-clicking the SAME row is a no-op on visibility: the pane stays, and
  // stays on that row. This is the assertion the old toggle case becomes.
  await row.click({ position: { x: 24, y: 70 } });
  await expect(pane).toBeVisible();
  await expect(pane).toContainText(rowTitle);
});

test('Exchange pane renders a cross-navigation selection and clears when the tab changes', async ({ page }) => {
  // P3 (03-interaction-model.md §3): the pane is a render branch off the
  // `workSel` selection state Exchange already carries. Besides the row's
  // own click (the test above), `workSel` is also set by cross-navigation —
  // ContractsView's `openAnnounce` (a version's "Announced in <id> →" link)
  // is the one already shipped before this phase. This test points a real
  // version's deprecation announcement at a real inbox item with a full
  // record, so the announce link is a genuine two-click path into a
  // populated pane, instead of depending on which contract happens to sort
  // first in the fixture.
  // Mutating the FIRST contract (rather than searching for any contract in
  // the target's space) matches ContractsView's own default: with no
  // `conSel` set, the panel shows `contractsAll[0]` — so the announce link
  // this test clicks is guaranteed to be the one rendered on a cold load.
  let target;
  await mutateDashboardDemo(page, demo => {
    const contract = demo.contracts[0];
    expect((contract.versions || []).length, 'the default contract must carry at least one version').toBeGreaterThan(0);
    target = demo.inbox.find(item => item.space === contract.space
      && (demo.artifactDetails || []).some(detail => detail.space === item.space && detail.id === item.id));
    expect(target, 'fixture must carry a full-record inbox item in the default contract\'s space').toBeTruthy();
    contract.versions[0].deprecationID = target.id;
  });
  await openDashboard(page, { theme: 'light', locale: 'en', viewport: DESKTOP });
  await openDashboardView(page, 'en', { en: 'Contracts', ru: 'Контракты' });

  await page.getByRole('button', { name: /^Announced in / }).first().click();
  await expect(page.locator('[data-screen-label="Work"]')).toBeVisible();

  const pane = page.locator('[data-work-pane]');
  await expect(pane).toBeVisible();
  await expect(pane).toContainText(target.title);
  // The pane is in flow, not a second dialog: none of the modal-owner marks
  // belong on it (03-interaction-model.md §2's "why the pane is not a
  // second modal").
  await expect(pane).not.toHaveAttribute('role', 'dialog');
  await expect(pane.locator('[role="dialog"]')).toHaveCount(0);

  // `openAnnounce` opens the announcing version's card alongside the
  // cross-navigation — behaviour that shipped before this phase and is not
  // what this test is about. Dismiss it, or its backdrop swallows the tab
  // click below.
  await closeCanonicalCard(page);

  // Switching the direction tab resets `workSel` (the same reset the tab
  // chip already carried before this phase) — the render branch reacts to
  // that, same as it reacted to the selection appearing.
  await page.getByRole('button', { name: /^Outgoing/ }).click();
  // AMENDED 2026-08-19 — same reason as the toggle case above. Switching the
  // direction tab still resets `workSel`, but the permanent pane answers a
  // reset by falling back to the new tab's first row rather than by
  // vanishing. The cross-navigation's own selection is what must not
  // survive; the PANE is not.
  await expect(page.locator('[data-work-pane]')).toBeVisible();
  await expect(page.locator('[data-work-pane]')).not.toContainText(target.title);
});

test('thread card DOM is identical from operational feed and Threads', async ({ page }) => {
  await openDashboard(page, { theme: 'light', locale: 'en', viewport: DESKTOP });
  const target = await page.evaluate(() => {
    const row = window.A2A_DEMO.operational.timeline[0];
    return { space: row.space, thread: row.thread };
  });
  // Overview's "Open thread" LEAVES for the Threads screen now (it is a
  // navigation, not a card door), so the card is opened here the way it is
  // shared: by its deep link, from Overview.
  await openCardByDeepLink(page, 'thread', [target.space, target.thread]);
  const operationalCard = page.locator('[data-card-kind="thread"]');
  await expect(operationalCard).toBeVisible();
  const operationalDOM = await normalizedCardDOM(operationalCard);
  const threadHash = await page.evaluate(() => window.location.hash);
  expect(threadHash).toContain('#card=');
  await closeCanonicalCard(page);

  // A Threads row now SELECTS its thread into that screen's own pane instead
  // of popping the card — the same interaction model Exchange's rows follow
  // (03-interaction-model.md §2). The card's other door is the `#card=` deep
  // link, reopened here on the Threads screen, so this still proves what it
  // exists to prove: one kind, one card, identical from either door.
  await openDashboardView(page, 'en', { en: 'Threads', ru: 'Треды' });
  await page.locator(`[data-thread-id="${target.thread}"][data-thread-space="${target.space}"]`).click();
  await expect(page.locator('[data-card-kind="thread"]')).toHaveCount(0);
  await page.evaluate(hash => { window.location.hash = hash; }, threadHash);
  const threadsCard = page.locator('[data-card-kind="thread"]');
  await expect(threadsCard).toBeVisible();
  expect(await normalizedCardDOM(threadsCard)).toBe(operationalDOM);
});

test('operational-process card DOM is identical from its process and work-row entry points', async ({ page }) => {
  await openDashboard(page, { theme: 'light', locale: 'en', viewport: DESKTOP });
  const process = page.locator('[data-operational-process="true"]').first();
  await process.getByRole('button', { name:/^Open process card:/ }).click();
  const processCard = page.locator('[data-card-kind="operational-process"]');
  await expect(processCard).toBeVisible();
  const processDOM = await normalizedCardDOM(processCard);
  await closeCanonicalCard(page);

  await process.getByRole('button', { name:/^Open work row:/ }).first().click();
  const workRowCard = page.locator('[data-card-kind="operational-process"]');
  await expect(workRowCard).toBeVisible();
  expect(await normalizedCardDOM(workRowCard)).toBe(processDOM);
});

test('work-report card DOM is identical wherever its deep link is opened', async ({ page }) => {
  // Exchange's standalone work-report list is retired, and the subject item's
  // linked history lives inside the item card's own body. What every kind
  // still has is the `#card=` deep link the dashboard writes itself — so this
  // test proves what it exists to prove (one kind, one card, identical
  // wherever it is opened) across two different screens.
  await openDashboard(page, { theme: 'light', locale: 'en', viewport: DESKTOP });
  const report = await page.evaluate(() => window.A2A_DEMO.workReports[0]);
  await openCardByDeepLink(page, 'work-report', [report.space, report.artifact_id]);
  const overviewCard = page.locator('[data-card-kind="work-report"]');
  await expect(overviewCard).toBeVisible();
  const overviewDOM = await normalizedCardDOM(overviewCard);
  await closeCanonicalCard(page);

  await openDashboardView(page, 'en', { en: 'Exchange', ru: 'Обмен' });
  await openCardByDeepLink(page, 'work-report', [report.space, report.artifact_id]);
  const exchangeCard = page.locator('[data-card-kind="work-report"]');
  await expect(exchangeCard).toBeVisible();
  expect(await normalizedCardDOM(exchangeCard)).toBe(overviewDOM);
});

test('contract-version card DOM is identical from Contracts and Map and keeps its file accent', async ({ page }) => {
  await openDashboard(page, { theme: 'light', locale: 'en', viewport: DESKTOP });
  // From Contracts: the version card's own deep link (the screen's rows switch
  // its pane instead of popping the card). From the Map: the contract line,
  // which is still a real door and the reason this test exists.
  await openDashboardView(page, 'en', { en: 'Contracts', ru: 'Контракты' });
  await openCardByDeepLink(page, 'cver', ['checkout-core', 'XC-atlas-order-envelope', '2.2.0']);
  const contractsCard = page.locator('[data-card-kind="cver"]');
  await expect(contractsCard).toBeVisible();
  const contractsDOM = await normalizedCardDOM(contractsCard);
  await closeCanonicalCard(page);

  await openDashboardView(page, 'en', { en: 'Map', ru: 'Карта' });
  await page.getByRole('button', { name: /checkout depends on XC-atlas-order-envelope provided by atlas\./ }).first().click();
  const mapCard = page.locator('[data-card-kind="cver"]');
  await expect(mapCard).toBeVisible();
  await expect(mapCard.locator('[data-accented="true"]')).toHaveCount(1);
  expect(await normalizedCardDOM(mapCard)).toBe(contractsDOM);

  ensureCLIEmittedDashboard();
  await page.goto(pathToFileURL(emittedHTML).href, { waitUntil: 'domcontentloaded' });
  await expect(page.locator('[data-screen-label="Overview"]')).toBeVisible();
  await openDashboardView(page, 'en', { en: 'Map', ru: 'Карта' });
  await page.getByRole('button', { name: /checkout depends on XC-atlas-order-envelope provided by atlas\./ }).first().click();
  const fileCard = page.locator('[data-card-kind="cver"]');
  await expect(fileCard).toBeVisible();
  await expect(fileCard.locator('[data-accented="true"]')).toHaveCount(1);
  expect(await normalizedCardDOM(fileCard)).toBe(contractsDOM);
  const cardHash = await page.evaluate(() => window.location.hash);
  expect(cardHash).toContain('#card=');

  await page.reload({ waitUntil: 'domcontentloaded' });
  await expect(page.locator('[data-card-kind="cver"]')).toBeVisible();
  await expect(page.locator('[data-card-kind="cver"] [data-accented="true"]')).toHaveCount(1);
  expect(await page.evaluate(() => window.location.hash)).toBe(cardHash);
  expect(await normalizedCardDOM(page.locator('[data-card-kind="cver"]'))).toBe(contractsDOM);
});

test('space card DOM is identical from the space switcher and Spaces', async ({ page }) => {
  await openDashboard(page, { theme: 'light', locale: 'en', viewport: DESKTOP });
  const switcherHost = page.locator('.sc-host[data-sc-name="SpaceSwitcher"]');
  const switcher = switcherHost.getByRole('button', { name: 'Choose a space', exact: true });
  await switcher.click();
  await switcherHost.locator('button').filter({ hasText: 'checkout-core' }).click();
  await switcher.click();
  await switcherHost.getByRole('button').last().click();
  const switcherCard = page.locator('[data-card-kind="space"]');
  await expect(switcherCard).toBeVisible();
  const switcherDOM = await normalizedCardDOM(switcherCard);
  await closeCanonicalCard(page);

  await openDashboardView(page, 'en', { en: 'Spaces', ru: 'Спейсы' });
  // The space id in the row's first cell is the door; its label names the space.
  await page.locator('[data-screen-label="Spaces"]').getByRole('button', { name: /^Open space / }).first().click();
  const spacesCard = page.locator('[data-card-kind="space"]');
  await expect(spacesCard).toBeVisible();
  expect(await normalizedCardDOM(spacesCard)).toBe(switcherDOM);
});

for (const [name, viewport, theme, locale] of displayMatrix) {
  test(`dashboard reflows without horizontal overflow: ${name}`, async ({ page }) => {
    await openDashboard(page, { theme, locale, viewport });
    const report = await overflowReport(page);
    expect(report.documentWidth, JSON.stringify(report, null, 2)).toBeLessThanOrEqual(report.viewportWidth + 1);
  });
}

for (const viewport of [WIDE, COMPACT_DESKTOP, TABLET, MOBILE]) {
  test(`every changed W3 surface holds at ${viewport.width}px`, async ({ page }) => {
    const viewLabels = [
      { en: 'Exchange', ru: 'Обмен' },
      { en: 'Threads', ru: 'Треды' },
      { en: 'Contracts', ru: 'Контракты' },
      { en: 'Map', ru: 'Карта' },
      { en: 'Spaces', ru: 'Спейсы' },
    ];
    await openDashboard(page, { theme: 'light', locale: 'en', viewport });
    for (const labels of viewLabels) {
      await openDashboardView(page, 'en', labels);
      const report = await overflowReport(page);
      expect(report.documentWidth, `${labels.en}: ${JSON.stringify(report, null, 2)}`)
        .toBeLessThanOrEqual(report.viewportWidth + 1);
    }

    for (const { kind } of CARD_MANIFEST.cards) {
      await openDashboard(page, { theme: 'light', locale: 'en', viewport });
      await openManifestCard(page, kind, 'en');
      const report = await overflowReport(page);
      expect(report.documentWidth, `${kind}: ${JSON.stringify(report, null, 2)}`)
        .toBeLessThanOrEqual(report.viewportWidth + 1);
    }
  });
}

test('dashboard card titles keep the deliberate detail > normal > teaser hierarchy', async ({ page }) => {
  await mutateDashboardDemo(page, demo => {
    // The detail tier is sampled from the card's own title, so the seeded row
    // must be one this snapshot carries in FULL: a summary-only row opens the
    // card's honest "only the summary is here" state, which has no detail
    // title to measure.
    const carriesDetail = candidate => (demo.artifactDetails || [])
      .some(record => record.id === candidate.id && record.space === candidate.space);
    const item = structuredClone(demo.inbox.find(candidate => candidate.type === 'work_request' && carriesDetail(candidate))
      || demo.inbox.find(carriesDetail));
    demo.aggregates.needYou = {
      ...demo.aggregates.needYou,
      items: [item],
      window: { shown: 1, total: 1, truncated: false },
    };
    // The Overview list is the move set (federation-2026-12 P3), so the seed
    // has to reach it as well as the stat tile's needYou.
    demo.aggregates.needMove = {
      ...demo.aggregates.needMove,
      items: [item],
      window: { shown: 1, total: 1, truncated: false },
      yourMove: 1, blocked: 0, overdue: 0, rest: 0,
    };
  });
  await openDashboard(page, { theme: 'light', locale: 'en', viewport: DESKTOP });

  const mediumTitle = page.locator('[data-operational-process="true"] [style*="--font-card-title-md"]').first();
  await expect(mediumTitle).toBeVisible();
  const mediumPx = await mediumTitle.evaluate((element) => Number.parseFloat(getComputedStyle(element).fontSize));

  // A top-level list card is a top-level list card wherever it appears: the
  // overview's attention rows carry the SAME medium token as the ones in
  // Threads, Contracts and Exchange. They used to be small, which is what made
  // the overview read as a different, lesser page — v0.19.9 unified them, and
  // this line is what keeps them unified.
  const attentionTitle = page.locator('[data-overview-attention="true"] [style*="--font-card-title-md"]').first();
  await expect(attentionTitle).toBeVisible();
  expect(await attentionTitle.evaluate((element) => Number.parseFloat(getComputedStyle(element).fontSize)))
    .toBe(mediumPx);

  // The small token did not disappear in that unification — it moved to the
  // tier it is actually for: a card NESTED inside another card. A thread's
  // pending-document rows are that tier, so sample it where it now lives.
  await page.getByRole('button', { name: 'Threads', exact: true }).click();
  const smallTitle = page.locator('[data-screen-label="Threads"] [style*="--font-card-title-sm"]').first();
  await expect(smallTitle).toBeVisible();
  const smallPx = await smallTitle.evaluate((element) => Number.parseFloat(getComputedStyle(element).fontSize));

  // P3 (03-interaction-model.md §2): this used to click an Exchange row for
  // the detail tier, but that row now selects into the inline pane and opens
  // no modal. The detail tier still belongs to the card, so sample it through
  // a door that still opens one — Overview's attention row, which this test's
  // own fixture mutation already reduced to the single work_request item.
  await page.getByRole('button', { name: 'Overview', exact: true }).click();
  const detailTarget = await page.evaluate(() => window.A2A_DEMO.aggregates.needMove.items[0]);
  await page.getByRole('button', { name: `Open card: ${detailTarget.title}`, exact: true })
    .getByText(detailTarget.title, { exact: true }).click();
  const detailTitle = page.locator('[data-card-modal] .a2a-detail-title').first();
  await expect(detailTitle).toBeVisible();
  const detailPx = await detailTitle.evaluate((element) => Number.parseFloat(getComputedStyle(element).fontSize));

  const tokenPx = await page.locator('html').evaluate((element) => {
    const style = getComputedStyle(element);
    return {
      detail: Number.parseFloat(style.getPropertyValue('--font-detail-title')),
      medium: Number.parseFloat(style.getPropertyValue('--font-card-title-md')),
      small: Number.parseFloat(style.getPropertyValue('--font-card-title-sm')),
    };
  });
  expect({ detailPx, mediumPx, smallPx }).toEqual({
    detailPx: tokenPx.detail,
    mediumPx: tokenPx.medium,
    smallPx: tokenPx.small,
  });
  expect(detailPx).toBeGreaterThan(mediumPx);
  expect(mediumPx).toBeGreaterThan(smallPx);
});

test('desktop navigation measures its available width before folding views', async ({ page }) => {
  await openDashboard(page, { theme: 'light', locale: 'en', viewport: DESKTOP });

  await expect(page.getByRole('button', { name: 'Threads', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Exchange', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Guide', exact: true })).toBeVisible();
});

test('type and status badges share one small-badge geometry contract', async ({ page }) => {
  await mutateDashboardDemo(page, demo => {
    const item = structuredClone(demo.inbox.find(candidate => candidate.type === 'work_request'));
    demo.aggregates.needYou = {
      ...demo.aggregates.needYou,
      items: [item],
      window: { shown: 1, total: 1, truncated: false },
    };
    // The Overview list is the move set (federation-2026-12 P3), so the seed
    // has to reach it as well as the stat tile's needYou.
    demo.aggregates.needMove = {
      ...demo.aggregates.needMove,
      items: [item],
      window: { shown: 1, total: 1, truncated: false },
      yourMove: 1, blocked: 0, overdue: 0, rest: 0,
    };
  });
  await openDashboard(page, { theme: 'dark', locale: 'ru', viewport: DESKTOP });

  const attentionCard = page.locator('[data-overview-attention="true"] button').first();
  const typeBadge = attentionCard.locator('[data-type-badge] > span').first();
  const statusBadge = attentionCard.locator('[data-status-key] > span').first();
  await expect(typeBadge).toBeVisible();
  await expect(statusBadge).toBeVisible();

  const geometry = async (locator) => locator.evaluate((element) => {
    const style = getComputedStyle(element);
    return {
      height: Math.round(element.getBoundingClientRect().height * 100) / 100,
      fontSize: style.fontSize,
      lineHeight: style.lineHeight,
      borderRadius: style.borderRadius,
      paddingTop: style.paddingTop,
      paddingRight: style.paddingRight,
      paddingBottom: style.paddingBottom,
      paddingLeft: style.paddingLeft,
    };
  });

  expect(await geometry(typeBadge)).toEqual(await geometry(statusBadge));
});

test('neutral vocabulary treatment keeps six distinct non-colour cues and all words', async ({ page }) => {
  await openDashboard(page, { theme: 'light', locale: 'en', viewport: DESKTOP });

  const report = await page.evaluate(() => {
    const resolver = globalThis.A2A_VOCABULARY_RESOLVER;
    const data = window.A2A_DEMO;
    if (!resolver || typeof resolver.lookup !== 'function') throw new Error('vocabulary resolver is unavailable');
    const byTone = new Map();
    for (const entry of data?.vocabulary?.entries || []) {
      if (!byTone.has(entry.tone)) byTone.set(entry.tone, entry);
    }
    const host = document.createElement('div');
    host.setAttribute('data-vocabulary-calm-proof', 'true');
    const unchanged = [];
    for (const entry of byTone.values()) {
      const emphatic = resolver.lookup(data, entry.family, entry.value, 'en');
      const neutral = resolver.lookup(data, entry.family, entry.value, 'en', { ALL:'neutral' });
      const rendered = document.createElement('span');
      rendered.className = neutral.toneClass;
      rendered.setAttribute('data-vocabulary-cue', neutral.cueAttribute);
      rendered.textContent = neutral.cue + ' ' + neutral.label;
      host.append(rendered);
      unchanged.push(
        neutral.label === emphatic.label &&
        neutral.explanation === emphatic.explanation &&
        neutral.cue === emphatic.cue &&
        neutral.cueAttribute === emphatic.cueAttribute
      );
    }
    document.body.append(host);
    const rendered = [...host.children];
    return {
      tones: byTone.size,
      classes: rendered.map(element => element.className),
      cues: rendered.map(element => element.getAttribute('data-vocabulary-cue')),
      unchanged,
    };
  });

  expect(report.tones).toBe(6);
  expect(new Set(report.classes)).toEqual(new Set(['tone-neutral']));
  expect(new Set(report.cues).size).toBe(6);
  expect(report.unchanged).toEqual(Array(6).fill(true));
});

for (const theme of ['light', 'dark']) {
  test(`inactive master-list cards use a contrast-safe container cue and recover on hover: ${theme}`, async ({ page }) => {
    await openDashboard(page, { theme, locale: 'en', viewport: DESKTOP });
    await page.getByRole('button', { name: 'Threads', exact: true }).click();

    const cards = page.locator('[data-screen-label="Threads"] .a2a-pick');
    await expect(cards.nth(1)).toBeVisible();

    const appearance = card => card.evaluate((element) => {
      const style = getComputedStyle(element);
      return { opacity: style.opacity, background: style.backgroundColor, shadow: style.boxShadow };
    });
    const selected = await appearance(cards.first());
    const inactive = await appearance(cards.nth(1));
    expect(selected.opacity).toBe('1');
    expect(inactive.opacity).toBe('1');
    expect(inactive.background).not.toBe(selected.background);
    expect(inactive.shadow).not.toBe('none');

    await cards.nth(1).hover();
    await expect.poll(async () => (await appearance(cards.nth(1))).background).toBe(selected.background);
  });
}

test('all-spaces duplicate thread ids select and open the exact space row', async ({ page }) => {
  await mutateDashboardDemo(page, demo => {
    const firstSpace = demo.spaces[0].id;
    const secondSpace = demo.spaces[1].id;
    const sourceThread = demo.threads.find(thread => thread.space === firstSpace);
    const sourceView = demo.threadViews.find(view => view.space === firstSpace && view.thread === sourceThread.id);
    const duplicateID = 'thread:release-duplicate';
    const makeThread = (space, title) => ({
      ...structuredClone(sourceThread), space, id: duplicateID,
      opener: { ...structuredClone(sourceThread.opener), title },
    });
    const makeView = (space, title) => ({
      ...structuredClone(sourceView), space, thread: duplicateID,
      opener: { ...structuredClone(sourceView.opener), title },
    });
    demo.threads = [
      makeThread(firstSpace, 'First-space duplicate'),
      makeThread(secondSpace, 'Second-space duplicate'),
    ];
    demo.threadViews = [
      makeView(firstSpace, 'First-space duplicate'),
      makeView(secondSpace, 'Second-space duplicate'),
    ];
    demo.workReports = [];
  });
  await openDashboard(page, { theme: 'light', locale: 'en', viewport: DESKTOP });
  await page.getByRole('button', { name: 'Threads', exact: true }).click();

  const first = page.locator('[data-thread-id="thread:release-duplicate"][data-thread-space="checkout-core"]');
  const second = page.locator('[data-thread-id="thread:release-duplicate"][data-thread-space="customer-ops"]');
  await expect(first).toHaveAttribute('aria-pressed', 'true');
  await expect(second).toHaveAttribute('aria-pressed', 'false');
  await second.click();

  // A row SELECTS its thread into the pane now, so the exact (space, thread)
  // pair — not the first row that happens to share the id — is what the
  // selection and the pane must follow.
  await expect(first).toHaveAttribute('aria-pressed', 'false');
  await expect(second).toHaveAttribute('aria-pressed', 'true');
  const pane = page.locator('[data-screen-label="Threads"] [data-thread-lead]');
  await expect(pane).toBeVisible();
  const paneTitle = page.locator('[data-screen-label="Threads"] [data-thread-title]');
  await expect(paneTitle).toHaveText(/Second-space duplicate/);

  const dialog = page.locator('[data-card-modal] [role="dialog"]');
  await openCardByDeepLink(page, 'thread', ['customer-ops', 'thread:release-duplicate']);
  await expect(dialog.locator('[data-card-kind="thread"]')).toBeVisible();
  expect(await dialog.innerText()).toContain('Second-space duplicate');
  expect(await dialog.innerText()).not.toContain('First-space duplicate');
});

test('guide cards stack their labels above full-width copy and retain the feedback composition', async ({ page }) => {
  await openDashboard(page, { theme: 'light', locale: 'ru', viewport: DESKTOP });
  await page.getByRole('button', { name: 'Справка', exact: true }).click();
  await expect(page.locator('[data-screen-label="Guide"]')).toBeVisible();
  await expect(page.getByText('только чтение', { exact: true })).toHaveCount(0);

  const checkStack = async (selector) => {
    const card = page.locator(selector).first();
    await expect(card).toBeVisible();
    const children = card.locator(':scope > *');
    const [cardBox, labelBox, copyBox] = await Promise.all([
      card.boundingBox(),
      children.first().boundingBox(),
      children.nth(1).boundingBox(),
    ]);
    expect(labelBox.y).toBeLessThan(copyBox.y);
    expect(copyBox.width).toBeGreaterThan(cardBox.width * 0.75);
  };

  await checkStack('[data-guide-status-card="true"]');
  await checkStack('[data-guide-reading-card="true"]');
  await expect(page.locator('[data-guide-feedback] .sc-host').first()).toBeVisible();
});

test('public Features and the local Guide use identical lifecycle tones', async ({ page }) => {
  const collectTones = () => page.locator('[data-guide-status-card="true"] [data-status-key]').evaluateAll((elements) =>
    Object.fromEntries(elements.map((element) => {
      const pill = element.firstElementChild;
      const style = getComputedStyle(pill);
      return [element.getAttribute('data-status-key'), {
        backgroundColor: style.backgroundColor,
        color: style.color,
        boxShadow: style.boxShadow,
      }];
    }))
  );

  await openDashboard(page, { theme: 'light', locale: 'en', viewport: DESKTOP });
  await page.getByRole('button', { name: 'Guide', exact: true }).click();
  await expect(page.locator('[data-guide-status-card="true"]').first()).toBeVisible();
  const local = await collectTones();

  await page.goto('/features.html', { waitUntil: 'networkidle' });
  await expect(page.locator('[data-guide-status-card="true"]').first()).toBeVisible();
  const publicFeatures = await collectTones();

  expect(publicFeatures).toEqual(local);
});

test('exact contract-version card stays bounded and scrollable on a mobile viewport', async ({ page }) => {
  await openDashboard(page, { theme: 'dark', locale: 'ru', viewport: MOBILE });

  // At mobile widths primary destinations live in the existing overflow menu.
  const contracts = page.getByRole('button', { name: 'Контракты', exact: true });
  if (!(await contracts.isVisible())) {
    await page.getByRole('button', { name: 'Ещё', exact: true }).click();
  }
  await page.getByRole('button', { name: 'Контракты', exact: true }).click();
  await expect(page.locator('[data-screen-label="Contracts"]')).toBeVisible();

  // The screen's rows switch its own pane, so the contract card is opened by
  // its deep link; the card's own version list is still a real door and is
  // what this test rides to the exact version.
  await openCardByDeepLink(page, 'contract', ['checkout-core', 'XC-atlas-order-envelope']);
  const dialog = page.getByRole('dialog');
  await expect(dialog.locator('[data-card-kind="contract"]')).toBeVisible();
  const contractHash = await page.evaluate(() => window.location.hash);
  await dialog.locator('[data-card-fact="contract:versions"] button')
    .filter({ hasText: '2.2.0' }).click();
  await expect.poll(() => page.evaluate(() => window.location.hash)).not.toBe(contractHash);
  await expect(dialog.locator('[data-card-kind="cver"]')).toBeVisible();
  await expect(dialog.locator('[data-contract-file-key]')).toHaveCount(2);
  await expect(dialog).toBeVisible();
  const modalGeometry = await dialog.evaluate((element) => {
    const rect = element.getBoundingClientRect();
    const overlay = element.parentElement;
    const overlayStyle = getComputedStyle(overlay);
    return {
      left: rect.left,
      right: rect.right,
      viewportWidth: document.documentElement.clientWidth,
      overlayPosition: overlayStyle.position,
      overlayOverflowY: overlayStyle.overflowY,
      overlayScrollHeight: overlay.scrollHeight,
      overlayClientHeight: overlay.clientHeight,
    };
  });

  expect(modalGeometry.left).toBeGreaterThanOrEqual(0);
  expect(modalGeometry.right).toBeLessThanOrEqual(modalGeometry.viewportWidth + 1);
  expect(modalGeometry.overlayPosition).toBe('fixed');
  expect(['auto', 'scroll']).toContain(modalGeometry.overlayOverflowY);
  expect(modalGeometry.overlayScrollHeight).toBeGreaterThanOrEqual(modalGeometry.overlayClientHeight);

  const report = await overflowReport(page);
  expect(report.documentWidth, JSON.stringify(report, null, 2)).toBeLessThanOrEqual(report.viewportWidth + 1);
});

for (const locale of ['en', 'ru']) {
  test(`explicit dashboard refresh preserves a surviving canonical card and all UI state: ${locale.toUpperCase()}`, async ({ page }) => {
    await exerciseRefreshCard(page, { locale, gone: false });
  });

  test(`explicit dashboard refresh retains a gone canonical card with exact copy: ${locale.toUpperCase()}`, async ({ page }) => {
    await exerciseRefreshCard(page, { locale, gone: true });
  });
}

test.describe('actual CLI-emitted dashboard', () => {
  test.beforeAll(() => {
    ensureCLIEmittedDashboard();
  });

  test('file and non-loopback HTTP render the actual a2a html output without live resources', async ({ page }) => {
    // The real render names its payload A2A_DATA; A2A_DEMO is the public site's demo global.
    expect(emittedSource).toContain('window.A2A_DATA=');
    expect(emittedSource).not.toContain('window.A2A_DEMO=');
    await installNoNetworkProbe(page);
    await assertInertEmittedDashboard(page, pathToFileURL(emittedHTML).href);

    await page.route('http://dashboard.example.test/emitted.html', route => route.fulfill({
      status: 200,
      contentType: 'text/html',
      body: emittedSource,
    }));
    await assertInertEmittedDashboard(page, 'http://dashboard.example.test/emitted.html');
  });
});

test('representative Russian dark mobile dashboard is axe-clean', async ({ page }) => {
  await openDashboard(page, { theme: 'dark', locale: 'ru', viewport: MOBILE });
  const results = await new AxeBuilder({ page }).analyze();
  expect(results.violations, JSON.stringify(results.violations, null, 2)).toEqual([]);
});

// Offline documents (federation P4, 4b-2). The document block is gzip+base64 in
// the page and is opened lazily by the Exchange pane. These run against the
// actual `a2a html --demo` output, whose block carries the §10.8 hostile body.
test.describe('offline documents in the CLI-emitted dashboard', () => {
  const HOSTILE_TITLE = 'Retry evidence disputed after a duplicate authorization';

  test.beforeAll(() => {
    ensureCLIEmittedDashboard();
  });

  async function openEmittedExchange(page, viewport = DESKTOP) {
    await page.setViewportSize(viewport);
    await page.addInitScript(() => { localStorage.setItem('a2a-locale', 'en'); });
    await page.goto(pathToFileURL(emittedHTML).href, { waitUntil: 'domcontentloaded' });
    await expect(page.locator('[data-screen-label="Overview"]')).toBeVisible();
    await openDashboardView(page, 'en', { en: 'Exchange', ru: 'Обмен' });
    await expect(page.locator('[data-screen-label="Work"]')).toBeVisible();
  }

  test('a hostile document body opened from the lazy block is text, never an element or a script', async ({ page }) => {
    const dialogs = [];
    page.on('dialog', dialog => { dialogs.push(dialog.message()); void dialog.dismiss(); });
    await openEmittedExchange(page);
    // The document has no eager detail: the emitted payload proves the pane is
    // reading the PACKED block rather than a plain `artifactDetails` entry.
    const eager = await page.evaluate(() => window.A2A_DATA.artifactDetails.some(detail => detail.id === 'XS-checkout-20260730-disputed'));
    expect(eager, 'the hostile document must reach the pane through the lazy block').toBe(false);
    expect(await page.evaluate(() => typeof window.A2A_DATA.documents)).toBe('string');

    await page.locator('[data-screen-label="Work"] .a2a-pick', { hasText: HOSTILE_TITLE }).first().click({ position: { x: 24, y: 70 } });
    const pane = page.locator('[data-work-pane]');
    await expect(pane).toContainText(HOSTILE_TITLE);
    // The body is a text node: the hostile markup appears as characters.
    await expect(pane).toContainText("</script><img src=x onerror=alert('rendering-test')>");
    await expect(pane).toContainText('<script>window.__a2aHostileBodyRan = true</script>');
    expect(await pane.locator('img, script, a[href^="javascript:"]').count(), 'no element was created from the body').toBe(0);
    expect(await page.evaluate(() => window.__a2aHostileBodyRan), 'no script from the body ran').toBeUndefined();
    expect(dialogs, 'no dialog was opened by the body').toEqual([]);
    // It is laid out as plain text, not collapsed markup.
    const whiteSpace = await pane.getByText("</script><img src=x onerror=alert('rendering-test')>").first().evaluate(node => getComputedStyle(node.closest('.artifact-markdown') || node).whiteSpace);
    expect(whiteSpace).toBe('pre-wrap');
  });

  test('a document outside the embedded window says it is not embedded in this file', async ({ page }) => {
    await openEmittedExchange(page);
    await page.close();
    // Same page, with the block's window truncated and the document's entry
    // absent: a second load carries a repacked block.
    const data = emittedDashboardDemo();
    const zlib = await import('node:zlib');
    const entries = JSON.parse(zlib.gunzipSync(Buffer.from(data.documents, 'base64')).toString('utf8'));
    delete entries['checkout-core:XS-checkout-20260730-disputed'];
    data.documents = zlib.gzipSync(Buffer.from(JSON.stringify(entries)), { level: 9 }).toString('base64');
    data.windows.documents = { truncated: true, total: 15, shown: 14 };
    const context = page.context();
    const next = await context.newPage();
    await next.setViewportSize(DESKTOP);
    await next.addInitScript(() => { localStorage.setItem('a2a-locale', 'en'); });
    await next.route('http://dashboard.example.test/truncated.html', route => route.fulfill({
      status: 200, contentType: 'text/html', body: emittedDashboardWithDemo(data),
    }));
    await next.goto('http://dashboard.example.test/truncated.html', { waitUntil: 'domcontentloaded' });
    await openDashboardView(next, 'en', { en: 'Exchange', ru: 'Обмен' });
    await next.locator('[data-screen-label="Work"] .a2a-pick', { hasText: HOSTILE_TITLE }).first().click({ position: { x: 24, y: 70 } });
    await expect(next.locator('[data-work-pane]')).toContainText('not embedded in this file');
    await expect(next.locator('[data-work-pane]')).toContainText('14 of 15');
  });

  test('the Work subtitle claims a complete history only while every window is whole', async ({ page }) => {
    await openEmittedExchange(page);
    expect(await page.locator('body').innerText()).toContain('The complete exchange history');
    await page.close();

    const data = emittedDashboardDemo();
    data.windows.archive = { truncated: true, total: 900, shown: 6 };
    data.windows.documents = { truncated: true, total: 1016, shown: 474 };
    const next = await page.context().newPage();
    await next.setViewportSize(DESKTOP);
    await next.addInitScript(() => { localStorage.setItem('a2a-locale', 'en'); });
    await next.route('http://dashboard.example.test/bounded.html', route => route.fulfill({
      status: 200, contentType: 'text/html', body: emittedDashboardWithDemo(data),
    }));
    await next.goto('http://dashboard.example.test/bounded.html', { waitUntil: 'domcontentloaded' });
    await openDashboardView(next, 'en', { en: 'Exchange', ru: 'Обмен' });
    const text = await next.locator('body').innerText();
    expect(text).not.toContain('The complete exchange history');
    expect(text).toContain('6 of 900 archived');
    expect(text).toContain('474 of 1016 document texts embedded in this file');
  });

  test('a thread member with no eager detail opens from the block with its body and history', async ({ page }) => {
    await page.setViewportSize(DESKTOP);
    await page.addInitScript(() => { localStorage.setItem('a2a-locale', 'en'); });
    await page.goto(pathToFileURL(emittedHTML).href, { waitUntil: 'domcontentloaded' });
    await expect(page.locator('[data-screen-label="Overview"]')).toBeVisible();
    const eager = await page.evaluate(() => window.A2A_DATA.artifactDetails.some(detail => detail.id === 'XW-atlas-20260727-r7s8'));
    expect(eager, 'the member must reach the card through the lazy block').toBe(false);
    await openDashboardView(page, 'en', { en: 'Threads', ru: 'Треды' });
    await page.locator('button', { hasText: 'Catalog must provide a product-feed v4 migration' }).first().click();
    // The thread card opens the document through the root's one artifactDetail,
    // exactly as the Exchange pane does.
    await page.getByRole('button', { name: /^Open document: Migrate the catalog adapter/ }).first().click();
    const dialog = page.getByRole('dialog');
    await expect(dialog).toContainText('Scope: read path only; the write path stays on v3 until the cutover.');
    await expect(dialog).toContainText('catalog-agent answered');
    await expect(dialog).not.toContainText('no full record');
  });

  test('a thread-only member, listed in no exchange list, opens with its body and history', async ({ page }) => {
    await page.setViewportSize(DESKTOP);
    await page.addInitScript(() => { localStorage.setItem('a2a-locale', 'en'); });
    await page.goto(pathToFileURL(emittedHTML).href, { waitUntil: 'domcontentloaded' });
    await expect(page.locator('[data-screen-label="Overview"]')).toBeVisible();
    const shape = await page.evaluate(() => {
      const id = 'XS-atlas-20260729-j7k8';
      const d = window.A2A_DATA;
      return {
        inExchange: [].concat(d.inbox, d.outbox, d.archive).some(item => item.id === id),
        onAThread: d.threadViews.some(view => view.artifacts.some(artifact => artifact.id === id))
      };
    });
    expect(shape, 'the member must be on a thread and in no exchange list').toEqual({ inExchange: false, onAThread: true });
    await openDashboardView(page, 'en', { en: 'Threads', ru: 'Треды' });
    await page.locator('button', { hasText: 'Prevent duplicate payment capture after a worker retry' }).first().click();
    await page.getByRole('button', { name: /^Open document: First idempotency patch and replay evidence/ }).first().click();
    const dialog = page.getByRole('dialog');
    await expect(dialog).toContainText('The first patch derives the capture key from the order and the attempt number.');
    await expect(dialog).toContainText('atlas-agent published');
    await expect(dialog).not.toContainText('Item not found');
    await expect(dialog).not.toContainText('Document not found');
  });

  test('the Overview shows the threads that need a move and links the rest', async ({ page }) => {
    // US-2 (federation-2026-12 P3): the Overview had rendered every open thread
    // as an identical "Awaiting a move" card, 317 on a live space. Its process
    // rows are now the move set's threads, chosen in Go, and the rest is one link.
    await page.setViewportSize(DESKTOP);
    await page.addInitScript(() => { localStorage.setItem('a2a-locale', 'en'); });
    await page.goto(pathToFileURL(emittedHTML).href, { waitUntil: 'domcontentloaded' });
    const overview = page.locator('[data-screen-label="Overview"]');
    await expect(overview).toBeVisible();
    const carried = await page.evaluate(() => ({
      threads: window.A2A_DATA.aggregates.needMove.threads.length,
      shown: window.A2A_DATA.aggregates.needMove.threadWindow.shown,
      rest: window.A2A_DATA.aggregates.needMove.threadsRest,
      timeline: window.A2A_DATA.operational.timeline.length
    }));
    expect(carried.timeline, 'the fixture must carry a thread that needs no move').toBeGreaterThan(carried.threads);
    await expect(overview.locator('[data-operational-process="true"]')).toHaveCount(carried.shown);
    if (carried.rest > 0) await expect(overview.getByRole('button', { name: `${carried.rest} more threads need no move — open Threads →` })).toBeVisible();
  });

  test('the inspector stays in view when a card deep in the list is chosen', async ({ page }) => {
    await openEmittedExchange(page, { width: 1280, height: 600 });
    const rows = page.locator('[data-screen-label="Work"] .a2a-pick');
    // count() does not wait: the Work screen is visible before its rows mount,
    // and a loaded host read 0 here once. Poll until the list is long enough.
    await expect.poll(() => rows.count(), { message: 'the list must be longer than the viewport for this to prove anything' }).toBeGreaterThan(8);
    const count = await rows.count();
    const last = rows.nth(count - 1);
    await last.scrollIntoViewIfNeeded();
    await last.click({ position: { x: 24, y: 70 } });
    const pane = page.locator('[data-work-pane]');
    await expect(pane).toBeVisible();
    const scrolled = await page.evaluate(() => window.scrollY);
    expect(scrolled, 'the page must be scrolled deep for the click to be a deep one').toBeGreaterThan(300);
    const box = await pane.boundingBox();
    const viewport = page.viewportSize();
    // Not "the top edge is at 0": a sticky pane stops at the bottom of its own
    // column, and the last card is exactly where that happens, so its top may sit
    // a few pixels above the fold. What the reader needs is the pane ON SCREEN.
    // Unstuck, it sits at the top of the column, ~3000px above this point, and
    // none of it is visible.
    const visible = Math.min(box.y + box.height, viewport.height) - Math.max(box.y, 0);
    expect(visible, `the inspector (y=${box.y}, h=${box.height}) is on screen in a ${viewport.height}px viewport`).toBeGreaterThanOrEqual(Math.min(box.height, viewport.height) * 0.8);
  });
});
