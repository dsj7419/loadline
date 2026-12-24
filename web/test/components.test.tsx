// @vitest-environment jsdom
import { signal } from '@preact/signals';
import { act, cleanup, render, screen, within } from '@testing-library/preact';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { sessionStates, unrecognised, type View } from '../src/api/types';
import { AccountCard } from '../src/components/AccountCard';
import { App } from '../src/components/App';
import { Gauge, type Tone } from '../src/components/Gauge';
import { ModelsBar } from '../src/components/ModelsBar';
import { browserOptIn, createNotifier, type NotificationApi, type OptInStore } from '../src/components/Notifier';
import { SessionRow } from '../src/components/SessionRow';
import { stateLabels } from '../src/model/describe';
import type { StreamStatus } from '../src/model/stream';
import { accountOf, alertOf, modelOf, sessionOf, viewOf } from './fixtures';

// A Saturday. Tests run in UTC, so local times read as written.
const now = new Date('2026-11-21T18:00:00Z');

beforeEach(() => {
  // Only the date is frozen, so timers and user events run as usual.
  vi.useFakeTimers({ toFake: ['Date'], now });
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  // Spies on shared prototypes, such as HTMLElement's focus, must not outlive
  // their test, even one that fails.
  vi.restoreAllMocks();
  document.title = '';
  localStorage.clear();
});

// Lets Preact render what a plain DOM event changed, without flushing the
// effects it runs after paint, as a real browser would not have yet.
async function rendered(): Promise<void> {
  await Promise.resolve();
  await Promise.resolve();
}

function pressKey(key: string, init: KeyboardEventInit = {}): void {
  document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init }));
}

// Matches the innermost element that reads text as a whole, though parts of
// it sit in child elements, as amounts set in their own type do.
function wholeText(text: string): (content: string, element: Element | null) => boolean {
  return (_, element) =>
    element !== null && element.textContent === text && [...element.children].every((child) => child.textContent !== text);
}

// The text in element, leaving out each child element that keep turns away,
// with all it holds.
function textOf(element: Element, keep: (child: Element) => boolean): string {
  return [...element.childNodes]
    .map((node) => (node instanceof Element ? (keep(node) ? textOf(node, keep) : '') : (node.textContent ?? '')))
    .join('');
}

// What a sighted user reads: all but the text set aside for screen readers.
function seenText(element: Element): string {
  return textOf(element, (child) => !child.classList.contains('visually-hidden'));
}

// What a screen reader reads: all but what aria-hidden hides.
function spokenText(element: Element): string {
  return textOf(element, (child) => child.getAttribute('aria-hidden') !== 'true');
}

function memoryOptIn(initial = false): { store: OptInStore; saved: boolean[] } {
  let on = initial;
  const saved: boolean[] = [];
  return {
    store: {
      load: () => on,
      save: (value: boolean) => {
        on = value;
        saved.push(value);
      },
    },
    saved,
  };
}

function fakeNotifications(permission: NotificationPermission = 'default', answer: NotificationPermission = 'granted') {
  let current = permission;
  const shown: string[] = [];
  const requestPermission = vi.fn(async () => {
    current = answer;
    return answer;
  });
  const api: NotificationApi = {
    permission: () => current,
    requestPermission,
    show: (_title, body) => {
      shown.push(body);
    },
  };
  return { api, requestPermission, shown };
}

// Renders the page with the stream, notifications and favicon replaced, and
// returns what plays the server.
function renderApp({ notifications = null }: { notifications?: NotificationApi | null } = {}) {
  let onView: (view: View) => void = () => {};
  let onStatus: (status: StreamStatus) => void = () => {};
  const drawFavicon = vi.fn<(alerting: boolean) => void>();
  const reload = vi.fn<() => void>();
  render(
    <App
      connect={(view, status) => {
        onView = view;
        onStatus = status;
        return () => {};
      }}
      notifications={notifications}
      drawFavicon={drawFavicon}
      reload={reload}
    />,
  );
  return {
    drawFavicon,
    reload,
    // What the stream says of its connection, apart from the views it reads.
    report: (status: StreamStatus) => {
      act(() => onStatus(status));
    },
    send: (view: View) => {
      act(() => {
        onView(view);
        onStatus('live');
      });
    },
    lose: (status: StreamStatus = 'reconnecting') => {
      act(() => onStatus(status));
    },
  };
}

// What the header says of the page's link to the server.
function linkText(): string | null {
  return within(screen.getByRole('banner')).getByRole('status').textContent;
}

function sessionsRegion() {
  return screen.getByRole('region', { name: 'Sessions' });
}

// The row a session's button sits in, which holds the session's figures.
function rowOf(button: HTMLElement): HTMLElement {
  const row = button.closest('li');
  if (row === null) {
    throw new Error('the button is not in a row');
  }
  return row;
}

const waiting = {
  id: 'waiting-1',
  name: 'copper-lantern',
  state: 'needs_you',
  waitReason: 'permission prompt',
  stateAt: '2026-11-21T17:58:48Z',
  effort: 'xhigh',
};

