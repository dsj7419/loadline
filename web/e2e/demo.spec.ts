import type { Page } from '@playwright/test';
import { expect, signIn, test } from './fixtures';
import { makeComputer, type Computer } from './program';

let computer: Computer;

test.beforeEach(async () => {
  // Without LOADLINE_BIN it compiles the program first.
  test.setTimeout(180_000);
  computer = await makeComputer();
});

test.afterEach(async () => {
  await computer.remove();
});

// Sessions of the real server, one at work and one that has ended.
const working = '5e1f0c3a';
const ended = 'b2d94e07';

const live = (page: Page) => page.getByRole('banner').getByRole('status');
const row = (page: Page, name: string) => page.getByRole('button', { name: new RegExp(`^(?!Dismiss|Restore).* ${name} `) });
const notifications = (page: Page) => page.getByRole('button', { name: 'Notifications' });
const dismissed = (page: Page) => page.getByRole('region', { name: 'Sessions' }).getByRole('status');
const kept = (page: Page) => page.evaluate(() => JSON.stringify(Object.entries(localStorage).sort()));

// Collects every title page has from here on, and which of names it holds at
// any moment, however short: an observer runs before the browser paints.
async function watchFor(page: Page, ...names: string[]): Promise<() => Promise<readonly string[]>> {
  await page.evaluate((watched) => {
    const seen = new Set<string>();
    Object.assign(window, { seen });
    new MutationObserver(() => {
      seen.add(document.title);
      for (const name of watched) {
        if (document.body.textContent?.includes(name)) {
          seen.add(name);
        }
      }
    }).observe(document, { childList: true, characterData: true, subtree: true });
  }, names);
  return () =>
    page.evaluate(() => {
      const seen: unknown = Reflect.get(window, 'seen');
      return seen instanceof Set ? [...seen].map(String).sort() : [];
    });
}

test('a page keeps to the server or the demo it began with, and a demo to itself', async ({ context, page }) => {
  await context.grantPermissions(['notifications'], { origin: computer.origin });
  await computer.start('server');
  await computer.hook(working, 'UserPromptSubmit');
  await computer.hook(ended, 'UserPromptSubmit');
  await computer.hook(ended, 'SessionEnd');
  await signIn(page, computer.loadlineHome, computer.origin);
  await expect(live(page)).toHaveText('Live');
  await expect(row(page, working)).toBeVisible();
  await page.getByRole('button', { name: `Dismiss ${ended}` }).click();
  await notifications(page).click();
  await expect(notifications(page)).toHaveAttribute('aria-pressed', 'true');
  const choices = await kept(page);
  const onPage = await watchFor(page, working, 'copper-lantern');

  // A demo takes the server's place.
  await computer.stop();
  await computer.start('demo');
  await expect(page.getByRole('alert')).toHaveText(
    "A demo runs in the Loadline server's place. End it to get your sessions back, or reload to see it.",
  );
  await expect(live(page)).toHaveText('Not updating');
  await expect(row(page, working)).toBeVisible();

  // The demo in a window of its own, in the same browser.
  const demo = await context.newPage();
  await demo.goto(computer.origin);
  await expect(live(demo)).toHaveText('Demo');
  await expect(row(demo, 'copper-lantern')).toBeVisible();
  await expect(notifications(demo)).toHaveAttribute('aria-pressed', 'false');
  await demo.getByRole('button', { name: 'Dismiss release-notes' }).click();
  await expect(dismissed(demo)).toHaveText('1 dismissed');
  await notifications(demo).click();
  await expect(notifications(demo)).toHaveAttribute('aria-pressed', 'true');
  expect(await kept(demo)).toBe(choices);
  const title = await demo.title();
  const inDemo = await watchFor(demo, 'copper-lantern', working);

  // The server is back.
  await computer.stop();
  await computer.start('server');
  await expect(demo.getByRole('alert')).toHaveText(
    'The demo has ended, and your own Loadline server runs now. Reload to see your sessions.',
  );
  await expect(live(demo)).toHaveText('Demo · Not updating');
  await expect(row(demo, 'copper-lantern')).toBeVisible();

  // The page that began with it goes on by itself.
  await expect(live(page)).toHaveText('Live');
  await expect(page.getByRole('alert')).toHaveCount(0);
  await expect(dismissed(page)).toHaveText('1 dismissed');
  expect(await onPage()).toEqual([working, 'Loadline', 'Not updating · Loadline']);
  expect(await inDemo()).toEqual([title, 'Not updating · Loadline', 'copper-lantern']);

  // A reload brings the other one, with what the browser kept for it.
  await demo.getByRole('button', { name: 'Reload' }).click();
  await expect(live(demo)).toHaveText('Live');
  await expect(row(demo, 'copper-lantern')).toHaveCount(0);
  await expect(dismissed(demo)).toHaveText('1 dismissed');
  await expect(notifications(demo)).toHaveAttribute('aria-pressed', 'true');
  expect(await kept(demo)).toBe(choices);
});
