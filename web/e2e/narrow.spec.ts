import type { Locator, Page } from '@playwright/test';
import { accountOf, sessionOf, viewOf } from '../test/fixtures';
import { expect, test } from './fixtures';
import { startScriptedServer, type ScriptedServer } from './scripted';

// The narrowest width the page supports.
test.use({ viewport: { width: 360, height: 800 } });

// How far the element scrolls sideways: what overflows it, or 0.
async function sidewaysOverflow(element: Locator): Promise<number> {
  return element.evaluate((node) => Math.max(0, node.scrollWidth - node.clientWidth));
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
