import { text } from 'node:stream/consumers';
import { chromium } from 'playwright-core';

const endpoint = process.env.BROWSER_CDP_URL;
if (!endpoint || process.stdin.isTTY) {
  console.error('Set BROWSER_CDP_URL and pipe a fresh qURL link to stdin.');
  process.exit(1);
}

const link = (await text(process.stdin)).trim();
if (!URL.canParse(link) || new URL(link).protocol !== 'https:' || !new URL(link).hash) {
  console.error('Expected the complete HTTPS opener link, including its fragment.');
  process.exit(1);
}

let browser;
let stage = 'connect to the Chromium session';
try {
  browser = await chromium.connectOverCDP(endpoint, { timeout: 30_000 });
  stage = 'open a tab in the existing session';
  const [context] = browser.contexts();
  const page = await context.newPage();
  page.setDefaultTimeout(60_000);
  stage = 'open the link and find the review page';
  await page.goto(link, { waitUntil: 'domcontentloaded' });
  await page.getByRole('link', { name: 'Confirm the review', exact: true }).click();
  stage = 'confirm the second page loaded';
  await page.getByRole('heading', { name: 'Review confirmed', exact: true }).waitFor();
  console.log('Review confirmed in the remote browser.');
} catch {
  // Playwright errors can include the CDP credential or the single-use link.
  console.error(`Could not ${stage}. Check the session and retry with a fresh link.`);
  process.exitCode = 1;
} finally {
  await browser?.close();
}
