import type { Locator, Page } from '@playwright/test';
import type { SessionView, View } from '../src/api/types';
import { accountOf, sessionOf, viewOf, viewWith } from '../test/fixtures';
import { expect, test } from './fixtures';
import { startScriptedServer, type ScriptedServer } from './scripted';

// The narrowest width the page supports.
test.use({ viewport: { width: 360, height: 800 } });

// How far the element scrolls sideways: what overflows it, or 0.
async function sidewaysOverflow(element: Locator): Promise<number> {
  return element.evaluate((node) => Math.max(0, node.scrollWidth - node.clientWidth));
}

// The width that the element shows, and the width that all of its text needs.
async function widthOf(element: Locator): Promise<{ readonly shown: number; readonly needed: number }> {
  return element.evaluate((node) => ({ shown: node.clientWidth, needed: node.scrollWidth }));
}

async function heightOf(element: Locator): Promise<number> {
  return element.evaluate((node) => node.getBoundingClientRect().height);
}

function page360(page: Page): Locator {
  return page.locator(':root');
}

test.describe('long text and large amounts', () => {
  let server: ScriptedServer;

  test.beforeEach(async () => {
    const oneLongWord = 'prompt_input_exit_after_the_terminal_window_was_closed_by_the_operating_system';
    server = await startScriptedServer(
      viewOf({
        historyOff: true,
        accounts: [
          accountOf({
            // The page's clock is real, so the window resets far ahead.
            sevenDay: {
              usedPct: 1000,
              resetsAt: '2099-01-01T00:00:00Z',
              observedAt: '2026-11-21T18:00:00Z',
              projection: { ratePerHour: 1e300, atReset: 100, eta: '2098-12-31T00:00:00Z', runsOutBeforeReset: true },
              pace: 1e300,
            },
            credits: {
              balanceUSD: 1e21,
              spentUSD: 1e300,
              remainingUSD: 0,
              days: 30,
              onCreditsSince: '2026-11-21T17:40:00Z',
              active: true,
              source: 'estimate',
            },
          }),
          accountOf({
            dir: 'C:/Users/example/.claude-work',
            label: 'API',
            auth: 'api_key',
            spendTodayUSD: 1e21,
            spendWeekUSD: 1e300,
            spendMonthUSD: 1e300,
            budgetUSD: 1e21,
          }),
        ],
        sessions: [
          sessionOf({
            name: 'harbor-api',
            state: 'ended',
            costUSD: 1e21,
            timeline: [
              { at: '2026-11-21T17:00:00Z', state: 'working', reason: '' },
              { at: '2026-11-21T17:58:00Z', state: 'ended', reason: oneLongWord },
            ],
          }),
          // A waiting session whose tool name and target are each one unbroken,
          // overlong token.
          sessionOf({
            id: 'waiting-long',
            name: 'copper-lantern',
            state: 'needs_you',
            waitReason: 'permission prompt',
            waitTool: `mcp__acme__${'extremely_long_subagent_tool_identifier_'.repeat(6)}finally`,
            waitTarget: `…/${'extremely_long_unbroken_target_segment_'.repeat(4)}end`,
            waitSince: '2026-11-21T17:58:48Z',
            stateAt: '2026-11-21T17:58:48Z',
          }),
        ],
      }),
    );
  });

  test.afterEach(async () => {
    await server.close();
  });

  test('never scroll the page or the details sideways at 360 px', async ({ page }) => {
    await page.goto(server.url);
    await expect(page.getByRole('button', { name: /harbor-api/ })).toBeVisible();
    await expect(page.getByText('The history is off.')).toBeVisible();
    expect(await sidewaysOverflow(page360(page))).toBe(0);

    // The overlong tool name and target are cut to one line rather than
    // widening the row.
    const waitingRow = page.getByRole('listitem').filter({ hasText: 'copper-lantern' });
    await expect(waitingRow).toBeVisible();
    expect(await sidewaysOverflow(waitingRow)).toBe(0);
    const card = page.getByRole('article', { name: 'Main', exact: true });
    await expect(card.getByText('×99+')).toBeVisible();
    expect(await sidewaysOverflow(card)).toBe(0);

    await page.getByRole('button', { name: /harbor-api/ }).click();
    const dialog = page.getByRole('dialog');
    await expect(dialog).toBeVisible();
    expect(await sidewaysOverflow(dialog)).toBe(0);
    expect(await sidewaysOverflow(page360(page))).toBe(0);
  });
});

