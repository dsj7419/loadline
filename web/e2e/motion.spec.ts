import type { Page } from '@playwright/test';
import { expect, test } from './fixtures';

// What moves on the page: a new prompt flashes its row, the details panel
// slides in, and gauges grow.
async function motion(page: Page): Promise<{ highlight: string; panel: string; gauge: string }> {
  const highlight = await flashAnimation(page);
  await page.getByRole('button', { name: /copper-lantern/ }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  return {
    highlight,
    panel: await dialog.evaluate((node) => getComputedStyle(node).animationName),
    gauge: await page
      .getByRole('meter')
      .first()
      .locator('span')
      .first()
      .evaluate((node) => getComputedStyle(node).transitionDuration),
  };
}

// The animation a row runs when a new prompt arrives, read off the waiting row
// with the class a new prompt would add.
async function flashAnimation(page: Page): Promise<string> {
  return page.evaluate(() => {
    const button = [...document.querySelectorAll('button')].find((element) => /copper-lantern/.test(element.textContent ?? ''));
    const row = button?.closest('li');
    if (row === null || row === undefined) {
      throw new Error('the waiting row is not on the page');
    }
    row.classList.add('waiting-changed');
    const name = getComputedStyle(row).animationName;
    row.classList.remove('waiting-changed');
    return name;
  });
}

test.describe('with reduced motion', () => {
  test.use({ reducedMotion: 'reduce' });

  test('nothing animates or transitions', async ({ dashboard: page }) => {
    expect(await motion(page)).toEqual({ highlight: 'none', panel: 'none', gauge: '0s' });
  });
});

test.describe('without a motion preference', () => {
  test.use({ reducedMotion: 'no-preference' });

  // The control: the motion the reduced setting turns off is there to begin with.
  test('the panel slides in and gauges grow', async ({ dashboard: page }) => {
    expect(await motion(page)).toEqual({ highlight: 'waiting-flash', panel: 'sheet-in', gauge: '0.4s' });
  });
});