describe('App', () => {
  it('renders a group per non-empty state, most urgent first', () => {
    const { send } = renderApp();
    send(
      viewOf({
        sessions: [
          sessionOf({ id: 'i', name: 'linden', state: 'idle' }),
          sessionOf({ id: 'c', name: 'tidewater', state: 'compacting' }),
          sessionOf({ ...waiting }),
          sessionOf({ id: 'w', name: 'harbor-api', state: 'working' }),
        ],
      }),
    );

    const headings = within(sessionsRegion()).getAllByRole('heading', { level: 3 });
    expect(headings.map((h) => h.textContent)).toEqual(['Needs you', 'Working', 'Idle']);
  });

  it('exposes the state of every row as text', () => {
    const { send } = renderApp();
    send(viewOf({ sessions: sessionStates.map((state) => ({ ...sessionOf({ id: state, name: `row-${state}`, state }) })) }));

    for (const state of sessionStates) {
      const button = within(sessionsRegion()).getByRole('button', { name: `${stateLabels[state]} row-${state} Main` });
      expect(rowOf(button).textContent).toContain(stateLabels[state]);
    }
  });

  it('opens the detail panel on Enter and closes it on Escape, returning focus to the row', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ ...waiting })] }));

    const row = screen.getByRole('button', { name: /copper-lantern/ });
    row.focus();
    await user.keyboard('{Enter}');

    const dialog = screen.getByRole('dialog', { name: 'copper-lantern' });
    expect(dialog.getAttribute('aria-modal')).toBe('true');
    expect(dialog.contains(document.activeElement)).toBe(true);

    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(document.activeElement).toBe(screen.getByRole('button', { name: /copper-lantern/ }));
  });

  it('makes the page behind the detail panel inert while the panel is open', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ ...waiting })] }));
    expect(screen.getByRole('main').closest('[inert]')).toBeNull();

    await user.click(screen.getByRole('button', { name: /copper-lantern/ }));
    expect(screen.getByRole('main').closest('[inert]')).not.toBeNull();
    expect(screen.getByRole('dialog').closest('[inert]')).toBeNull();

    await user.keyboard('{Escape}');
    expect(screen.getByRole('main').closest('[inert]')).toBeNull();
  });

  it('keeps focus inside the detail panel while it is open', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ ...waiting })] }));

    await user.click(screen.getByRole('button', { name: /copper-lantern/ }));
    const dialog = screen.getByRole('dialog', { name: 'copper-lantern' });
    for (let i = 0; i < 5; i++) {
      await user.tab();
      expect(dialog.contains(document.activeElement)).toBe(true);
    }
    for (let i = 0; i < 5; i++) {
      await user.tab({ shift: true });
      expect(dialog.contains(document.activeElement)).toBe(true);
    }

    await user.click(within(dialog).getByRole('button', { name: /close/i }));
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('handles Escape and Tab from the moment the panel opens', async () => {
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ ...waiting, models: [modelOf({ model: 'claude-opus-5-5', costUSD: 1 })] })] }));

    screen.getByRole('button', { name: /copper-lantern/ }).click();
    await rendered();
    const dialog = screen.getByRole('dialog', { name: 'copper-lantern' });
    const close = within(dialog).getByRole('button', { name: /close/i });
    expect(document.activeElement).toBe(close);

    pressKey('Tab', { shiftKey: true });
    expect(document.activeElement).not.toBe(close);
    expect(dialog.contains(document.activeElement)).toBe(true);

    pressKey('Escape');
    await rendered();
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('gives each row a name that holds still while its figures tick', () => {
    vi.useFakeTimers({ now });
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ ...waiting, account: 'Main' })] }));
    const button = screen.getByRole('button', { name: 'Needs you copper-lantern Main' });

    act(() => {
      vi.advanceTimersByTime(3_000);
    });
    expect(rowOf(button).textContent).toContain('waiting 1m 15s');
    expect(screen.getByRole('button', { name: 'Needs you copper-lantern Main' })).toBe(button);
  });

  it('keeps focus on the same session as views come in', () => {
    const { send } = renderApp();
    const at = (hour: number) => `2026-11-21T${String(hour).padStart(2, '0')}:00:00Z`;
    const working = (id: string, hour: number, fields: Record<string, unknown> = {}) =>
      sessionOf({ id, name: id, state: 'working', startedAt: at(hour), ...fields });
    send(viewOf({ sessions: [working('s1', 10), working('s2', 11), working('s3', 12)] }));
    const button = (id: string) => screen.getByRole('button', { name: new RegExp(` ${id} `) });
    button('s2').focus();

    // Status lines only: the server reorders, and the figures change.
    send(viewOf({ sessions: [working('s2', 11, { costUSD: 9 }), working('s3', 12), working('s1', 10, { costUSD: 4 })] }));
    expect(document.activeElement).toBe(button('s2'));

    // Another session moves to another group.
    send(viewOf({ sessions: [working('s1', 10), working('s2', 11), working('s3', 12, { state: 'idle' })] }));
    expect(document.activeElement).toBe(button('s2'));

    // The focused session moves to another group, and back.
    send(viewOf({ sessions: [working('s1', 10), working('s2', 11, { state: 'needs_you' }), working('s3', 12)] }));
    expect(document.activeElement).toBe(button('s2'));
    send(viewOf({ sessions: [working('s1', 10), working('s2', 11), working('s3', 12)] }));
    expect(document.activeElement).toBe(button('s2'));
  });

  it('puts focus back on the row without scrolling the page', () => {
    const focus = vi.spyOn(HTMLElement.prototype, 'focus');
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ id: 's1', name: 's1' }), sessionOf({ id: 's2', name: 's2', startedAt: '2026-11-21T17:30:00Z' })] }));
    screen.getByRole('button', { name: / s1 / }).focus();
    focus.mockClear();

    send(viewOf({ sessions: [sessionOf({ id: 's1', name: 's1', state: 'needs_you' }), sessionOf({ id: 's2', name: 's2' })] }));
    expect(document.activeElement).toBe(screen.getByRole('button', { name: / s1 / }));
    expect(focus.mock.calls).toEqual([[{ preventScroll: true }]]);
  });

  it('moves focus to the Sessions heading, without scrolling, when the focused session leaves the view', () => {
    const focus = vi.spyOn(HTMLElement.prototype, 'focus');
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ id: 's1', name: 's1' }), sessionOf({ id: 's2', name: 's2', startedAt: '2026-11-21T17:30:00Z' })] }));
    screen.getByRole('button', { name: / s1 / }).focus();
    focus.mockClear();

    send(viewOf({ sessions: [sessionOf({ id: 's2', name: 's2' })] }));
    expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Sessions' }));
    expect(focus.mock.calls).toEqual([[{ preventScroll: true }]]);
  });

  it('leaves focus alone once the user has moved it off the rows', () => {
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ id: 's1', name: 's1' }), sessionOf({ id: 's2', name: 's2', startedAt: '2026-11-21T17:30:00Z' })] }));
    const row = screen.getByRole('button', { name: / s1 / });
    row.focus();
    row.blur();

    send(viewOf({ sessions: [sessionOf({ id: 's1', name: 's1', state: 'idle' }), sessionOf({ id: 's2', name: 's2' })] }));
    expect(document.activeElement).toBe(document.body);
  });

  it('moves focus to the Sessions heading when the open session leaves the view', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    const other = { id: 'second', name: 'harbor-api' };
    send(viewOf({ sessions: [sessionOf({ ...waiting }), sessionOf(other)] }));
    await user.click(screen.getByRole('button', { name: /copper-lantern/ }));
    expect(screen.getByRole('dialog')).toBeTruthy();

    send(viewOf({ sessions: [sessionOf(other)] }));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Sessions' }));
  });

  it('shows model names and when the session started in the detail panel', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(
      viewOf({
        sessions: [
          sessionOf({
            ...waiting,
            startedAt: '2026-11-21T17:14:00Z',
            models: [modelOf({ model: 'claude-opus-5-5-20261001', costUSD: 2 })],
          }),
        ],
      }),
    );
    await user.click(screen.getByRole('button', { name: /copper-lantern/ }));

    const dialog = screen.getByRole('dialog');
    expect(within(dialog).getByRole('rowheader', { name: 'Opus 5.5' })).toBeTruthy();
    expect(dialog.textContent).toContain('17:14');
    expect(dialog.textContent).toContain('46m ago');
  });

  it('puts the alert count in the title and the favicon', () => {
    const { send, drawFavicon } = renderApp();
    send(
      viewOf({
        alerts: [
          alertOf(),
          alertOf({ kind: 'runs_out', session: '', message: 'Main is on pace to run out of its weekly limit before it resets' }),
        ],
      }),
    );
    expect(document.title).toBe('(2) Loadline');
    expect(drawFavicon).toHaveBeenLastCalledWith(true);

    send(viewOf());
    expect(document.title).toBe('Loadline');
    expect(drawFavicon).toHaveBeenLastCalledWith(false);
  });

  it('announces changes to the alert count politely', () => {
    const { send } = renderApp();
    send(viewOf({ alerts: [alertOf(), alertOf({ kind: 'runs_out', session: '' })] }));
    expect(screen.getByText('2 alerts').closest('[aria-live="polite"]')).not.toBeNull();
  });

  it('lists the alerts in the order the server gives', () => {
    const { send } = renderApp();
    send(
      viewOf({
        alerts: [
          alertOf({ message: 'copper-lantern needs you: permission prompt' }),
          alertOf({ kind: 'weekly_threshold', session: '', message: 'Main is at 93% of its weekly limit' }),
        ],
      }),
    );

    const items = within(screen.getByRole('region', { name: /alerts/i })).getAllByRole('listitem');
    expect(items.map((item) => item.textContent)).toEqual([
      expect.stringContaining('copper-lantern needs you: permission prompt'),
      expect.stringContaining('Main is at 93% of its weekly limit'),
    ]);
  });

  it('labels the credit alerts', () => {
    const { send } = renderApp();
    send(
      viewOf({
        alerts: [
          alertOf({ kind: 'credits_active', session: '', message: 'Main is using usage credits' }),
          alertOf({ kind: 'credits_low', session: '', message: 'Main has used about $16.40 of its $20.00 in usage credits' }),
        ],
      }),
    );

    const items = within(screen.getByRole('region', { name: /alerts/i })).getAllByRole('listitem');
    expect(items.map((item) => item.querySelector('.alert-kind')?.textContent)).toEqual(['On credits', 'Credits low']);
  });

  // A runs_out alert either forecasts a limit or says one has been reached,
  // and its label fits both.
  it('labels the limit alerts', () => {
    const { send } = renderApp();
    send(
      viewOf({
        alerts: [
          alertOf({ kind: 'runs_out', session: '', message: 'Main is on pace to run out of its weekly limit before it resets' }),
          alertOf({ kind: 'runs_out', session: '', dir: 'C:/Users/example/.claude-b', message: 'B has reached its 5-hour limit, resets 14:00' }),
        ],
      }),
    );

    const items = within(screen.getByRole('region', { name: /alerts/i })).getAllByRole('listitem');
    expect(items.map((item) => item.querySelector('.alert-kind')?.textContent)).toEqual(['Limit', 'Limit']);
  });

  it('says whether it is live', () => {
    const { send, lose } = renderApp();
    expect(linkText()).toMatch(/connecting/i);
    send(viewOf());
    expect(linkText()).toMatch(/live/i);
    lose();
    expect(linkText()).toMatch(/reconnecting/i);
  });

  it('tells a signed-out page how to sign in again, until a view comes', () => {
    const { send, lose } = renderApp();
    lose('signed_out');
    expect(screen.getByText(/signed out — run/i).textContent).toBe('Signed out — run loadline open to sign in again.');
    expect(screen.queryByText(/waiting for the loadline server/i)).toBeNull();
    expect(linkText()).toMatch(/signed out/i);

    send(viewOf());
    expect(screen.queryByText(/signed out — run/i)).toBeNull();

    lose('signed_out');
    expect(screen.getByText(/signed out — run/i)).toBeTruthy();
    expect(screen.getByRole('region', { name: 'Sessions' })).toBeTruthy();
  });

  const cannotRead: readonly [StreamStatus, string][] = [
    ['outdated', 'This page is from another version than the Loadline server. Reload to see live data.'],
    ['unreadable', 'The Loadline server sent something this page cannot read.'],
  ];

  it.each(cannotRead)('says so while it is %s, with a button to reload, and keeps the last data as out of date', async (status, text) => {
    const user = userEvent.setup();
    const { send, report, reload } = renderApp();
    send(viewOf({ sessions: [sessionOf({ ...waiting })], alerts: [alertOf()] }));
    expect(screen.queryByRole('button', { name: 'Reload' })).toBeNull();

    report(status);
    expect(screen.getByRole('alert').textContent).toBe(text);
    expect(linkText()).toBe('Not updating');
    expect(screen.getByRole('main').classList.contains('is-stale')).toBe(true);
    expect(screen.getByRole('button', { name: /copper-lantern/ })).toBeTruthy();

    expect(reload).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'Reload' }));
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it.each(cannotRead)('shows the notice alone when it is %s and never read a view', (status, text) => {
    const { report } = renderApp();
    report(status);
    expect(screen.getByRole('main').textContent).toBe(`${text}Reload`);
    expect(screen.queryByText('No alerts')).toBeNull();
  });

  it.each(cannotRead)('claims no alert count while it is %s, until it reads a view again', (status) => {
    const { send, report, drawFavicon } = renderApp();
    const alerting = viewOf({ alerts: [alertOf(), alertOf({ kind: 'runs_out', session: '' })] });
    send(alerting);

    report(status);
    expect(document.title).toBe('Not updating · Loadline');
    expect(drawFavicon).toHaveBeenLastCalledWith(false);
    expect(screen.queryByText('2 alerts')).toBeNull();

    // The connection drops, as when the server restarts. The page has still
    // missed what it could not read, but a reload would find no server.
    report('reconnecting');
    expect(document.title).toBe('Not updating · Loadline');
    expect(drawFavicon).toHaveBeenLastCalledWith(false);
    expect(screen.queryByText('2 alerts')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Reload' })).toBeNull();

    send(alerting);
    expect(document.title).toBe('(2) Loadline');
    expect(drawFavicon).toHaveBeenLastCalledWith(true);
    expect(screen.getByText('2 alerts')).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.getByRole('main').classList.contains('is-stale')).toBe(false);
  });

  it('keeps the count of a page that lost its connection with every view read', () => {
    const { send, lose } = renderApp();
    send(viewOf({ alerts: [alertOf()] }));
    lose();
    expect(document.title).toBe('(1) Loadline');
    expect(screen.getByText('1 alert')).toBeTruthy();
  });

  it('stays live, with a quiet line and the button, when only the versions differ', async () => {
    const user = userEvent.setup();
    const { send, report, reload, drawFavicon } = renderApp();
    send(viewOf({ alerts: [alertOf()] }));
    report('updated');

    expect(screen.getByText('Loadline was updated. Reload to use the new page.').getAttribute('role')).toBe('status');
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.getByText('Live').getAttribute('role')).toBe('status');
    expect(screen.getByRole('main').classList.contains('is-stale')).toBe(false);
    expect(document.title).toBe('(1) Loadline');
    expect(drawFavicon).toHaveBeenLastCalledWith(true);

    await user.click(screen.getByRole('button', { name: 'Reload' }));
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it('has the live region of the quiet line on the page before the line itself', () => {
    const { send, report } = renderApp();
    const regions = screen.getAllByRole('status');
    send(viewOf());

    report('updated');
    const line = screen.getByText('Loadline was updated. Reload to use the new page.');
    expect(regions).toContain(line);

    report('live');
    expect(line.isConnected).toBe(true);
    expect(line.textContent).toBe('');
  });

  it('claims no count and marks its data as out of date when it is signed out after a view it could not read', () => {
    const { send, report } = renderApp();
    send(viewOf({ alerts: [alertOf()] }));
    report('outdated');
    report('reconnecting');
    report('signed_out');
    expect(document.title).toBe('Not updating · Loadline');
    expect(screen.queryByText('1 alert')).toBeNull();
    expect(screen.getByRole('main').classList.contains('is-stale')).toBe(true);
  });

  describe('with the details of a session open', () => {
    // Shows one session and opens its details.
    async function openDetails() {
      const user = userEvent.setup();
      const app = renderApp();
      app.send(viewOf({ sessions: [sessionOf({ ...waiting, models: [modelOf({ model: 'claude-opus-5-5', costUSD: 1 })] })] }));
      await user.click(screen.getByRole('button', { name: /copper-lantern/ }));
      return { ...app, user, dialog: screen.getByRole('dialog', { name: 'copper-lantern' }) };
    }

    it.each<[StreamStatus, string]>([
      ['signed_out', 'Signed out — run loadline open to sign in again.'],
      ...cannotRead,
    ])('says in them, and only there, that it is %s, and on the page once they close', async (status, text) => {
      const { report, user, dialog } = await openDetails();
      report(status);
      // The one alert there is, so that nothing tells it twice.
      const alert = screen.getByRole('alert');
      expect(alert.textContent).toBe(text);
      expect(dialog.contains(alert)).toBe(true);

      await user.keyboard('{Escape}');
      expect(screen.queryByRole('dialog')).toBeNull();
      expect(screen.getByRole('alert').textContent).toBe(text);
      expect(screen.getByRole('main').contains(screen.getByRole('alert'))).toBe(true);
    });

    it.each(cannotRead)('reloads from them while it is %s', async (status) => {
      const { report, reload, user, dialog } = await openDetails();
      report(status);
      await user.click(within(dialog).getByRole('button', { name: 'Reload' }));
      expect(reload).toHaveBeenCalledTimes(1);
    });

    it('says so in details that open later, with focus on their close button', async () => {
      const { report, user } = await openDetails();
      await user.keyboard('{Escape}');
      report('outdated');

      await user.click(screen.getByRole('button', { name: /copper-lantern/ }));
      const dialog = screen.getByRole('dialog', { name: 'copper-lantern' });
      expect(dialog.contains(screen.getByRole('alert'))).toBe(true);
      expect(document.activeElement).toBe(within(dialog).getByRole('button', { name: /close/i }));
    });

    it.each<[StreamStatus, boolean]>([
      ['live', false],
      ['updated', false],
      ['reconnecting', true],
      ['signed_out', true],
      ['outdated', true],
      ['unreadable', true],
    ])('marks them as out of date just as the page: %s, %s', async (status, stale) => {
      const { report, dialog } = await openDetails();
      report(status);
      expect(dialog.classList.contains('is-stale')).toBe(stale);
      expect(screen.getByRole('main').classList.contains('is-stale')).toBe(stale);
    });

    it('leaves the quiet line on the page behind them', async () => {
      const { report, dialog } = await openDetails();
      report('updated');
      const line = screen.getByText('Loadline was updated. Reload to use the new page.');
      expect(dialog.contains(line)).toBe(false);
      expect(within(dialog).queryByRole('button', { name: 'Reload' })).toBeNull();
    });

    it('leaves focus where it is when the notice comes, and reaches its button with Tab', async () => {
      const { report, user, dialog } = await openDetails();
      const close = within(dialog).getByRole('button', { name: /close/i });
      const table = within(dialog).getByRole('region', { name: 'Usage by model' });
      table.focus();

      report('outdated');
      expect(document.activeElement).toBe(table);

      const button = within(dialog).getByRole('button', { name: 'Reload' });
      const passed: (Element | null)[] = [];
      for (let i = 0; i < 4; i++) {
        await user.tab();
        passed.push(document.activeElement);
      }
      expect(passed).toEqual([button, close, table, button]);
      await user.tab({ shift: true });
      expect(document.activeElement).toBe(table);
      await user.tab({ shift: true });
      await user.tab({ shift: true });
      expect(document.activeElement).toBe(button);

      await user.keyboard('{Escape}');
      expect(screen.queryByRole('dialog')).toBeNull();
    });

    it('keeps focus in them when the notice goes while its button has focus', async () => {
      const { report, user, dialog } = await openDetails();
      report('outdated');
      within(dialog).getByRole('button', { name: 'Reload' }).focus();

      report('reconnecting');
      expect(document.activeElement).toBe(within(dialog).getByRole('button', { name: /close/i }));
      await user.keyboard('{Escape}');
      expect(screen.queryByRole('dialog')).toBeNull();
    });
  });

  it('shows neither notice nor button while it is live, connecting or reconnecting', () => {
    const { send, lose } = renderApp();
    expect(screen.queryByRole('button', { name: 'Reload' })).toBeNull();
    send(viewOf());
    expect(screen.queryByRole('button', { name: 'Reload' })).toBeNull();
    lose();
    expect(screen.queryByRole('button', { name: 'Reload' })).toBeNull();
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('does not notify again of the alerts it knew when it stops or starts reading views', async () => {
    const user = userEvent.setup();
    const notifications = fakeNotifications('granted');
    const { send, report } = renderApp({ notifications: notifications.api });
    await user.click(screen.getByRole('button', { name: /notifications/i }));
    send(viewOf());
    send(viewOf({ alerts: [alertOf()] }));
    expect(notifications.shown).toEqual([alertOf().message]);

    report('outdated');
    report('reconnecting');
    report('unreadable');
    send(viewOf({ alerts: [alertOf()] }));
    report('updated');
    expect(notifications.shown).toEqual([alertOf().message]);
  });

  it('shows a session in a state it does not know without a claim or an alert colour', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ ...waiting, state: unrecognised, kind: unrecognised })] }));

    const headings = within(sessionsRegion()).getAllByRole('heading', { level: 3 });
    expect(headings.map((h) => h.textContent)).toEqual(['Other']);
    const button = screen.getByRole('button', { name: 'Unknown state copper-lantern Main' });
    const row = rowOf(button);
    expect(row.textContent).toContain('in this state 1m 12s');
    expect(row.textContent).toContain('unknown kind');
    expect(row.querySelector('.state')?.className).toBe('state state-unrecognised');

    await user.click(button);
    const dialog = screen.getByRole('dialog');
    expect(within(dialog).getByText('Kind').parentElement?.textContent).toBe('KindUnknown');
  });

  it("shows an alert of a kind it does not know in the server's own words", () => {
    const { send } = renderApp();
    send(
      viewOf({
        alerts: [
          alertOf({ kind: unrecognised, message: 'harbor-api has run for 12 hours' }),
          alertOf({ kind: unrecognised, message: 'harbor-api changed its model' }),
        ],
      }),
    );
    const items = within(screen.getByRole('region', { name: /alerts/i })).getAllByRole('listitem');
    expect(items.map((item) => item.textContent)).toEqual([
      'Alertharbor-api has run for 12 hours',
      'Alertharbor-api changed its model',
    ]);
  });

  it('keeps the element of an alert of an unknown kind when another of its session clears', () => {
    const { send } = renderApp();
    const first = alertOf({ kind: unrecognised, message: 'harbor-api has run for 12 hours' });
    const second = alertOf({ kind: unrecognised, message: 'harbor-api changed its model' });
    send(viewOf({ alerts: [first, second] }));
    const kept = screen.getByText(second.message).closest('li');

    send(viewOf({ alerts: [second] }));
    expect(screen.queryByText(first.message)).toBeNull();
    expect(screen.getByText(second.message).closest('li')).toBe(kept);
  });

  it('counts an alert it can say nothing about, and leaves it out of the list', () => {
    const { send } = renderApp();
    const wordless = alertOf({ kind: unrecognised, message: '' });
    send(viewOf({ alerts: [wordless, alertOf()] }));
    expect(within(screen.getByRole('region', { name: /alerts/i })).getAllByRole('listitem')).toHaveLength(1);
    expect(document.title).toBe('(2) Loadline');

    send(viewOf({ alerts: [wordless] }));
    expect(screen.queryByRole('region', { name: /alerts/i })).toBeNull();
    expect(screen.getByText('1 alert')).toBeTruthy();
    expect(document.title).toBe('(1) Loadline');
  });

  it('switches the models bar and every account card between today and the last 7 days', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    const today = [modelOf({ model: 'claude-opus-5-5', costUSD: 3 }), modelOf({ model: 'claude-haiku-5-5', costUSD: 1 })];
    const week = [modelOf({ model: 'claude-sonnet-5-5', costUSD: 6 }), modelOf({ model: 'claude-opus-5-5', costUSD: 3 })];
    send(viewOf({ models: today, modelsWeek: week, accounts: [accountOf({ models: today, modelsWeek: week })] }));
    const models = screen.getByRole('region', { name: 'Models' });
    const legend = () => within(models).getAllByRole('listitem').map((item) => item.textContent);
    const card = screen.getByRole('article', { name: 'Main' });
    const todayButton = screen.getByRole('button', { name: 'Today' });
    const weekButton = screen.getByRole('button', { name: '7 days' });

    expect(todayButton.getAttribute('aria-pressed')).toBe('true');
    expect(weekButton.getAttribute('aria-pressed')).toBe('false');
    expect(legend()).toEqual([expect.stringMatching(/Opus 5\.5.*75%/), expect.stringMatching(/Haiku 5\.5.*25%/)]);
    expect(card.textContent).toMatch(/Opus 5\.5 75% \$3\.00/);
    expect(card.textContent).toMatch(/Haiku 5\.5 25% \$1\.00/);

    await user.click(weekButton);
    expect(todayButton.getAttribute('aria-pressed')).toBe('false');
    expect(weekButton.getAttribute('aria-pressed')).toBe('true');
    expect(legend()).toEqual([expect.stringMatching(/Sonnet 5\.5.*67%/), expect.stringMatching(/Opus 5\.5.*33%/)]);
    expect(card.textContent).toMatch(/Sonnet 5\.5 67% \$6\.00/);
    expect(card.textContent).toMatch(/Opus 5\.5 33% \$3\.00/);
    expect(card.textContent).not.toMatch(/Haiku/);
  });

  it('shows when the session was last active in the detail panel', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ ...waiting, lastSeenAt: '2026-11-21T17:59:30Z' })] }));
    await user.click(screen.getByRole('button', { name: /copper-lantern/ }));

    const dialog = screen.getByRole('dialog');
    const term = within(dialog).getByText('Last activity');
    expect(term.parentElement?.textContent).toBe('Last activity17:59 · 30s ago');
  });

  it('counts the time in state up each second without a new view', () => {
    vi.useFakeTimers({ now });
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ ...waiting })] }));
    const row = rowOf(screen.getByRole('button', { name: /copper-lantern/ }));
    expect(row.textContent).toContain('waiting 1m 12s (permission prompt)');

    act(() => {
      vi.advanceTimersByTime(3_000);
    });
    expect(row.textContent).toContain('waiting 1m 15s (permission prompt)');
  });

  it('shows names, paths and messages as text, never as markup', () => {
    const hostile = '<img src=x onerror="document.title=1">';
    const { send } = renderApp();
    send(
      viewOf({
        sessions: [sessionOf({ name: hostile, project: hostile, model: hostile })],
        alerts: [alertOf({ message: hostile })],
        accounts: [accountOf({ label: hostile, email: hostile, plan: hostile })],
      }),
    );

    expect(screen.getAllByText(hostile, { exact: false }).length).toBeGreaterThan(0);
    expect(document.querySelector('img')).toBeNull();
  });

  it('does not ask for notification permission until the toggle is clicked', async () => {
    const user = userEvent.setup();
    const notifications = fakeNotifications();
    const { send } = renderApp({ notifications: notifications.api });
    send(viewOf({ alerts: [alertOf()] }));
    expect(notifications.requestPermission).not.toHaveBeenCalled();

    const toggle = screen.getByRole('button', { name: /notifications/i });
    expect(toggle.getAttribute('aria-pressed')).toBe('false');
    await user.click(toggle);

    expect(notifications.requestPermission).toHaveBeenCalledTimes(1);
    expect(toggle.getAttribute('aria-pressed')).toBe('true');
  });

  it('hides the notifications toggle where the browser has none', () => {
    renderApp({ notifications: null });
    expect(screen.queryByRole('button', { name: /notifications/i })).toBeNull();
  });
});

