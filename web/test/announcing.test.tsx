// @vitest-environment jsdom
import { act, screen } from '@testing-library/preact';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AlertView, SessionView, View } from '../src/api/types';
import { alertOf, sessionOf, viewOf } from './fixtures';
import { fakeNotifications, now, renderApp } from './render';

type Request = { readonly alert: AlertView; readonly session: SessionView };

// A session that waits for the user, and its alert. The server's words leave out
// what the page adds from the session.
function request(name: string, since: string, fields: Record<string, unknown> = {}): Request {
  const session = sessionOf({ id: name, name, state: 'needs_you', waitReason: 'permission prompt', waitSince: since, ...fields });
  return { session, alert: alertOf({ session: name, since, message: `${name} needs you: permission prompt` }) };
}

function asking(...requests: readonly Request[]): View {
  return viewOf({ alerts: requests.map(({ alert }) => alert), sessions: requests.map(({ session }) => session) });
}

const first = '2026-11-21T17:58:00Z';
const later = '2026-11-21T17:59:00Z';
const copper = request('copper-lantern', first, { waitTool: 'Edit', waitTarget: '…/tracker/view.go' });
// It began to wait at the same moment, and is a request of its own all the same.
const tidewater = request('tidewater', first, { waitTool: 'AskUserQuestion' });
const weekly = alertOf({ kind: 'weekly_threshold', session: '', message: 'Main is at 93% of its weekly limit' });

let observer: MutationObserver;
let heard: string[] = [];

// A screen reader says the words of a live region when something is put into
// it. It may miss a region that comes with its words, and knows of none that is
// inert.
function listen(records: readonly MutationRecord[]): void {
  const regions = records
    .filter(({ type, addedNodes }) => type === 'characterData' || addedNodes.length > 0)
    .map(({ target }) => (target instanceof Element ? target : target.parentElement)?.closest('[aria-live], [role="status"]'))
    .filter((region) => region instanceof Element && region.closest('[inert]') === null);
  heard.push(...[...new Set(regions)].map((region) => region?.textContent ?? '').filter((words) => words !== ''));
}

beforeEach(() => {
  heard = [];
  observer = new MutationObserver(listen);
  observer.observe(document.body, { childList: true, characterData: true, subtree: true });
});

afterEach(() => {
  observer.disconnect();
});

// What has been said since the last call.
function said(): readonly string[] {
  listen(observer.takeRecords());
  return heard.splice(0);
}

