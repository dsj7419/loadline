// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { unrecognised, type AlertView } from '../src/api/types';
import { createNotifier, type Notifier, type OptInStore } from '../src/components/Notifier';
import { createAlertWatch } from '../src/model/alerts';
import { alertOf, viewOf } from './fixtures';
import { fakeNotifications, memoryOptIn } from './render';

// Returns a function that takes each view's alerts to the notifier, as the page
// does.
function following(notifier: Notifier): (alerts: readonly AlertView[]) => void {
  const watchAlerts = createAlertWatch();
  return (alerts) => notifier.notify(watchAlerts(viewOf({ alerts })).fresh);
}

describe('createNotifier', () => {
  const needsYou = alertOf();
  const runsOut = alertOf({ kind: 'runs_out', session: '', message: 'Main is on pace to run out' });
  const weekly = alertOf({ kind: 'weekly_threshold', session: '', message: 'Main is at 93%' });
  const onCredits = alertOf({ kind: 'credits_active', session: '', message: 'Main is using usage credits' });

  it('notifies once for each new needs-you, runs-out or credits-active alert', async () => {
    const notifications = fakeNotifications('granted');
    const notifier = createNotifier(notifications.api, memoryOptIn().store);
    const update = following(notifier);
    await notifier.toggle();
    expect(notifier.state.value).toBe('on');

    // The page's first view, with nothing showing yet.
    update([]);
    update([needsYou, weekly]);
    update([needsYou, weekly]);
    update([needsYou, runsOut, weekly]);
    update([needsYou, runsOut, onCredits, weekly]);
    update([needsYou, runsOut, onCredits, weekly]);
    update([]);
    update([alertOf({ since: '2026-11-21T18:05:00Z' })]);
    // Answered and asked again between two views: a new wait, so a new alert.
    update([alertOf({ since: '2026-11-21T18:09:00Z' })]);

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
    const update = following(notifier);
    update([needsYou]);
    await notifier.toggle();
    update([needsYou]);
    expect(notifications.shown).toEqual([]);

    await notifier.toggle();
    expect(notifier.state.value).toBe('off');
    update([needsYou, runsOut]);
    expect(notifications.shown).toEqual([]);
  });

  it('never notifies of context, weekly limit, budget or credits-low alerts', async () => {
    const notifications = fakeNotifications('granted');
    const notifier = createNotifier(notifications.api, memoryOptIn().store);
    const update = following(notifier);
    await notifier.toggle();
    update([]);

    update([
      alertOf({ kind: 'context_high', message: 'harbor-api is at 87% of its context window' }),
      alertOf({ kind: 'weekly_threshold', session: '', message: 'Main is at 93% of its weekly limit' }),
      alertOf({ kind: 'budget', session: '', message: 'API has spent its daily budget' }),
      alertOf({ kind: 'credits_low', session: '', message: 'Main has used about $16.40 of its $20.00 in usage credits' }),
    ]);
    expect(notifications.shown).toEqual([]);

    update([needsYou]);
    expect(notifications.shown).toEqual([needsYou.message]);
  });

  it('never notifies of an alert of a kind the page does not know', async () => {
    const notifications = fakeNotifications('granted');
    const notifier = createNotifier(notifications.api, memoryOptIn().store);
    const update = following(notifier);
    await notifier.toggle();
    update([]);
    update([alertOf({ kind: unrecognised, message: 'harbor-api has run for 12 hours' })]);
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
    const update = following(notifier);
    await notifier.toggle();

    update([needsYou, runsOut]);
    expect(notifications.shown).toEqual([]);
  });

  it('stays quiet about the alerts showing when it comes back on, and notifies of later ones', () => {
    const notifications = fakeNotifications('granted');
    const notifier = createNotifier(notifications.api, memoryOptIn(true).store);
    const update = following(notifier);
    expect(notifier.state.value).toBe('on');

    update([needsYou]);
    expect(notifications.shown).toEqual([]);
    update([needsYou, runsOut]);
    expect(notifications.shown).toEqual([runsOut.message]);
  });

  // The history keeps times to the millisecond, and a server that starts sends
  // a view without alerts before it has read them.
  it('does not notify again of an alert that a restarted server brings back', () => {
    const notifications = fakeNotifications('granted');
    const notifier = createNotifier(notifications.api, memoryOptIn(true).store);
    const update = following(notifier);
    update([]);
    update([alertOf({ since: '2026-11-21T18:05:00.123456789Z' })]);
    expect(notifications.shown).toHaveLength(1);

    update([]);
    update([alertOf({ since: '2026-11-21T18:05:00.123Z' })]);
    expect(notifications.shown).toHaveLength(1);

    update([alertOf({ since: '2026-11-21T18:05:00.124Z' })]);
    expect(notifications.shown).toHaveLength(2);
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

  it('follows the choice another tab made, without asking permission or re-alerting', () => {
    const notifications = fakeNotifications('granted');
    let on = false;
    const store: OptInStore = {
      load: () => on,
      save: (value) => {
        on = value;
      },
    };
    const notifier = createNotifier(notifications.api, store);
    const update = following(notifier);
    expect(notifier.state.value).toBe('off');

    // The baseline: an alert already showing when the other tab turns them on.
    update([needsYou]);
    on = true;
    notifier.sync();
    expect(notifier.state.value).toBe('on');
    expect(notifications.requestPermission).not.toHaveBeenCalled();

    update([needsYou]);
    expect(notifications.shown).toEqual([]);
    update([needsYou, runsOut]);
    expect(notifications.shown).toEqual([runsOut.message]);

    on = false;
    notifier.sync();
    expect(notifier.state.value).toBe('off');
  });

  it('stays blocked when syncing a choice the browser no longer allows', () => {
    const notifier = createNotifier(fakeNotifications('denied').api, memoryOptIn(true).store);
    expect(notifier.state.value).toBe('blocked');
    notifier.sync();
    expect(notifier.state.value).toBe('blocked');
  });

  it('remembers each choice', async () => {
    const { store, saved } = memoryOptIn();
    const notifier = createNotifier(fakeNotifications('granted').api, store);
    await notifier.toggle();
    await notifier.toggle();
    expect(saved).toEqual([true, false]);
  });
});