describe('SessionRow', () => {
  function renderRow(fields: Parameters<typeof sessionOf>[0]) {
    const onOpen = vi.fn();
    render(
      <ul>
        <SessionRow session={sessionOf(fields)} now={signal(now)} onOpen={onOpen} />
      </ul>,
    );
    return { row: screen.getByRole('listitem'), button: screen.getByRole('button'), onOpen };
  }

  it('shows the figures of a session', () => {
    const { row } = renderRow({
      ...waiting,
      account: 'Main',
      model: 'Opus 5.5',
      contextPct: 31,
      contextLeft: 138_000,
      share: 0.41,
      costUSD: 9.3,
      subagents: 2,
    });

    for (const text of [
      'Needs you',
      'copper-lantern',
      'Main',
      'Opus 5.5',
      'xhigh',
      '31%',
      '138k left',
      "~41% of Main's last hour",
      '$9.30',
      'waiting 1m 12s (permission prompt)',
      '2 subagents',
    ]) {
      expect(row.textContent).toContain(text);
    }
  });

  it('describes the row by its model', () => {
    renderRow({ model: 'Opus 5.5', effort: 'xhigh' });
    expect(screen.getByRole('button', { description: 'Opus 5.5 · xhigh' })).toBeTruthy();
  });

  it('gives no description when the model is unknown', () => {
    renderRow({ model: '', effort: '' });
    expect(screen.getByRole('button', { description: '' })).toBeTruthy();
  });

  it('leaves out subagents and share when there are none', () => {
    const { row } = renderRow({ subagents: 0, share: 0 });
    expect(row.textContent).not.toMatch(/subagent/);
    expect(row.textContent).not.toMatch(/last hour/);
  });

  it('marks a session that was lost', () => {
    const { row } = renderRow({ state: 'ended', lost: true });
    expect(row.textContent).toContain('lost');
  });

  it('opens on Space as well as on click', async () => {
    const user = userEvent.setup();
    const { button, onOpen } = renderRow({});
    button.focus();
    await user.keyboard(' ');
    await user.click(button);
    expect(onOpen).toHaveBeenCalledTimes(2);
  });
});

