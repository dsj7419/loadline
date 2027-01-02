import { expect, test, type Page } from '@playwright/test';
import type { View } from '../src/api/types';
import { alertOf, sessionOf, viewOf } from '../test/fixtures';
import { startScriptedServer, type ScriptedServer } from './scripted';

const sessionCount = 40;
const started = Date.parse('2026-11-21T17:00:00Z');

// The session whose row has the focus: more than a screen from either end of
// the page.
const target = 's15';

type Change = {
  /** The states of the sessions that are not idle. */
  readonly states?: Readonly<Record<string, string>>;
  /** A session that is not listed. */
  readonly without?: string;
  readonly alerts?: readonly unknown[];
  readonly costUSD?: number;
};

// s1 is the newest session, so each group lists s1, s2, s3 and so on.
function viewWith({ states = {}, without, alerts = [], costUSD = 1 }: Change = {}): View {
  const ids = Array.from({ length: sessionCount }, (_, index) => `s${index + 1}`);
  const sessions = ids.map((id, age) =>
    sessionOf({ id, name: id, costUSD, state: states[id] ?? 'idle', startedAt: new Date(started - age * 60_000).toISOString() }),
  );
  return viewOf({ alerts, sessions: sessions.filter(({ id }) => id !== without) });
}

const needsYou: Change = { states: { [target]: 'needs_you' } };

let server: ScriptedServer;

test.use({ viewport: { width: 1280, height: 800 } });

test.beforeEach(async ({ page }) => {
  server = await startScriptedServer(viewWith());
  await page.goto(server.url);
  await expect(rowOf(page, 's1')).toBeVisible();
});

test.afterEach(async () => {
  await server.close();
});

const rowOf = (page: Page, id: string) => page.locator(`button[data-session="${id}"]`);

async function tabTo(page: Page, id: string): Promise<void> {
  const reached = async () => rowOf(page, id).evaluate((button) => button === document.activeElement);
  for (let presses = 0; presses < 2 * sessionCount && !(await reached()); presses += 1) {
    await page.keyboard.press('Tab');
  }
  await expect(rowOf(page, id)).toBeFocused();
  await nextFrame(page);
}

// The browser tells the page with the next frame that it has scrolled.
async function nextFrame(page: Page): Promise<void> {
  await page.evaluate(async () => {
    for (let frames = 0; frames < 2; frames += 1) {
      await new Promise((resolve) => requestAnimationFrame(resolve));
    }
  });
}

// Sends the change and waits until the target stands in the group.
async function regroup(page: Page, change: Change, group: 'needs_you' | 'idle'): Promise<void> {
  server.send(viewWith(change));
  await expect(page.locator(`.group-${group}`).locator(rowOf(page, target))).toBeAttached();
}

// How far the focus ring is from the upper and the lower edge of what can be
// seen: less than 0 for one that is cut off or out of sight.
async function ring(page: Page): Promise<{ readonly above: number; readonly below: number }> {
  return page.evaluate(() => {
    const focused = document.activeElement ?? document.body;
    const row = focused.closest('li');
    const box = (row ?? focused).getBoundingClientRect();
    // A row's ring lies within the row. Any other is 2 px wide, and 2 px away.
    const around = row === null ? 4 : 0;
    const notice = document.querySelector('.main > .notice:not(.notice-quiet)');
    const edge = Math.max(0, notice?.getBoundingClientRect().bottom ?? 0);
    return { above: Math.round(box.top - around - edge), below: Math.round(window.innerHeight - box.bottom - around) };
  });
}

type Seen = { readonly scrollY: number; readonly firstRow: string; readonly top: number };

async function seen(page: Page): Promise<Seen> {
  return page.evaluate(() => {
    const rows = [...document.querySelectorAll<HTMLElement>('button[data-session]')].map((button) => ({
      id: button.dataset['session'] ?? '',
      top: (button.closest('li') ?? button).getBoundingClientRect().top,
    }));
    const first = rows.find(({ top }) => top >= 0);
    return { scrollY: window.scrollY, firstRow: first?.id ?? '', top: first?.top ?? 0 };
  });
}

// Runs act and expects the page not to scroll, or only as the browser does to
// keep the rows that can be seen where they are.
async function expectToStay(page: Page, act: () => Promise<void>): Promise<void> {
  const before = await seen(page);
  await act();
  await nextFrame(page);
  const after = await seen(page);
  if (after.scrollY !== before.scrollY) {
    expect(after.firstRow).toBe(before.firstRow);
    expect(Math.abs(after.top - before.top)).toBeLessThanOrEqual(1);
  }
}

// Scrolls by that much, or as far as the page goes, and waits until it has.
async function wheel(page: Page, by: number): Promise<void> {
  const from = (await seen(page)).scrollY;
  await page.mouse.move(180, 400);
  await page.mouse.wheel(0, by);
  const end = await page.evaluate(() => document.documentElement.scrollHeight - window.innerHeight);
  await expect.poll(async () => Math.round((await seen(page)).scrollY)).toBe(Math.round(Math.min(end, Math.max(0, from + by))));
  await nextFrame(page);
}