describe('a screen reader', () => {
  it('hears of a new request by what it is, though the number of alerts stays the same', () => {
    const { send } = renderApp();
    send(asking(copper));
    said();

    send(asking(tidewater));
    expect(said()).toEqual(['tidewater needs you: a question']);
  });

  it('hears what a session asks for next, and a second time when that is the same', () => {
    const { send } = renderApp();
    send(asking(copper));
    said();

    send(asking(request('copper-lantern', later, { waitTool: 'Bash', waitTarget: 'git' })));
    expect(said()).toEqual(['copper-lantern needs you: Bash git']);

    send(asking(request('copper-lantern', '2026-11-21T17:59:30Z', { waitTool: 'Bash', waitTarget: 'git' })));
    expect(said()).toEqual(['copper-lantern needs you: Bash git']);
  });

  it('hears of several new requests at once, and not of the number as well', () => {
    const { send } = renderApp();
    send(viewOf());
    said();

    send(asking(copper, tidewater));
    expect(said()).toEqual(['copper-lantern needs you: Edit …/tracker/view.go. tidewater needs you: a question']);
  });

  it('hears of an account that is about to run out or goes on with credits', () => {
    const { send } = renderApp();
    send(viewOf());
    said();

    const runsOut = alertOf({ kind: 'runs_out', session: '', message: 'Main is on pace to run out of its weekly limit before it resets' });
    send(viewOf({ alerts: [runsOut] }));
    expect(said()).toEqual([runsOut.message]);

    const another = alertOf({ ...runsOut, dir: 'C:/Users/example/.claude-b', message: 'B is on pace to run out of its weekly limit before it resets' });
    send(viewOf({ alerts: [runsOut, another] }));
    expect(said()).toEqual([another.message]);

    const onCredits = alertOf({ kind: 'credits_active', session: '', message: 'Main is using usage credits' });
    send(viewOf({ alerts: [onCredits] }));
    expect(said()).toEqual([onCredits.message]);
  });

  // An account says one limit at a time. Both can have come on pace with the same
  // reading, and so have one date.
  it('hears of the other limit of an account once that one is said', () => {
    const { send } = renderApp();
    send(viewOf());
    const fiveHour = alertOf({
      kind: 'runs_out', session: '', window: 'five_hour', message: 'Main is on pace to run out of its 5-hour limit before it resets',
    });
    send(viewOf({ alerts: [fiveHour] }));
    said();

    const weekly = alertOf({ ...fiveHour, window: 'seven_day', message: 'Main is on pace to run out of its weekly limit before it resets' });
    send(viewOf({ alerts: [weekly] }));
    expect(said()).toEqual([weekly.message]);

    send(viewOf({ alerts: [fiveHour] }));
    expect(said()).toEqual([]);
  });

  it('hears nothing of the alerts that were there as the page loaded', () => {
    const { send } = renderApp();
    send(asking(copper, tidewater));
    expect(said()).toEqual(['Live']);
  });

  it('hears of a request once, however long it waits and whatever else changes', () => {
    vi.useFakeTimers({ now });
    const { send } = renderApp();
    send(viewOf());
    send(asking(copper));
    said();

    act(() => {
      vi.advanceTimersByTime(90_000);
    });
    send(asking(request('copper-lantern', first, { waitTool: 'Edit', waitTarget: '…/tracker/view.go', costUSD: 9 })));
    expect(said()).toEqual([]);
  });

  it('hears nothing again after a reconnect, or after a view that the page could not read', () => {
    const { send, lose, report } = renderApp();
    send(viewOf());
    send(asking(copper));
    said();

    lose();
    expect(said()).toEqual(['Reconnecting']);
    send(asking(copper));
    expect(said()).toEqual(['Live']);

    report('unreadable');
    expect(said()).toEqual(['Not updating']);
    send(asking(copper));
    expect(said()).toEqual(['Live']);
  });

  it('hears of a request that came while the page was behind', () => {
    const { send, report } = renderApp();
    send(asking(copper));
    report('unreadable');
    said();

    send(asking(tidewater));
    expect(said()).toEqual(expect.arrayContaining(['Live', 'tidewater needs you: a question']));
  });

  // A server that starts sends a view without alerts before it has read its
  // history.
  it('hears no request again that a restarted server brings back', () => {
    const { send } = renderApp();
    send(viewOf());
    send(asking(copper));
    said();

    send(viewOf());
    expect(said()).toEqual(['No alerts']);
    send(asking(copper));
    expect(said()).toEqual(['1 alert']);
  });

  it('hears the number when it changes for anything else', () => {
    const { send } = renderApp();
    send(asking(copper));
    said();

    const both = asking(copper);
    send({ ...both, alerts: [...both.alerts, weekly] });
    expect(said()).toEqual(['2 alerts']);
    send(asking(copper));
    expect(said()).toEqual(['1 alert']);
    send(viewOf());
    expect(said()).toEqual(['No alerts']);
  });

  // As the header says none then, because alerts may have come and gone since.
  it('finds no number on the page while it is behind the server', () => {
    const { send, report } = renderApp();
    send(viewOf());
    send(viewOf({ alerts: [weekly] }));
    expect(screen.getAllByText('1 alert')).toHaveLength(2);

    report('unreadable');
    expect(screen.queryByText('1 alert')).toBeNull();
  });

  it('hears of a request while the details of a session are open', async () => {
    const user = userEvent.setup();
    const { send } = renderApp();
    send(asking(copper));
    await user.click(screen.getByRole('button', { name: /copper-lantern/ }));
    said();

    send(asking(copper, tidewater));
    expect(said()).toEqual(['tidewater needs you: a question']);
  });

  it('hears of a request whether notifications are on or off', async () => {
    const user = userEvent.setup();
    const notifications = fakeNotifications('granted');
    const { send } = renderApp({ notifications: notifications.api });
    send(viewOf());
    said();

    send(asking(copper));
    expect(said()).toEqual(['copper-lantern needs you: Edit …/tracker/view.go']);
    await user.click(screen.getByRole('button', { name: /notifications/i }));
    send(asking(tidewater));
    expect(said()).toEqual(['tidewater needs you: a question']);
    expect(notifications.shown).toEqual([tidewater.alert.message]);
  });
});