test('the demo never scrolls sideways at 360 px, with or without the details open', async ({ dashboard: page }) => {
  expect(await sidewaysOverflow(page360(page))).toBe(0);

  await page.getByRole('button', { name: /copper-lantern/ }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  expect(await sidewaysOverflow(dialog)).toBe(0);
  expect(await sidewaysOverflow(page360(page))).toBe(0);
});

// A needs-you row can carry both the short form of what it waits on and the
// note that it runs on another account than its project's; the two together
// must not widen the page at its narrowest width.
test('a row with both a waiting prompt and an assignment note fits 360 px', async ({ page }) => {
  const server = await startScriptedServer(
    viewOf({
      sessions: [
        sessionOf({
          name: 'copper-lantern',
          account: 'API',
          assignedAccount: 'Work',
          assignedBy: 'C:/Users/example/projects/copper-lantern',
          mismatch: true,
          state: 'needs_you',
          waitReason: 'permission prompt',
          waitTool: 'Edit',
          waitTarget: '…/copper-lantern/README.md',
          waitSince: '2026-11-21T17:58:48Z',
          stateAt: '2026-11-21T17:58:48Z',
        }),
      ],
    }),
  );
  try {
    await page.goto(server.url);
    const row = page.getByRole('listitem').filter({ hasText: 'copper-lantern' });
    await expect(row).toContainText('Edit …/copper-lantern/README.md');
    await expect(row).toContainText('runs on API; project assigned to Work');
    expect(await sidewaysOverflow(row)).toBe(0);
    expect(await sidewaysOverflow(page360(page))).toBe(0);
  } finally {
    await server.close();
  }
});

// A session's name shares its line with the account's label, and an account's
// label its line with the plan.
test.describe('a name beside a long chip', () => {
  // Room for about ten letters, enough to tell one name from another.
  const readable = 100;
  // config.json takes a label and a plan of up to 32 characters, and W is the
  // widest letter. An account without a label goes by the name in its email
  // address, or by its folder's, and either can be longer.
  const widest = 'W'.repeat(32);
  const folderName = 'W'.repeat(64);
  const ordinary = 'Acme Corporation client work 01';
  const shortName = 'api';
  const usualName = 'copper-lantern';
  const longName = 'copper-lantern-release-notes-and-changelog';
  const names = [shortName, usualName, longName];

  let server: ScriptedServer;

  test.beforeEach(async () => {
    server = await startScriptedServer(viewOf());
  });

  test.afterEach(async () => {
    await server.close();
  });

  async function show(page: Page, view: View): Promise<void> {
    server.send(view);
    await page.goto(server.url);
    await expect(page.getByRole('region', { name: 'Sessions' })).toBeVisible();
    await page.evaluate(async () => {
      await document.fonts.ready;
    });
  }

  function sessionsOn(account: string): SessionView[] {
    return names.map((name) => sessionOf({ id: name, name, account }));
  }

  function rowOf(page: Page, name: string): Locator {
    return page.getByRole('listitem').filter({ has: page.getByText(name, { exact: true }) });
  }

  // At 1000 px, a row's other parts stand beside its name, which leaves the name
  // as little room as at 360 px.
  for (const { what, label, width } of [
    { what: '32 wide letters', label: widest, width: 360 },
    { what: '64 wide letters', label: folderName, width: 360 },
    { what: '31 ordinary characters', label: ordinary, width: 360 },
    { what: '31 ordinary characters', label: ordinary, width: 1000 },
  ]) {
    test(`a session's name stays readable beside an account label of ${what} at ${width} px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 800 });
      await show(page, viewWith(...sessionsOn(label), sessionOf({ id: 'short', name: 'tidewater', account: 'Main' })));
      const usualHeight = await heightOf(rowOf(page, 'tidewater').getByRole('button'));
      for (const name of names) {
        const row = rowOf(page, name);
        const ofName = await widthOf(row.getByText(name, { exact: true }));
        expect(ofName.shown, name).toBeGreaterThanOrEqual(Math.min(ofName.needed, readable));
        const ofLabel = await widthOf(row.getByText(label, { exact: true }));
        expect(ofLabel.shown, `the label beside ${name}`).toBeGreaterThanOrEqual(readable);
        expect(await heightOf(row.getByRole('button')), `the line of ${name}`).toBe(usualHeight);
      }
      // The label takes the room that a short name doesn't need.
      const besideShort = await widthOf(rowOf(page, shortName).getByText(label, { exact: true }));
      const besideUsual = await widthOf(rowOf(page, usualName).getByText(label, { exact: true }));
      expect(besideShort.shown).toBeGreaterThan(besideUsual.shown);
      expect(await sidewaysOverflow(page.locator(':root'))).toBe(0);

      // The details, which a click, a tap or a key opens, hold the whole label.
      await rowOf(page, shortName).getByRole('button').press('Enter');
      const inDetails = page.getByRole('dialog').getByText(label, { exact: true });
      await expect(inDetails).toBeVisible();
      expect(await sidewaysOverflow(inDetails)).toBe(0);
    });
  }

  for (const label of ['Main', 'Acme client projects']) {
    test(`the account label ${label} is whole beside any name, and a name that fits is too`, async ({ page }) => {
      await show(page, viewWith(...sessionsOn(label)));
      for (const name of names) {
        const { shown, needed } = await widthOf(rowOf(page, name).getByText(label, { exact: true }));
        expect(shown, `the label beside ${name}`).toBe(needed);
      }
      for (const name of [shortName, usualName]) {
        const { shown, needed } = await widthOf(rowOf(page, name).getByText(name, { exact: true }));
        expect(shown, name).toBe(needed);
      }
    });
  }

  test("an account's label stays readable beside a long plan", async ({ page }) => {
    const withoutPlan = accountOf({ label: 'Main', plan: '' });
    const accounts = [
      { label: 'Work', plan: widest },
      { label: widest, plan: widest },
      { label: folderName, plan: widest },
      { label: ordinary, plan: 'Enterprise plan for client work' },
    ].map((fields, i) => accountOf({ dir: `C:/Users/example/.claude-${i}`, ...fields }));
    await show(page, viewOf({ accounts: [withoutPlan, ...accounts] }));
    const usualHeight = await heightOf(page.getByRole('article', { name: 'Main', exact: true }));
    for (const { label, plan } of accounts) {
      const card = page.getByRole('article', { name: label, exact: true });
      const ofLabel = await widthOf(card.getByRole('heading', { name: label, exact: true }));
      expect(ofLabel.shown, label).toBeGreaterThanOrEqual(Math.min(ofLabel.needed, readable));
      const ofPlan = await widthOf(card.getByText(plan, { exact: true }).last());
      expect(ofPlan.shown, `the plan beside ${label}`).toBeGreaterThanOrEqual(Math.min(ofPlan.needed, readable));
      expect(await heightOf(card), `the card of ${label}`).toBe(usualHeight);
    }
    expect(await sidewaysOverflow(page360(page))).toBe(0);
  });

  test('a short plan is whole beside a long label', async ({ page }) => {
    await show(page, viewOf({ accounts: [accountOf({ label: widest, plan: 'Max 20x' })] }));
    const { shown, needed } = await widthOf(page.getByText('Max 20x', { exact: true }));
    expect(shown).toBe(needed);
  });

  test('a label and a name that are cut end in an ellipsis', async ({ page }) => {
    await show(page, viewWith(sessionOf({ name: longName, account: widest })));
    for (const text of [widest, longName]) {
      const element = page.getByText(text, { exact: true });
      const cut = await element.screenshot();
      await element.evaluate((node) => {
        node.style.textOverflow = 'clip';
      });
      expect(cut.equals(await element.screenshot()), text).toBe(false);
    }
  });
});