for (const width of [1280, 360]) {
  test.describe(`at ${width} px`, () => {
    test.use({ viewport: { width, height: 800 } });

    for (const reducedMotion of ['reduce', 'no-preference'] as const) {
      test.describe(`with a motion preference of ${reducedMotion}`, () => {
        test.use({ reducedMotion });

        test('the page goes to the focused row in its new group at once, and no further than it takes', async ({ page }) => {
          await tabTo(page, target);

          await regroup(page, needsYou, 'needs_you');
          await expect(rowOf(page, target)).toBeFocused();
          expect((await ring(page)).above).toBeCloseTo(0);
          await nextFrame(page);

          await regroup(page, {}, 'idle');
          await expect(rowOf(page, target)).toBeFocused();
          expect((await ring(page)).below).toBeCloseTo(0);
        });
      });
    }

    for (const [end, by] of [
      ['top', -20_000],
      ['bottom', 20_000],
    ] as const) {
      test(`the page stays for a user who has scrolled from the focused row to the ${end}`, async ({ page }) => {
        await tabTo(page, target);
        await wheel(page, by);
        await expectToStay(page, async () => regroup(page, needsYou, 'needs_you'));
        await expectToStay(page, async () => regroup(page, {}, 'idle'));
      });
    }

    test('the page stays when the row has the focus from a click', async ({ page }) => {
      await rowOf(page, target).click();
      await page.getByRole('dialog').getByRole('button', { name: /close/i }).click();
      await expect(rowOf(page, target)).toBeFocused();
      await nextFrame(page);
      await expectToStay(page, async () => regroup(page, needsYou, 'needs_you'));
    });

    test('the page shows the heading that takes the focus of a session that is gone', async ({ page }) => {
      await tabTo(page, target);
      server.send(viewWith({ without: target }));
      await expect(page.getByRole('heading', { name: 'Sessions' })).toBeFocused();
      expect((await ring(page)).above).toBeCloseTo(0);
    });

    test('the page shows the whole row below a notice', async ({ page }) => {
      await tabTo(page, target);
      await regroup(page, needsYou, 'needs_you');
      await nextFrame(page);
      server.send({ ...viewOf(), sessions: {} });
      await expect(page.getByRole('alert')).toBeVisible();
      await expect(rowOf(page, target)).toBeFocused();
      const { above, below } = await ring(page);
      expect(above).toBeGreaterThanOrEqual(0);
      expect(below).toBeGreaterThanOrEqual(0);
    });

    test('the page follows to where the row ends up after quick changes', async ({ page }) => {
      await tabTo(page, target);
      for (let times = 0; times < 3; times += 1) {
        server.send(viewWith(needsYou));
        server.send(viewWith());
      }
      await regroup(page, needsYou, 'needs_you');
      await nextFrame(page);
      const { above, below } = await ring(page);
      expect(above).toBeGreaterThanOrEqual(0);
      expect(below).toBeGreaterThanOrEqual(0);
    });
  });
}

test.describe('on a narrow page', () => {
  test.use({ viewport: { width: 360, height: 800 } });

  test('the page follows a row that Tab has left cut off at the edge', async ({ page }) => {
    const id = 's16';
    await tabTo(page, id);
    expect((await ring(page)).below).toBeLessThan(0);

    server.send(viewWith({ states: { [id]: 'needs_you' } }));
    await expect(page.locator('.group-needs_you').locator(rowOf(page, id))).toBeFocused();
    expect((await ring(page)).above).toBeCloseTo(0);
  });
});

test('the page shows the whole of a row that an alert above it pushes over the edge', async ({ page }) => {
  const inSight = async (id: string) =>
    rowOf(page, id).evaluate((row) => (row.closest('li') ?? row).getBoundingClientRect().bottom <= window.innerHeight);
  let last = 1;
  while (await inSight(`s${last + 1}`)) {
    last += 1;
  }
  await tabTo(page, `s${last}`);
  expect((await seen(page)).scrollY).toBe(0);

  server.send(viewWith({ alerts: [alertOf({ kind: 'weekly_threshold', session: '', message: 'Main is at 93% of its weekly limit' })] }));
  await expect(page.getByRole('region', { name: 'Alerts' })).toBeVisible();
  await expect(rowOf(page, `s${last}`)).toBeFocused();
  expect((await ring(page)).below).toBeCloseTo(0);
});

test('the page stays as views come for a user who has left the row half out of sight', async ({ page }) => {
  await tabTo(page, target);
  await wheel(page, (await ring(page)).above + 40);
  expect((await ring(page)).above).toBeLessThan(0);

  await expectToStay(page, async () => {
    server.send(viewWith({ costUSD: 2 }));
    await expect(page.getByText('$2.00').first()).toBeAttached();
  });
});

test('the page follows again for a user who has come back to the focused row', async ({ page }) => {
  await tabTo(page, target);
  await wheel(page, -20_000);
  await page.keyboard.press('Tab');
  await page.keyboard.press('Shift+Tab');
  await expect(rowOf(page, target)).toBeFocused();
  await nextFrame(page);

  await regroup(page, needsYou, 'needs_you');
  expect((await ring(page)).above).toBeCloseTo(0);
});

// The browser shows a ring in the active window alone, and the user answers a
// session in the terminal.
test('the page follows while another window is the active one', async ({ page, context }) => {
  await tabTo(page, target);
  const cdp = await context.newCDPSession(page);
  await cdp.send('Emulation.setFocusEmulationEnabled', { enabled: false });
  const terminal = await context.newPage();
  await terminal.bringToFront();
  await expect.poll(async () => page.evaluate(() => document.hasFocus())).toBe(false);

  await regroup(page, needsYou, 'needs_you');
  await regroup(page, {}, 'idle');
  await regroup(page, needsYou, 'needs_you');

  await page.bringToFront();
  await expect.poll(async () => page.evaluate(() => document.hasFocus())).toBe(true);
  await expect(rowOf(page, target)).toBeFocused();
  expect((await ring(page)).above).toBeCloseTo(0);
});
