// @vitest-environment jsdom
import { act, screen, within } from '@testing-library/preact';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { sessionStates, unrecognised } from '../src/api/types';
import { stateLabels } from '../src/model/describe';
import type { StreamStatus } from '../src/model/stream';
import { accountOf, alertOf, modelOf, sessionOf, viewOf } from './fixtures';
import { fakeNotifications, linkText, now, pressKey, renderApp, rendered, rowOf, sessionsRegion, waiting } from './render';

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

  it('colors limits and context windows by where their alerts fire', () => {
    const week = { usedPct: 65, resetsAt: '2026-11-23T09:00:00Z', observedAt: '2026-11-21T17:59:00Z', projection: null };
    const { send } = renderApp();
    const view = { accounts: [accountOf({ sevenDay: week })], sessions: [sessionOf({ contextPct: 55 })] };

    send(viewOf({ ...view, alertsAt: { weeklyPct: 90, contextPct: 50 } }));
    expect(tones()).toEqual({ weekly: 'gauge tone-ok', context: 'ctx tone-bad' });

    send(viewOf({ ...view, alertsAt: { weeklyPct: 60, contextPct: 85 } }));
    expect(tones()).toEqual({ weekly: 'gauge tone-bad', context: 'ctx tone-ok' });

    function tones() {
      return {
        weekly: screen.getByRole('meter', { name: /weekly/i }).closest('.gauge')?.className,
        context: within(sessionsRegion()).getByText('55%').closest('.ctx')?.className,
      };
    }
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

  it('puts focus back on the row without having the browser scroll to it', () => {
    const focus = vi.spyOn(HTMLElement.prototype, 'focus');
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ id: 's1', name: 's1' }), sessionOf({ id: 's2', name: 's2', startedAt: '2026-11-21T17:30:00Z' })] }));
    screen.getByRole('button', { name: / s1 / }).focus();
    focus.mockClear();

    send(viewOf({ sessions: [sessionOf({ id: 's1', name: 's1', state: 'needs_you' }), sessionOf({ id: 's2', name: 's2' })] }));
    expect(document.activeElement).toBe(screen.getByRole('button', { name: / s1 / }));
    expect(focus.mock.calls).toEqual([[{ preventScroll: true }]]);
  });

  it('moves focus to the Sessions heading when the focused session leaves the view, without having the browser scroll to it', () => {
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

  it('names what a waiting session is waiting on in the detail panel', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ ...waiting, waitTool: 'Edit' })] }));
    await user.click(screen.getByRole('button', { name: /copper-lantern/ }));

    const dialog = screen.getByRole('dialog');
    const term = within(dialog).getByText('Waiting on');
    expect(term.nextElementSibling?.textContent).toBe('Edit');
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

  // A screen reader hears of it in one place, which says what is new as well.
  it('shows the number of alerts without announcing it there', () => {
    const { send } = renderApp();
    send(viewOf({ alerts: [alertOf(), alertOf({ kind: 'runs_out', session: '' })] }));
    expect(screen.getByText('2 alerts').closest('[aria-live], [role="status"]')).toBeNull();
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

  it("says what a waiting session's alert is waiting on, as its row does", () => {
    const { send } = renderApp();
    send(
      viewOf({
        sessions: [sessionOf({ ...waiting, waitTool: 'Edit', waitTarget: '…/tracker/view.go' })],
        alerts: [alertOf({ session: 'waiting-1', message: 'copper-lantern needs you: permission prompt' })],
      }),
    );

    const alert = within(screen.getByRole('region', { name: /alerts/i })).getByRole('listitem');
    expect(alert.querySelector('.alert-message')?.textContent).toBe('copper-lantern needs you: Edit …/tracker/view.go');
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
    expect(items.map((item) => item.querySelector('.alert-kind')?.textContent)).toEqual(['On credits', 'Nearly spent']);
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

  it('says it is reconnecting and showing the last update, once it has a view', () => {
    const { send, lose } = renderApp();
    // Before any view there is nothing to show, so the page waits instead.
    lose('reconnecting');
    expect(screen.queryByText('Reconnecting. Showing the last update.')).toBeNull();
    expect(screen.getByText(/waiting for the loadline server/i)).toBeTruthy();

    send(viewOf({ sessions: [sessionOf({ ...waiting })] }));
    lose('reconnecting');
    expect(screen.getByText('Reconnecting. Showing the last update.').closest('.notice')).not.toBeNull();
  });

  const cannotRead: readonly [StreamStatus, string][] = [
    ['outdated', 'This page is from another version than the Loadline server. Reload to see live data.'],
    ['unreadable', 'The Loadline server sent something this page cannot read.'],
    ['replaced', "A demo runs in the Loadline server's place. End it to get your sessions back, or reload to see it."],
  ];

  it.each(cannotRead)('says so while it is %s, with a button to reload, and keeps the last data', async (status, text) => {
    const user = userEvent.setup();
    const { send, report, reload } = renderApp();
    send(viewOf({ sessions: [sessionOf({ ...waiting })], alerts: [alertOf()] }));
    expect(screen.queryByRole('button', { name: 'Reload' })).toBeNull();

    report(status);
    expect(screen.getByRole('alert').textContent).toBe(text);
    expect(linkText()).toBe('Not updating');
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

  it('says that the history is off while the server does, in a live region that was there before', () => {
    const { send } = renderApp();
    const regions = screen.getAllByRole('status');
    send(viewOf());
    expect(screen.queryByText(/history is off/)).toBeNull();

    send(viewOf({ historyOff: true }));
    const line = screen.getByText(/history is off/);
    expect(line.textContent).toBe(
      'The history is off. Totals count only since the server started, and are lost when it stops. loadline.log in the data directory says why.',
    );
    expect(regions).toContain(line);

    send(viewOf({ historyOff: false }));
    expect(line.textContent).toBe('');
    expect(line.closest('.notice')).toBeNull();
  });

  it('claims no count when it is signed out after a view it could not read', () => {
    const { send, report } = renderApp();
    send(viewOf({ alerts: [alertOf()] }));
    report('outdated');
    report('reconnecting');
    report('signed_out');
    expect(document.title).toBe('Not updating · Loadline');
    expect(screen.queryByText('1 alert')).toBeNull();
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
      ['replaced', true],
    ])('says in them, and there alone, that they are out of date: %s, %s', async (status, outOfDate) => {
      const { report, dialog } = await openDetails();
      report(status);
      const notices = [...document.querySelectorAll('.notice:not(.notice-quiet)')];
      expect(notices.map((notice) => dialog.contains(notice))).toEqual(outOfDate ? [true] : []);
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

  it('shows a session in a state it does not know without a claim or an alert color', async () => {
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
    expect(within(screen.getByRole('banner')).getByText('1 alert')).toBeTruthy();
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

  it("shows the last activity from the session's own events", async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    // A poll listed it just now, long after it last did something.
    const seen = { lastActivityAt: '2026-11-21T17:59:30Z', lastSeenAt: '2026-11-21T18:00:00Z' };
    send(viewOf({ sessions: [sessionOf({ ...waiting, ...seen })] }));
    await user.click(screen.getByRole('button', { name: /copper-lantern/ }));

    const fact = within(screen.getByRole('dialog')).getByText('Last activity').parentElement;
    expect(fact?.textContent).toBe('Last activity17:59 · 30s ago');
    expect(fact?.querySelector('time')?.dateTime).toBe('2026-11-21T17:59:30Z');
  });

  it.each([
    ['exited instead of a process ID', { pid: 0, exited: true }, 'exited'],
    ['the process ID of a session that runs', { pid: 4242, exited: false }, '4242'],
    ['a dash while the process is unknown', { pid: 0, exited: false }, '—'],
  ])('shows %s', async (_, process, text) => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(viewOf({ sessions: [sessionOf({ ...waiting, state: 'error', ...process })] }));
    await user.click(screen.getByRole('button', { name: 'Error copper-lantern Main' }));

    const fact = within(screen.getByRole('dialog')).getByText('Process').parentElement;
    expect(fact?.textContent).toBe(`Process${text}`);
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

  it('shows no alert count, and the plain title, before the first view', () => {
    const { drawFavicon } = renderApp();
    expect(document.title).toBe('Loadline');
    expect(document.querySelector('.alert-count')).toBeNull();
    expect(screen.queryByText('No alerts')).toBeNull();
    expect(drawFavicon).toHaveBeenLastCalledWith(false);
  });

  it('follows the notification choice another tab turned on, without asking permission here', () => {
    const notifications = fakeNotifications('granted');
    renderApp({ notifications: notifications.api });
    const toggle = () => screen.getByRole('button', { name: /notifications/i });
    expect(toggle().getAttribute('aria-pressed')).toBe('false');

    localStorage.setItem('loadline.notifications', 'on');
    act(() => {
      window.dispatchEvent(new StorageEvent('storage', { key: 'loadline.notifications' }));
    });

    expect(toggle().getAttribute('aria-pressed')).toBe('true');
    expect(notifications.requestPermission).not.toHaveBeenCalled();
  });

  it('follows the notification choice another tab turned off', async () => {
    const user = userEvent.setup();
    const notifications = fakeNotifications('granted');
    renderApp({ notifications: notifications.api });
    const toggle = () => screen.getByRole('button', { name: /notifications/i });
    await user.click(toggle());
    expect(toggle().getAttribute('aria-pressed')).toBe('true');

    localStorage.setItem('loadline.notifications', 'off');
    act(() => {
      window.dispatchEvent(new StorageEvent('storage', { key: 'loadline.notifications' }));
    });
    expect(toggle().getAttribute('aria-pressed')).toBe('false');
  });

  it('turns notifications off when another tab clears storage, and not for a key of something else', async () => {
    const user = userEvent.setup();
    renderApp({ notifications: fakeNotifications('granted').api });
    const toggle = () => screen.getByRole('button', { name: /notifications/i });
    await user.click(toggle());

    localStorage.clear();
    act(() => {
      window.dispatchEvent(new StorageEvent('storage', { key: 'another-key' }));
    });
    expect(toggle().getAttribute('aria-pressed')).toBe('true');
    act(() => {
      window.dispatchEvent(new StorageEvent('storage', { key: null }));
    });
    expect(toggle().getAttribute('aria-pressed')).toBe('false');
  });

  it('does not notify of alerts already showing when another tab turns notifications on', () => {
    const notifications = fakeNotifications('granted');
    const { send } = renderApp({ notifications: notifications.api });
    send(viewOf({ alerts: [alertOf()] }));

    localStorage.setItem('loadline.notifications', 'on');
    act(() => {
      window.dispatchEvent(new StorageEvent('storage', { key: 'loadline.notifications' }));
    });
    send(viewOf({ alerts: [alertOf()] }));

    expect(notifications.shown).toEqual([]);
  });
});
