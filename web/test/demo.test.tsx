// @vitest-environment jsdom
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { act, cleanup, screen, within } from '@testing-library/preact';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { pageIsDemo } from '../src/model/demo';
import type { StreamStatus } from '../src/model/stream';
import { alertOf, sessionOf, viewOf, viewWith } from './fixtures';
import { fakeNotifications, linkText, renderApp, sessionsRegion } from './render';

// A session whose process has gone, which can be dismissed.
const gone = sessionOf({ id: 'gone', name: 'release-notes', state: 'error', exited: true, pid: 0, stateAt: '2026-11-21T17:50:00Z' });

const dismissedCount = () => within(sessionsRegion()).getByRole('status').textContent;
const kept = () => Object.entries(localStorage).sort();
const notifyButton = () => screen.getByRole('button', { name: /notifications/i });

describe('pageIsDemo', () => {
  afterEach(() => {
    document.head.innerHTML = '';
  });

  it.each([
    ['<meta name="loadline-demo" content="true">', true],
    ['<meta name="loadline-demo" content="">', false],
    ['', false],
  ])('reads what the server filled in: %s', (head, demo) => {
    document.head.innerHTML = head;
    expect(pageIsDemo()).toBe(demo);
  });

  it('is false in the page as it is built', () => {
    const page = readFileSync(join(import.meta.dirname, '..', 'index.html'), 'utf8');
    document.head.innerHTML = page.slice(page.indexOf('<head>') + '<head>'.length, page.indexOf('</head>'));
    expect(document.querySelectorAll('meta[name="loadline-demo"]')).toHaveLength(1);
    expect(pageIsDemo()).toBe(false);
  });
});

describe('a demo', () => {
  it('says that it is one where a real page says that it is live', () => {
    const { send } = renderApp({ demo: true });
    expect(linkText()).toBe('Demo · Connecting');
    send(viewOf());
    expect(linkText()).toBe('Demo');
  });

  it.each<[StreamStatus, string]>([
    ['updated', 'Demo'],
    ['outdated', 'Demo · Not updating'],
    ['unreadable', 'Demo · Not updating'],
    ['replaced', 'Demo · Not updating'],
    ['reconnecting', 'Demo · Reconnecting'],
    ['signed_out', 'Demo · Signed out'],
  ])('still says so while it is %s', (status, text) => {
    const { send, report } = renderApp({ demo: true });
    send(viewOf());
    report(status);
    expect(linkText()).toBe(text);
  });

  it('says that it has ended once the real server has its place, with a button to reload', async () => {
    const user = userEvent.setup();
    const { send, report, reload } = renderApp({ demo: true });
    send(viewOf({ sessions: [sessionOf({ name: 'copper-lantern' })] }));

    report('replaced');
    expect(screen.getByRole('alert').textContent).toBe(
      'The demo has ended, and your own Loadline server runs now. Reload to see your sessions.',
    );
    await user.click(screen.getByRole('button', { name: 'Reload' }));
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it("leaves what the browser keeps for the real page as it is, and doesn't go by it", async () => {
    const user = userEvent.setup();
    localStorage.setItem('loadline.dismissed', JSON.stringify({ gone: gone.stateAt, other: '2026-11-21T16:00:00Z' }));
    localStorage.setItem('loadline.notifications', 'on');
    const before = kept();
    const notifications = fakeNotifications('granted');
    const { send } = renderApp({ demo: true, notifications: notifications.api });

    send(viewWith(gone, sessionOf()));
    expect(dismissedCount()).toBe('');
    expect(notifyButton().getAttribute('aria-pressed')).toBe('false');
    expect(kept()).toEqual(before);

    await user.click(screen.getByRole('button', { name: 'Dismiss release-notes' }));
    await user.click(notifyButton());
    await user.click(notifyButton());
    expect(kept()).toEqual(before);
  });

  it('keeps its own choices as views and changes in other tabs come, and forgets them when it ends', async () => {
    const user = userEvent.setup();
    const { send } = renderApp({ demo: true });
    send(viewWith(gone, sessionOf()));
    await user.click(screen.getByRole('button', { name: 'Dismiss release-notes' }));
    await user.click(notifyButton());

    send(viewWith(gone, sessionOf({ costUSD: 2 })));
    act(() => {
      localStorage.clear();
      window.dispatchEvent(new StorageEvent('storage', { key: null }));
    });
    expect(dismissedCount()).toBe('1 dismissed');
    expect(notifyButton().getAttribute('aria-pressed')).toBe('true');

    act(cleanup);
    renderApp({ demo: true }).send(viewWith(gone, sessionOf()));
    expect(dismissedCount()).toBe('');
    expect(notifyButton().getAttribute('aria-pressed')).toBe('false');
  });

  // The browser keeps its answer for the address, which the real page has too.
  it.each(['default', 'granted', 'denied'] as const)(
    'neither asks the browser nor notifies when the permission is %s',
    async (permission) => {
      const user = userEvent.setup();
      const notifications = fakeNotifications(permission);
      const permissionRead = vi.spyOn(notifications.api, 'permission');
      const { send } = renderApp({ demo: true, notifications: notifications.api });
      send(viewOf());

      await user.click(notifyButton());
      expect(notifyButton().getAttribute('aria-pressed')).toBe('true');
      send(viewOf({ alerts: [alertOf()] }));
      expect(notifications.requestPermission).not.toHaveBeenCalled();
      expect(permissionRead).not.toHaveBeenCalled();
      expect(notifications.shown).toEqual([]);
    },
  );
});
