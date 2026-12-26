import { expect, test, type Locator } from '@playwright/test';
import { accountOf, modelOf, sessionOf, viewOf } from '../test/fixtures';
import { startScriptedServer } from './scripted';

const view = viewOf({ accounts: [accountOf()], sessions: [sessionOf({ name: 'harbor-api' })] });

test('a page left open says so when a new server sends what it cannot read, and its button brings a working page', async ({ page }) => {
  const old = await startScriptedServer(view, { version: '0.2.0' });
  await page.goto(old.url);
  const link = page.locator('.link');
  const session = page.getByRole('button', { name: /harbor-api/ });
  await expect(link).toHaveText('Live');
  await expect(session).toBeVisible();
  await old.close();

  // The new server takes the old one's port, and lists sessions by their ID.
  const upgraded = await startScriptedServer(
    { ...view, sessions: { 'session-1': view.sessions[0] } },
    { port: old.port, version: '0.3.0' },
  );
  try {
    const notice = page.getByRole('alert');
    await expect(notice).toHaveText('This page is from another version than the Loadline server. Reload to see live data.');
    await expect(link).toHaveText('Not updating');
    await expect(page).toHaveTitle('Not updating · Loadline');
    await expect(session).toBeVisible();

    // The page the new server serves is this same build, so it gets a view
    // that this build can read, as a new page would.
    upgraded.sendNext(viewOf({ accounts: [accountOf()], sessions: [sessionOf({ name: 'copper-lantern' })] }));
    await page.getByRole('button', { name: 'Reload' }).click();
    await expect(page.getByRole('button', { name: /copper-lantern/ })).toBeVisible();
    await expect(link).toHaveText('Live');
    await expect(notice).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Reload' })).toHaveCount(0);
    await expect(page).toHaveTitle('Loadline');
  } finally {
    await upgraded.close();
  }
});

// Whether element is what a click on its middle would hit, not something that lies over it.
async function uncovered(element: Locator): Promise<boolean> {
  return element.evaluate((node) => {
    const box = node.getBoundingClientRect();
    const hit = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
    return hit !== null && node.contains(hit);
  });
}

test('the notice stays in sight as the page scrolls, and hides nothing that has focus', async ({ page }) => {
  const names = Array.from({ length: 12 }, (_, index) => `session-${index + 1}`);
  const server = await startScriptedServer(viewOf({ sessions: names.map((name) => sessionOf({ id: name, name })) }));
  try {
    await page.setViewportSize({ width: 360, height: 640 });
    await page.goto(server.url);
    const rows = page.locator('button[data-session]');
    await expect(rows).toHaveCount(names.length);

    server.send({ ...viewOf(), sessions: {} });
    const notice = page.getByRole('alert');
    await rows.last().focus();
    for (let row = names.length - 1; row >= 0; row -= 1) {
      while (!(await rows.nth(row).evaluate((node) => node === document.activeElement))) {
        await page.keyboard.press('Shift+Tab');
      }
      expect(await uncovered(rows.nth(row))).toBe(true);
      expect(await uncovered(notice)).toBe(true);
    }
  } finally {
    await server.close();
  }
});

test('the open details of a session say so too, however far they are scrolled, and keep the keyboard', async ({ page }) => {
  const session = sessionOf({
    name: 'harbor-api',
    models: [modelOf()],
    timeline: Array.from({ length: 40 }, (_, minute) => ({
      at: `2026-11-21T17:${String(minute).padStart(2, '0')}:00Z`,
      state: minute % 2 === 0 ? 'working' : 'idle',
      reason: '',
    })),
  });
  const server = await startScriptedServer(viewOf({ sessions: [session] }));
  try {
    await page.setViewportSize({ width: 360, height: 640 });
    await page.goto(server.url);
    await page.getByRole('button', { name: /harbor-api/ }).click();
    const details = page.getByRole('dialog', { name: 'harbor-api' });
    const close = details.getByRole('button', { name: /close/i });
    const table = details.getByRole('region', { name: 'Usage by model' });
    await expect(close).toBeFocused();
    await details.evaluate((node) => node.scrollTo(0, node.scrollHeight));

    server.send({ ...viewOf(), sessions: {} });
    const notice = page.getByRole('alert');
    await expect(notice).toHaveText('The Loadline server sent something this page cannot read.');
    await expect(notice).toBeInViewport({ ratio: 1 });
    expect(await uncovered(notice)).toBe(true);
    await expect(close).toBeFocused();

    // The notice stays put at the top, and must not hide what has focus.
    const reload = details.getByRole('button', { name: 'Reload' });
    for (const [key, next] of [
      ['Shift+Tab', reload],
      ['Shift+Tab', table],
      ['Shift+Tab', close],
      ['Tab', table],
      ['Tab', reload],
      ['Tab', close],
    ] as const) {
      await page.keyboard.press(key);
      await expect(next).toBeFocused();
      expect(await uncovered(next)).toBe(true);
    }

    await page.keyboard.press('Escape');
    await expect(details).toHaveCount(0);
    await expect(page.getByRole('main').getByRole('alert')).toHaveCount(1);
  } finally {
    await server.close();
  }
});