describe('AccountCard', () => {
  const week = { usedPct: 93, resetsAt: '2026-11-23T09:00:00Z', observedAt: '2026-11-21T17:59:00Z', projection: null };
  const fiveHour = { usedPct: 38, resetsAt: '2026-11-21T20:10:00Z', observedAt: '2026-11-21T17:59:00Z', projection: null };

  it('hides the 5-hour gauge when the account has no 5-hour window', () => {
    render(<AccountCard range="today" account={accountOf({ fiveHour: null, sevenDay: week })} now={signal(now)} />);
    expect(screen.getByRole('meter', { name: /weekly/i }).getAttribute('aria-valuenow')).toBe('93');
    expect(screen.queryByRole('meter', { name: /5-hour/i })).toBeNull();
  });

  it('shows a gauge for each window the account has', () => {
    render(<AccountCard range="today" account={accountOf({ fiveHour, sevenDay: week })} now={signal(now)} />);
    expect(screen.getByRole('meter', { name: /weekly/i })).toBeTruthy();
    expect(screen.getByRole('meter', { name: /5-hour/i }).getAttribute('aria-valuenow')).toBe('38');
  });

  it('hides a window once its reset time has passed', () => {
    const later = signal(new Date('2026-11-21T20:10:00Z'));
    render(<AccountCard range="today" account={accountOf({ fiveHour, sevenDay: week })} now={later} />);
    expect(screen.queryByRole('meter', { name: /5-hour/i })).toBeNull();
    expect(screen.getByRole('meter', { name: /weekly/i })).toBeTruthy();
  });

  it('shows where each window is heading', () => {
    const runningOut = {
      ...week,
      projection: { ratePerHour: 2.13, atReset: 100, eta: '2026-11-22T14:00:00Z', runsOutBeforeReset: true },
    };
    render(<AccountCard range="today" account={accountOf({ sevenDay: runningOut })} now={signal(now)} />);
    expect(screen.getByText('+2.1%/h · runs out Sun 14:00 · resets Mon 09:00')).toBeTruthy();
  });


  it('shows how fast each window is burning after when it resets', () => {
    const account = accountOf({ fiveHour: { ...fiveHour, pace: 0.41 }, sevenDay: { ...week, pace: 1.44 } });
    render(<AccountCard range="today" account={account} now={signal(now)} />);

    const card = screen.getByRole('article', { name: 'Main' });
    expect(seenText(card)).toMatch(/5-hour\s*38%\s*resets Sat 20:10\s*×0\.4\s*Weekly\s*93%\s*resets Mon 09:00\s*×1\.4/);
  });

  // The tooltip is worded by the figure shown: a fraction of the pace below
  // ×1.0, the pace itself at ×1.0, and faster than it above.
  it.each<[number, string, string, string]>([
    [0.41, '0.4', 'Burning at 0.4× the pace that reaches 100% at reset.', 'Pace 0.4 times'],
    [0.96, '1.0', 'Burning at the pace that reaches 100% at reset.', 'Pace 1.0 times'],
    [1.04, '1.0', 'Burning at the pace that reaches 100% at reset.', 'Pace 1.0 times'],
    [1.05, '1.1', 'Burning 1.1× faster than the pace that reaches 100% at reset.', 'Pace 1.1 times'],
    [1.44, '1.4', 'Burning 1.4× faster than the pace that reaches 100% at reset.', 'Pace 1.4 times'],
    [12.4, '12', 'Burning 12× faster than the pace that reaches 100% at reset.', 'Pace 12 times'],
    [1680, '99+', 'Burning more than 99× faster than the pace that reaches 100% at reset.', 'Pace more than 99 times'],
  ])('explains a pace of %s, shown as ×%s, in a tooltip and to a screen reader in words', (pace, shown, tooltip, spoken) => {
    render(<AccountCard range="today" account={accountOf({ sevenDay: { ...week, pace } })} now={signal(now)} />);

    expect(screen.getByText(`×${shown}`).getAttribute('title')).toBe(tooltip);
    const heard = spokenText(screen.getByRole('article', { name: 'Main' }));
    expect(heard).toContain(`${spoken} the rate that reaches 100% at reset`);
    expect(heard).not.toContain('×');
    expect(heard).not.toContain('99+');
  });

  // The colour follows the figure shown, so equal figures always get equal
  // colours. The inputs sit either side of a rounding edge without resting on
  // a binary tie, except 1.25, which binary holds exactly.
  it.each<[number, string, Tone]>([
    [0.84, '×0.8', 'ok'],
    [0.849, '×0.8', 'ok'],
    [0.851, '×0.9', 'warn'],
    [0.89, '×0.9', 'warn'],
    [0.9, '×0.9', 'warn'],
    [1.2, '×1.2', 'warn'],
    [1.21, '×1.2', 'warn'],
    [1.24, '×1.2', 'warn'],
    [1.249, '×1.2', 'warn'],
    [1.25, '×1.3', 'bad'],
    [1680, '×99+', 'bad'],
  ])('colours a pace of %s, shown as %s, as %s', (pace, shown, tone) => {
    render(<AccountCard range="today" account={accountOf({ sevenDay: { ...week, pace } })} now={signal(now)} />);

    const tones = [...screen.getByText(shown).classList].filter((name) => name.startsWith('tone-'));
    expect(tones).toEqual([`tone-${tone}`]);
  });

  it('shows no pace for a window without one', () => {
    render(<AccountCard range="today" account={accountOf({ fiveHour, sevenDay: week })} now={signal(now)} />);

    const text = screen.getByRole('article', { name: 'Main' }).textContent;
    expect(text).not.toContain('×');
    expect(text).not.toContain('times the rate');
  });

  it("shows an API account's spend against its daily budget, as an estimate", () => {
    render(
      <AccountCard
        range="today"
        account={accountOf({
          label: 'API',
          auth: 'api_key',
          plan: '',
          email: '',
          spendTodayUSD: 8.6,
          spendWeekUSD: 47.6,
          spendMonthUSD: 63.2,
          budgetUSD: 25,
        })}
        now={signal(now)}
      />,
    );

    const today = screen.getByRole('meter', { name: /today/i });
    expect(today.getAttribute('aria-valuetext')).toBe('$8.60 of $25.00');
    const card = screen.getByRole('article', { name: 'API' });
    for (const text of ['$47.60', '$63.20', 'estimated at list price']) {
      expect(card.textContent).toContain(text);
    }
  });

  it("shows the account's model split for today", () => {
    render(
      <AccountCard
        range="today"
        account={accountOf({
          sevenDay: week,
          models: [modelOf({ model: 'claude-opus-5-5', costUSD: 3 }), modelOf({ model: 'claude-haiku-5-5', costUSD: 1 })],
        })}
        now={signal(now)}
      />,
    );
    const card = screen.getByRole('article', { name: 'Main' });
    expect(card.textContent).toContain('Opus 5.5');
    expect(card.textContent).toContain('75%');
    expect(card.textContent).not.toContain('claude-');
  });

  it('says the limits reset once every window has passed its reset time', () => {
    render(<AccountCard range="today" account={accountOf({ fiveHour, sevenDay: null })} now={signal(new Date('2026-11-21T20:10:00Z'))} />);
    expect(screen.queryByRole('meter')).toBeNull();
    expect(screen.getByText('Limits reset; waiting for new figures')).toBeTruthy();
  });

  it('says so when no limits have been reported', () => {
    render(<AccountCard range="today" account={accountOf({ fiveHour: null, sevenDay: null })} now={signal(now)} />);
    expect(screen.getByText('No rate limits reported yet.')).toBeTruthy();
  });

  const onCredits = {
    balanceUSD: 20,
    spentUSD: 6.4,
    remainingUSD: 13.6,
    days: 30,
    onCreditsSince: '2026-11-21T17:42:00Z',
    active: true,
    source: 'estimate',
  };

  it('estimates the credits spent, with a badge while the account is on them', () => {
    render(<AccountCard range="today" account={accountOf({ sevenDay: week, credits: onCredits })} now={signal(now)} />);
    const card = screen.getByRole('article', { name: 'Main' });

    expect(within(card).getByText(wholeText('Credits ≈ $6.40 of $20 used · $13.60 left'))).toBeTruthy();
    const badge = within(card).getByText('On credits');
    // An icon and words, never colour alone.
    expect(badge.querySelector('svg')).not.toBeNull();
    expect(badge.closest('p')?.textContent).toBe('On credits since 17:42');
  });

  // The credits row says the account is on credits; the window says only
  // that it is at its limit, as its gauge shows.
  it('says a window at its limit is at its limit, never that it runs out', () => {
    const atLimit = {
      ...week,
      usedPct: 100,
      projection: { ratePerHour: 2.13, atReset: 100, eta: '2026-11-21T18:00:00Z', runsOutBeforeReset: true },
    };
    render(<AccountCard range="today" account={accountOf({ sevenDay: atLimit, credits: onCredits })} now={signal(now)} />);

    const note = screen.getByRole('meter', { name: /weekly/i }).closest('.gauge')?.querySelector('.note');
    expect(note?.textContent).toBe('at limit · resets Mon 09:00');
    expect(note?.classList.contains('note-bad')).toBe(true);
    expect(seenText(screen.getByRole('article', { name: 'Main' }))).not.toMatch(/runs out/);
  });

  it('shows reported credits as they are, without the estimate mark', () => {
    const reported = { ...onCredits, spentUSD: 314.12, balanceUSD: 500, remainingUSD: 185.88, source: 'reported' };
    render(<AccountCard range="today" account={accountOf({ sevenDay: week, credits: reported })} now={signal(now)} />);

    expect(screen.getByText(wholeText('Credits $314.12 of $500 used · $185.88 left'))).toBeTruthy();
  });

  // What the server sends for an account on credits that has none recorded.
  const unrecorded = { ...onCredits, balanceUSD: 0, spentUSD: 0, remainingUSD: 0, source: 'unrecorded' };
  const nothingRecorded = 'No credits are recorded for this account in config.json, so their spend is not estimated.';

  it('shows On credits on a subscription card with nothing recorded, without figures', () => {
    render(<AccountCard range="today" account={accountOf({ sevenDay: week, credits: unrecorded })} now={signal(now)} />);
    const card = screen.getByRole('article', { name: 'Main' });

    const badge = within(card).getByText('On credits');
    expect(badge.querySelector('svg')).not.toBeNull();
    expect(badge.closest('p')?.textContent).toBe('On credits since 17:42');
    expect(card.querySelector('.credits-figures')).toBeNull();
    expect(card.querySelector('.credits')?.textContent).not.toContain('$');
  });

  it('says no credits are recorded as a plain fact, with nothing to click', () => {
    render(<AccountCard range="today" account={accountOf({ sevenDay: week, credits: unrecorded })} now={signal(now)} />);

    const fact = screen.getByText(nothingRecorded);
    expect(fact.tagName).toBe('P');
    expect(fact.closest('.credits')?.querySelectorAll('a, button, [role]')).toHaveLength(0);
  });

  it('shows the figures as before for estimated and reported credits', () => {
    for (const [source, figures] of [
      ['estimate', 'Credits ≈ $6.40 of $20 used · $13.60 left'],
      ['reported', 'Credits $6.40 of $20 used · $13.60 left'],
    ] as const) {
      const credits = { ...onCredits, source };
      const { unmount } = render(<AccountCard range="today" account={accountOf({ sevenDay: week, credits })} now={signal(now)} />);

      expect(screen.getByText(wholeText(figures))).toBeTruthy();
      expect(screen.getByText('On credits').closest('p')?.textContent).toBe('On credits since 17:42');
      expect(screen.queryByText(nothingRecorded)).toBeNull();
      unmount();
    }
  });

  it('drops the badge while the account is off credits', () => {
    const off = { ...onCredits, active: false, onCreditsSince: null };
    render(<AccountCard range="today" account={accountOf({ sevenDay: week, credits: off })} now={signal(now)} />);

    expect(screen.getByText(wholeText('Credits ≈ $6.40 of $20 used · $13.60 left'))).toBeTruthy();
    expect(screen.queryByText('On credits')).toBeNull();
  });

  it('shows no credits for an account that has none', () => {
    render(<AccountCard range="today" account={accountOf({ sevenDay: week, credits: null })} now={signal(now)} />);

    expect(screen.getByRole('article', { name: 'Main' }).textContent).not.toContain('Credits');
  });

  it.each(['api_key', 'third_party', 'unknown'])('shows no credits for an account that signs in with %s', (auth) => {
    render(<AccountCard range="today" account={accountOf({ label: 'Other', auth, credits: onCredits })} now={signal(now)} />);

    const card = screen.getByRole('article', { name: 'Other' });
    expect(card.textContent).not.toContain('Credits');
    expect(card.textContent).not.toMatch(/on credits/i);
  });

  const unknownSource = 'This page does not know where the figures for these credits come from, so it leaves them out.';

  it('leaves out the figures of credits from a source it does not know, and keeps the badge', () => {
    const credits = { ...onCredits, source: unrecognised };
    render(<AccountCard range="today" account={accountOf({ sevenDay: week, credits })} now={signal(now)} />);

    const card = screen.getByRole('article', { name: 'Main' });
    expect(within(card).getByText(unknownSource)).toBeTruthy();
    expect(card.querySelector('.credits')?.textContent).not.toContain('$');
    expect(within(card).getByText('On credits').closest('p')?.textContent).toBe('On credits since 17:42');
    expect(screen.queryByText(nothingRecorded)).toBeNull();
  });

  it('does not say an account is off credits when it does not know their source', () => {
    const credits = { ...onCredits, active: false, onCreditsSince: null, source: unrecognised };
    render(<AccountCard range="today" account={accountOf({ sevenDay: week, credits })} now={signal(now)} />);
    expect(screen.getByText(unknownSource)).toBeTruthy();
  });

  it('shows an account that signs in a way it does not know with what the server reports', () => {
    const account = accountOf({ auth: unrecognised, plan: '', sevenDay: week, credits: onCredits });
    render(<AccountCard range="today" account={account} now={signal(now)} />);

    const card = screen.getByRole('article', { name: 'Main' });
    expect(within(card).getByText('Unknown sign-in')).toBeTruthy();
    expect(within(card).getByRole('meter', { name: /weekly/i })).toBeTruthy();
    expect(within(card).getByText('On credits')).toBeTruthy();
  });

  it.each([
    ['Estimated from the last 30 days of usage', 30],
    ['Estimated from the last 7 days of usage', 7],
    ['Estimated from the last 1 day of usage', 1],
  ])('says what an estimate is made from: %s', (title, days) => {
    const credits = { ...onCredits, days };
    render(<AccountCard range="today" account={accountOf({ sevenDay: week, credits })} now={signal(now)} />);

    const row = screen.getByText(wholeText('Credits ≈ $6.40 of $20 used · $13.60 left'));
    expect(row.getAttribute('title')).toBe(title);
  });

  it('gives reported figures as the spend limit reports them', () => {
    const reported = { ...onCredits, source: 'reported' };
    render(<AccountCard range="today" account={accountOf({ sevenDay: week, credits: reported })} now={signal(now)} />);

    const row = screen.getByText(wholeText('Credits $6.40 of $20 used · $13.60 left'));
    expect(row.getAttribute('title')).toBe('As the spend limit reports them');
  });
});

