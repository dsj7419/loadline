// @vitest-environment jsdom
import { act, screen, within } from '@testing-library/preact';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import type { SessionView, View } from '../src/api/types';
import { sessionOf, viewOf } from './fixtures';
import { renderApp, rowOf, sessionsRegion } from './render';

const stored = 'loadline.dismissed';

// A background session that failed ten minutes ago and whose process has gone.
function exitedSession(name: string, fields: Parameters<typeof sessionOf>[0] = {}): SessionView {
  return sessionOf({ id: name, name, kind: 'background', state: 'error', exited: true, pid: 0, stateAt: '2026-11-21T17:50:00Z', ...fields });
}

function viewWith(...sessions: SessionView[]): View {
  return viewOf({ sessions });
}

function rowButton(name: string): HTMLElement {
  return screen.getByRole('button', { name: new RegExp(`^(?!Dismiss|Restore).* ${name} Main$`) });
}

function queryRow(name: string): HTMLElement | null {
  return screen.queryByRole('button', { name: new RegExp(`^(?!Dismiss|Restore).* ${name} Main$`) });
}

function dismissButton(name: string): HTMLElement {
  return screen.getByRole('button', { name: `Dismiss ${name}` });
}

// The footer's line, which is there, empty, while nothing is dismissed.
function footerLine(): string | null {
  return within(sessionsRegion()).getByRole('status').textContent;
}

function headings(): (string | null)[] {
  return within(sessionsRegion())
    .queryAllByRole('heading', { level: 3 })
    .map((heading) => heading.textContent);
}

