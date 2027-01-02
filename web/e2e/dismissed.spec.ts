import { expect, test } from '@playwright/test';
import { sessionOf, viewWith } from '../test/fixtures';
import { startScriptedServer } from './scripted';

// Failed an hour and a half before the view, so it is in the last group.
const failed = { state: 'error', stateAt: '2026-11-21T16:30:00Z' };
const exited = { kind: 'background', exited: true, pid: 0 };
const view = viewWith(
  sessionOf({ id: 's1', name: 'harbor-api' }),
  sessionOf({ id: 's2', name: 'dependency-audit', state: 'parked', ...exited }),
  sessionOf({ id: 's3', name: 'release-notes', ...failed, ...exited }),
);

test('a dismissed session stays hidden after a reload, and Show brings it back', async ({ page }) => {
  const server = await startScriptedServer(view);
  try {
    await page.goto(server.url);
    const sessions = page.getByRole('region', { name: 'Sessions' });
    const row = page.getByRole('button', { name: 'Error release-notes Main' });
    const footer = sessions.getByRole('status');
    await expect(row).toBeVisible();

    await page.getByRole('button', { name: 'Dismiss release-notes' }).focus();
    await page.keyboard.press('Enter');
    await expect(row).toBeHidden();
    await expect(footer).toHaveText('1 dismissed');
    await expect(sessions.getByRole('listitem')).toHaveCount(2);
    // It was the last of the list, so focus goes to the one before it.
    await expect(page.getByRole('button', { name: 'Parked dependency-audit Main' })).toBeFocused();

    await page.reload();
    await expect(footer).toHaveText('1 dismissed');
    await expect(row).toBeHidden();

    await page.getByRole('button', { name: 'Show dismissed sessions' }).click();
    await expect(row).toBeVisible();
    await page.getByRole('button', { name: 'Restore release-notes' }).focus();
    await page.keyboard.press('Enter');
    await expect(row).toBeFocused();
    await expect(footer).toHaveText('');
    await expect(sessions.getByRole('listitem')).toHaveCount(3);

    await page.reload();
    await expect(row).toBeVisible();
    await expect(footer).toHaveText('');
  } finally {
    await server.close();
  }
});