describe('Gauge', () => {
  function renderGauge(value: number, heading: number | null = null) {
    render(<Gauge label="Weekly" ownerId="owner" value={value} reading="—" heading={heading} tone="ok" />);
    const meter = screen.getByRole('meter');
    const [fill, ahead] = [...meter.children].map((child) => (child instanceof HTMLElement ? child.style : null));
    return { meter, fill, ahead };
  }

  it.each<[number, string]>([
    [250, '100'],
    [100, '100'],
    [42.5, '42.5'],
    [0, '0'],
    [-5, '0'],
    [Number.NaN, '0'],
    [Number.POSITIVE_INFINITY, '0'],
  ])('draws a value of %s at %s on its 0 to 100 scale', (value, want) => {
    const { meter, fill } = renderGauge(value);
    expect(meter.getAttribute('aria-valuenow')).toBe(want);
    expect(fill?.width).toBe(`${want}%`);
  });

  it('draws the way ahead only up to the end of the bar', () => {
    const { ahead } = renderGauge(50, 300);
    expect(ahead?.left).toBe('50%');
    expect(ahead?.width).toBe('50%');
  });
});

describe('ModelsBar', () => {
  it('asks for the other period when its button is pressed', async () => {
    const user = userEvent.setup();
    const onRange = vi.fn();
    render(<ModelsBar today={[]} week={[]} range="today" onRange={onRange} />);
    await user.click(screen.getByRole('button', { name: '7 days' }));
    expect(onRange).toHaveBeenCalledWith('week');
  });

  it('names models from their IDs', () => {
    render(
      <ModelsBar
        today={[modelOf({ model: 'claude-opus-5-5', costUSD: 3 }), modelOf({ model: 'claude-haiku-5-5-20261001', costUSD: 1 })]}
        week={[]}
        range="today"
        onRange={() => {}}
      />,
    );
    const legend = screen.getAllByRole('listitem').map((item) => item.textContent);
    expect(legend).toEqual([expect.stringMatching(/^Opus 5\.5 75%/), expect.stringMatching(/^Haiku 5\.5 25%/)]);
  });

  it('says when there is no usage yet', () => {
    render(<ModelsBar today={[]} week={[]} range="today" onRange={() => {}} />);
    expect(screen.getByText(/no model usage today/i)).toBeTruthy();
  });
});