describe('dismissing a session', () => {
  it('shows how many are dismissed and brings them back', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewWith(exitedSession('tidewater'), exitedSession('quiet-ledger'), sessionOf({ name: 'harbor-api' })));
    expect(footerLine()).toBe('');
    expect(screen.queryByRole('button', { name: /dismissed sessions/ })).toBeNull();

    await user.click(dismissButton('tidewater'));
    expect(footerLine()).toBe('1 dismissed');
    await user.click(dismissButton('quiet-ledger'));
    expect(footerLine()).toBe('2 dismissed');
    expect(queryRow('tidewater')).toBeNull();
    expect(queryRow('quiet-ledger')).toBeNull();
    expect(queryRow('harbor-api')).not.toBeNull();

    const show = screen.getByRole('button', { name: 'Show dismissed sessions' });
    expect(show.getAttribute('aria-expanded')).toBe('false');
    await user.click(show);
    expect(show.getAttribute('aria-expanded')).toBe('true');
    const list = screen.getByRole('list', { name: 'Dismissed sessions' });
    expect(within(list).getAllByRole('listitem')).toHaveLength(2);
    expect(within(list).queryByRole('button', { name: /^Dismiss/ })).toBeNull();

    await user.click(within(list).getByRole('button', { name: 'Restore tidewater' }));
    expect(footerLine()).toBe('1 dismissed');
    expect(list.contains(rowButton('tidewater'))).toBe(false);
    expect(headings()).toEqual(['Needs you', 'Working']);

    await user.click(show);
    expect(show.getAttribute('aria-expanded')).toBe('false');
    expect(queryRow('quiet-ledger')).toBeNull();
  });

  it('lists the dismissed sessions newest first, in whatever order the server sends them', async () => {
    const user = userEvent.setup();
    const old = exitedSession('old', { startedAt: '2026-11-21T15:00:00Z' });
    const mid = exitedSession('mid', { startedAt: '2026-11-21T16:00:00Z' });
    const young = exitedSession('young', { startedAt: '2026-11-21T17:00:00Z' });
    const { send } = renderApp();
    send(viewWith(mid, young, old));
    for (const name of ['old', 'young', 'mid']) {
      await user.click(dismissButton(name));
    }
    await user.click(screen.getByRole('button', { name: 'Show dismissed sessions' }));
    const names = () => screen.getAllByRole('button', { name: /^Restore/ }).map((button) => button.getAttribute('aria-label'));
    expect(names()).toEqual(['Restore young', 'Restore mid', 'Restore old']);

    send(viewWith(old, mid, young));
    expect(names()).toEqual(['Restore young', 'Restore mid', 'Restore old']);
  });

  it('counts a dismissed session neither in its group nor in all', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewWith(exitedSession('tidewater'), exitedSession('quiet-ledger')));
    const counts = () => [...sessionsRegion().querySelectorAll('.section-aside, .group-count')].map((count) => count.textContent);
    expect(counts()).toEqual(['2', '2']);

    await user.click(dismissButton('tidewater'));
    expect(counts()).toEqual(['1', '1']);
    await user.click(screen.getByRole('button', { name: 'Show dismissed sessions' }));
    expect(counts()).toEqual(['1', '1']);
  });

  it('says that all sessions are dismissed, not that there are none', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewWith(exitedSession('tidewater')));
    await user.click(dismissButton('tidewater'));
    expect(within(sessionsRegion()).getByText('All sessions are dismissed.')).toBeTruthy();
    expect(within(sessionsRegion()).queryByText(/No sessions right now/)).toBeNull();

    send(viewWith());
    expect(within(sessionsRegion()).getByText(/No sessions right now/)).toBeTruthy();
  });

  it('shows a dismissed session that runs again at once, though its state is the same', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewWith(exitedSession('tidewater')));
    await user.click(dismissButton('tidewater'));

    send(viewWith(exitedSession('tidewater', { exited: false, pid: 4242 })));
    expect(queryRow('tidewater')).not.toBeNull();
    expect(footerLine()).toBe('');
  });

  it('remembers a dismissal in local storage, by ID and time alone, and forgets it once restored', async () => {
    const user = userEvent.setup();
    const request = vi.spyOn(globalThis, 'fetch');
    const { send } = renderApp();
    send(viewWith(exitedSession('tidewater')));
    await user.click(dismissButton('tidewater'));
    expect(JSON.parse(localStorage.getItem(stored) ?? '')).toEqual({ tidewater: '2026-11-21T17:50:00Z' });

    await user.click(screen.getByRole('button', { name: 'Show dismissed sessions' }));
    await user.click(screen.getByRole('button', { name: 'Restore tidewater' }));
    expect(JSON.parse(localStorage.getItem(stored) ?? '')).toEqual({});
    // The server hears nothing of it.
    expect(request).not.toHaveBeenCalled();
  });

  it('hides what was dismissed before from the first view on', () => {
    localStorage.setItem(stored, JSON.stringify({ tidewater: '2026-11-21T17:50:00Z', gone: '2026-11-21T17:50:00Z' }));
    const { send } = renderApp();
    send(viewWith(exitedSession('tidewater'), sessionOf({ name: 'harbor-api' })));
    expect(queryRow('tidewater')).toBeNull();
    expect(footerLine()).toBe('1 dismissed');
    // What left the view is forgotten.
    expect(JSON.parse(localStorage.getItem(stored) ?? '')).toEqual({ tidewater: '2026-11-21T17:50:00Z' });
  });

  it('keeps its dismissals until the first view, over a lost connection and over the empty view of a server that is starting', () => {
    const dismissals = JSON.stringify({ tidewater: '2026-11-21T17:50:00Z' });
    localStorage.setItem(stored, dismissals);
    const { send, lose } = renderApp();
    lose();
    expect(localStorage.getItem(stored)).toBe(dismissals);

    const full = viewWith(exitedSession('tidewater'), sessionOf({ name: 'harbor-api' }));
    for (const view of [viewWith(), full, viewWith(), full]) {
      send(view);
      lose();
      expect(queryRow('tidewater')).toBeNull();
      expect(localStorage.getItem(stored)).toBe(dismissals);
    }
  });

  // The server stops showing an old failure, and shows it again once it finds
  // that it runs.
  it.each([
    ['is still known as dismissed', viewWith()],
    ['has been forgotten', viewWith(sessionOf({ name: 'harbor-api' }))],
  ])('shows a session that comes back into the view running, when it %s', async (_, without) => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewWith(exitedSession('tidewater')));
    await user.click(dismissButton('tidewater'));
    send(without);

    send(viewWith(exitedSession('tidewater', { exited: false, pid: 4242 })));
    expect(queryRow('tidewater')).not.toBeNull();
    expect(footerLine()).toBe('');
  });

  // An error lasts until a new turn starts, so a session that is resumed and
  // goes again before one has the same state, since the same time.
  it('ends a dismissal once the session has run again, though it goes again in the same state', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewWith(exitedSession('tidewater')));
    await user.click(dismissButton('tidewater'));

    send(viewWith(exitedSession('tidewater', { exited: false, pid: 4242 })));
    send(viewWith(exitedSession('tidewater')));
    expect(queryRow('tidewater')).not.toBeNull();
    expect(footerLine()).toBe('');

    await user.click(dismissButton('tidewater'));
    expect(queryRow('tidewater')).toBeNull();
  });

  it('keeps a session dismissed that comes back into the view as it was, for as long as it is known', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewWith(exitedSession('tidewater')));
    await user.click(dismissButton('tidewater'));

    send(viewWith());
    send(viewWith(exitedSession('tidewater')));
    expect(queryRow('tidewater')).toBeNull();

    send(viewWith(sessionOf({ name: 'harbor-api' })));
    send(viewWith(exitedSession('tidewater')));
    expect(queryRow('tidewater')).not.toBeNull();
  });

  it('works on without storage for as long as the page is open', async () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('storage is disabled', 'SecurityError');
    });
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('storage is disabled', 'SecurityError');
    });
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewWith(exitedSession('tidewater'), sessionOf({ name: 'harbor-api' })));
    await user.click(dismissButton('tidewater'));
    send(viewWith(exitedSession('tidewater'), sessionOf({ name: 'harbor-api' })));
    expect(queryRow('tidewater')).toBeNull();
    expect(footerLine()).toBe('1 dismissed');
  });

  // Another tab has written, and the event that says so is still on the way.
  it('changes what the storage holds by now, not what the page last read', async () => {
    const at = '2026-11-21T17:50:00Z';
    const kept = () => JSON.parse(localStorage.getItem(stored) ?? '');
    const user = userEvent.setup();
    const { send } = renderApp();
    const sessions = ['a', 'b', 'c'].map((name) => exitedSession(name));
    send(viewWith(...sessions));

    localStorage.setItem(stored, JSON.stringify({ a: at }));
    await user.click(dismissButton('b'));
    expect(kept()).toEqual({ a: at, b: at });

    localStorage.setItem(stored, JSON.stringify({ b: at }));
    await user.click(dismissButton('c'));
    expect(kept()).toEqual({ b: at, c: at });

    localStorage.setItem(stored, JSON.stringify({ a: at, b: at, c: at }));
    send(viewWith(exitedSession('a'), exitedSession('b'), exitedSession('c', { exited: false })));
    expect(kept()).toEqual({ a: at, b: at });
  });

  it.each([
    ['holds nothing', null],
    ['holds nothing readable', '{"a":'],
    ['holds what was there before and takes nothing more', '{}'],
  ])('keeps its dismissals while the storage %s', async (_, text) => {
    if (text !== null) {
      localStorage.setItem(stored, text);
    }
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('quota exceeded', 'QuotaExceededError');
    });
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewWith(exitedSession('a'), exitedSession('b'), exitedSession('c')));
    await user.click(dismissButton('a'));
    await user.click(dismissButton('b'));
    expect(queryRow('a')).toBeNull();
    expect(queryRow('b')).toBeNull();
    expect(footerLine()).toBe('2 dismissed');
  });

  it.each([
    ['has been emptied', () => localStorage.clear()],
    ['holds nothing readable any more', () => localStorage.setItem(stored, '{"a":')],
    ['can no longer be read', () => {
      vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
        throw new DOMException('denied', 'SecurityError');
      });
    }],
  ])('keeps what it has dismissed once the storage %s', async (_, breakStorage) => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewWith(exitedSession('a'), exitedSession('b'), exitedSession('c')));
    await user.click(dismissButton('a'));
    breakStorage();
    await user.click(dismissButton('b'));
    expect(queryRow('a')).toBeNull();
    expect(queryRow('b')).toBeNull();
    expect(footerLine()).toBe('2 dismissed');
  });

  it('follows what another tab of the browser dismisses and restores', () => {
    const { send } = renderApp();
    send(viewWith(exitedSession('tidewater'), sessionOf({ name: 'harbor-api' })));
    const otherTab = (value: string | null, key: string | null = stored) => {
      if (value === null) {
        localStorage.clear();
      } else {
        localStorage.setItem(stored, value);
      }
      act(() => {
        window.dispatchEvent(new StorageEvent('storage', { key }));
      });
    };

    otherTab(JSON.stringify({ tidewater: '2026-11-21T17:50:00Z' }));
    expect(queryRow('tidewater')).toBeNull();
    otherTab('{}');
    expect(queryRow('tidewater')).not.toBeNull();
    otherTab(JSON.stringify({ tidewater: '2026-11-21T17:50:00Z' }));
    otherTab(null, null);
    expect(queryRow('tidewater')).not.toBeNull();
  });

  // The page's clock and the server's can't be compared: a session that ran
  // while its dismissal was kept would be hidden when it fails. In each case
  // another tab changes something of its own first, which this one hears of.
  it.each([
    ['the clock was set back an hour', { browser: '2026-11-21T17:00:05Z', server: '2026-11-21T17:00:05Z' }],
    ["the browser's clock is ten minutes ahead", { browser: '2026-11-21T18:00:05Z', server: '2026-11-21T17:50:05Z' }],
  ])('ends a dismissal once the session has run again, also when %s', async (_, clocks) => {
    const user = userEvent.setup();
    const { send } = renderApp();
    const stateAt = '2026-11-21T16:40:00Z';
    const other = exitedSession('other', { stateAt });
    const view = (sec: number, fields: Parameters<typeof sessionOf>[0] = {}) =>
      viewOf({
        generatedAt: new Date(Date.parse(clocks.server) + sec * 1_000).toISOString(),
        sessions: [exitedSession('tidewater', { stateAt, ...fields }), other],
      });
    localStorage.setItem(stored, JSON.stringify({ other: stateAt }));
    act(() => {
      window.dispatchEvent(new StorageEvent('storage', { key: stored }));
    });

    vi.setSystemTime(new Date(clocks.browser));
    send(view(0));
    await user.click(dismissButton('tidewater'));
    expect(queryRow('tidewater')).toBeNull();
    send(view(5, { exited: false, pid: 4242 }));
    expect(queryRow('tidewater')).not.toBeNull();
    send(view(300));
    expect(queryRow('tidewater')).not.toBeNull();
    expect(footerLine()).toBe('1 dismissed');
  });
});

