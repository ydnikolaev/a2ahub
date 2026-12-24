import { existsSync } from 'node:fs';

// Which browser the Lighthouse audit launches. CHROME wins: `devkit browser run`
// sets it to the host's pinned headless shell. Without it, Playwright's pinned
// Chromium, as in CI. A missing file is refused here, before any launch, where
// chrome-launcher would die with a bare `spawn … ENOENT`.
export function pickBrowser({ env, fallback, exists = existsSync }) {
  const path = env.CHROME || fallback;
  const source = env.CHROME ? 'CHROME' : "Playwright's pinned Chromium";
  if (!exists(path)) {
    throw new Error(
      `UNMEASURED — no browser at ${path} (from ${source}), so nothing was audited; run `
      + '`devkit browser run --timeout 1800 -- npm --prefix web run check:quality:host`.',
    );
  }
  return { path, source };
}