describe('createNotifier', () => {
  const needsYou = alertOf();
  const runsOut = alertOf({ kind: 'runs_out', session: '', message: 'Main is on pace to run out' });
  const weekly = alertOf({ kind: 'weekly_threshold', session: '', message: 'Main is at 93%' });
  const onCredits = alertOf({ kind: 'credits_active', session: '', message: 'Main is using usage credits' });

  it('notifies once for each new needs-you, runs-out or credits-active alert', async () => {
    const notifications = fakeNotifications('granted');
    const notifier = createNotifier(notifications.api, memoryOptIn().store);
    await notifier.toggle();
    expect(notifier.state.value).toBe('on');

    // The page's first view, with nothing showing yet.
    notifier.update([]);
    notifier.update([needsYou, weekly]);
    notifier.update([needsYou, weekly]);
    notifier.update([needsYou, runsOut, weekly]);
    notifier.update([needsYou, runsOut, onCredits, weekly]);
    notifier.update([needsYou, runsOut, onCredits, weekly]);
    notifier.update([]);
    notifier.update([alertOf({ since: '2026-11-21T18:05:00Z' })]);
    // Answered and asked again between two views: a new wait, so a new alert.
    notifier.update([alertOf({ since: '2026-11-21T18:09:00Z' })]);

    expect(notifications.shown).toEqual([
      needsYou.message,
      runsOut.message,
      onCredits.message,
      needsYou.message,
      needsYou.message,
    ]);
    expect(notifications.requestPermission).not.toHaveBeenCalled();
  });

  it('stays quiet while off, and about alerts it already knew of when turned on', async () => {
    const notifications = fakeNotifications('granted');
    const notifier = createNotifier(notifications.api, memoryOptIn().store);
    notifier.update([needsYou]);
    await notifier.toggle();
    notifier.update([needsYou]);
    expect(notifications.shown).toEqual([]);

    await notifier.toggle();
    expect(notifier.state.value).toBe('off');
    notifier.update([needsYou, runsOut]);
    expect(notifications.shown).toEqual([]);
  });

  it('never notifies of context, weekly limit, budget or credits-low alerts', async () => {
    const notifications = fakeNotifications('granted');
    const notifier = createNotifier(notifications.api, memoryOptIn().store);
    await notifier.toggle();
    notifier.update([]);

    notifier.update([
      alertOf({ kind: 'context_high', message: 'harbor-api is at 87% of its context window' }),
      alertOf({ kind: 'weekly_threshold', session: '', message: 'Main is at 93% of its weekly limit' }),
      alertOf({ kind: 'budget', session: '', message: 'API has spent its daily budget' }),
      alertOf({ kind: 'credits_low', session: '', message: 'Main has used about $16.40 of its $20.00 in usage credits' }),
    ]);
    expect(notifications.shown).toEqual([]);

    notifier.update([needsYou]);
    expect(notifications.shown).toEqual([needsYou.message]);
  });

  it('never notifies of an alert of a kind the page does not know', async () => {
    const notifications = fakeNotifications('granted');
    const notifier = createNotifier(notifications.api, memoryOptIn().store);
    await notifier.toggle();
    notifier.update([]);
    notifier.update([alertOf({ kind: unrecognised, message: 'harbor-api has run for 12 hours' })]);
    expect(notifications.shown).toEqual([]);
  });

  it('reports blocked when permission is refused', async () => {
    const notifications = fakeNotifications('default', 'denied');
    const notifier = createNotifier(notifications.api, memoryOptIn().store);
    await notifier.toggle();
    expect(notifier.state.value).toBe('blocked');
    expect(createNotifier(fakeNotifications('denied').api, memoryOptIn(true).store).state.value).toBe('blocked');
  });

  it('never notifies of the alerts in the first view, even when turned on before it', async () => {
    const notifications = fakeNotifications('granted');
    const notifier = createNotifier(notifications.api, memoryOptIn().store);
    await notifier.toggle();

    notifier.update([needsYou, runsOut]);
    expect(notifications.shown).toEqual([]);
  });

  it('stays quiet about the alerts showing when it comes back on, and notifies of later ones', () => {
    const notifications = fakeNotifications('granted');
    const notifier = createNotifier(notifications.api, memoryOptIn(true).store);
    expect(notifier.state.value).toBe('on');

    notifier.update([needsYou]);
    expect(notifications.shown).toEqual([]);
    notifier.update([needsYou, runsOut]);
    expect(notifications.shown).toEqual([runsOut.message]);
  });

  it('comes back on when the user turned it on before and the browser still allows it', () => {
    const notifications = fakeNotifications('granted');
    const notifier = createNotifier(notifications.api, memoryOptIn(true).store);
    expect(notifier.state.value).toBe('on');
    expect(notifications.requestPermission).not.toHaveBeenCalled();
  });

  it('stays off after an earlier opt-in when the browser no longer allows it', () => {
    const notifications = fakeNotifications('default');
    expect(createNotifier(notifications.api, memoryOptIn(true).store).state.value).toBe('off');
    expect(notifications.requestPermission).not.toHaveBeenCalled();
  });

  it('remembers each choice', async () => {
    const { store, saved } = memoryOptIn();
    const notifier = createNotifier(fakeNotifications('granted').api, store);
    await notifier.toggle();
    await notifier.toggle();
    expect(saved).toEqual([true, false]);
  });
});

describe('browserOptIn', () => {
  it('keeps the choice in local storage', () => {
    browserOptIn(() => localStorage).save(true);
    expect(browserOptIn(() => localStorage).load()).toBe(true);
    browserOptIn(() => localStorage).save(false);
    expect(browserOptIn(() => localStorage).load()).toBe(false);
  });

  it('works where storage is refused', () => {
    const refused = browserOptIn(() => {
      throw new DOMException('storage is disabled', 'SecurityError');
    });
    expect(refused.load()).toBe(false);
    expect(() => refused.save(true)).not.toThrow();
  });

  it('works where storage is full', () => {
    const full: Storage = {
      length: 0,
      clear: () => {},
      key: () => null,
      getItem: () => null,
      removeItem: () => {},
      setItem: () => {
        throw new DOMException('quota exceeded', 'QuotaExceededError');
      },
    };
    expect(() => browserOptIn(() => full).save(true)).not.toThrow();
  });
});