describe('the hour a failure stays in Needs you', () => {
  // The browser's clock reads 18:00 throughout.
  it("is measured by the server's clock, not by the browser's", () => {
    const { send } = renderApp();
    send(viewOf({ generatedAt: '2026-11-21T20:00:00Z', sessions: [exitedSession('tidewater', { stateAt: '2026-11-21T18:30:00Z' })] }));
    expect(headings()).toEqual(['Ended']);
    expect(rowOf(rowButton('tidewater')).querySelector('.state')?.textContent).toBe('Error');

    send(viewOf({ generatedAt: '2026-11-21T17:30:00Z', sessions: [exitedSession('tidewater', { stateAt: '2026-11-21T16:45:00Z' })] }));
    expect(headings()).toEqual(['Needs you']);
  });
});

describe('keyboard focus', () => {
  // Three exited sessions, as the page lists them: first, second, third.
  function renderThree() {
    const app = renderApp();
    const three = ['first', 'second', 'third'].map((name, i) => exitedSession(name, { startedAt: `2026-11-21T1${6 - i}:00:00Z` }));
    app.send(viewWith(...three));
    return { ...app, three, user: userEvent.setup() };
  }

  it('goes to the next row after a dismissal, then the one before, then the Sessions heading', async () => {
    const { user } = renderThree();
    dismissButton('second').focus();
    await user.keyboard('{Enter}');
    expect(document.activeElement).toBe(rowButton('third'));

    dismissButton('third').focus();
    await user.keyboard(' ');
    expect(document.activeElement).toBe(rowButton('first'));

    dismissButton('first').focus();
    await user.keyboard('{Enter}');
    expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Sessions' }));
  });

  it('goes to the next row, not into the list of dismissed sessions, while that is shown', async () => {
    const { user } = renderThree();
    await user.click(dismissButton('first'));
    await user.click(screen.getByRole('button', { name: 'Show dismissed sessions' }));
    dismissButton('third').focus();
    const focus = vi.spyOn(HTMLElement.prototype, 'focus');
    await user.keyboard('{Enter}');
    expect(document.activeElement).toBe(rowButton('second'));
    // Once: a screen reader would read out each stop on the way.
    expect(focus).toHaveBeenCalledTimes(1);
  });

  it('moves once after a dismissal, and is left alone when views follow', async () => {
    const { send, three, user } = renderThree();
    await user.click(dismissButton('first'));
    const show = screen.getByRole('button', { name: 'Show dismissed sessions' });
    show.focus();
    send(viewWith(...three));
    expect(document.activeElement).toBe(show);
  });

  it('follows a restored session to its row', async () => {
    const { user } = renderThree();
    await user.click(dismissButton('second'));
    await user.click(screen.getByRole('button', { name: 'Show dismissed sessions' }));
    screen.getByRole('button', { name: 'Restore second' }).focus();
    await user.keyboard('{Enter}');
    expect(document.activeElement).toBe(rowButton('second'));
    expect(footerLine()).toBe('');

    // The list is closed again when the next one is dismissed.
    await user.click(dismissButton('first'));
    expect(screen.queryByRole('list', { name: 'Dismissed sessions' })).toBeNull();
  });

  it('stays on a Dismiss button whose row changes group', () => {
    const { send } = renderApp();
    const failed = exitedSession('tidewater', { stateAt: '2026-11-21T17:00:01Z' });
    send(viewOf({ generatedAt: '2026-11-21T18:00:00Z', sessions: [failed] }));
    dismissButton('tidewater').focus();

    send(viewOf({ generatedAt: '2026-11-21T18:00:01Z', sessions: [failed] }));
    expect(headings()).toEqual(['Ended']);
    expect(document.activeElement).toBe(dismissButton('tidewater'));
  });

  it('goes from a Dismiss button to its row when the session runs again', () => {
    const { send } = renderApp();
    send(viewWith(exitedSession('tidewater')));
    dismissButton('tidewater').focus();
    send(viewWith(exitedSession('tidewater', { exited: false, pid: 4242 })));
    expect(document.activeElement).toBe(rowButton('tidewater'));
  });

  // Enter was meant to bring the session back, and must not dismiss it anew.
  it('goes from a Restore button to the row, not to Dismiss, when the state of its session changes', async () => {
    const { send, user } = renderThree();
    await user.click(dismissButton('second'));
    await user.click(screen.getByRole('button', { name: 'Show dismissed sessions' }));
    screen.getByRole('button', { name: 'Restore second' }).focus();

    send(viewWith(exitedSession('first'), exitedSession('second', { stateAt: '2026-11-21T17:59:00Z' })));
    expect(document.activeElement).toBe(rowButton('second'));
    await user.keyboard('{Enter}');
    expect(footerLine()).toBe('');
  });

  it('goes from a Dismiss button to the row, not to Restore, when another tab dismisses its session', async () => {
    const { user } = renderThree();
    await user.click(dismissButton('first'));
    await user.click(screen.getByRole('button', { name: 'Show dismissed sessions' }));
    dismissButton('second').focus();

    const at = '2026-11-21T17:50:00Z';
    localStorage.setItem(stored, JSON.stringify({ first: at, second: at }));
    act(() => {
      window.dispatchEvent(new StorageEvent('storage', { key: stored }));
    });
    expect(screen.getByRole('button', { name: 'Restore second' })).toBeTruthy();
    expect(document.activeElement).toBe(rowButton('second'));
  });

  it('goes to the Sessions heading when the last dismissed session leaves while Show has it', async () => {
    const { send, user } = renderThree();
    await user.click(dismissButton('second'));
    screen.getByRole('button', { name: 'Show dismissed sessions' }).focus();
    send(viewWith(exitedSession('first')));
    expect(footerLine()).toBe('');
    expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Sessions' }));
  });

  it('has the live region of the footer on the page before its words', async () => {
    const { user } = renderThree();
    const region = within(sessionsRegion()).getByRole('status');
    await user.click(dismissButton('first'));
    expect(within(sessionsRegion()).getByRole('status')).toBe(region);
    expect(region.textContent).toBe('1 dismissed');
  });
});
