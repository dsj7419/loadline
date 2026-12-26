import { describe, expect, it } from 'vitest';
import { sessionStates, unrecognised, type SessionState } from '../src/api/types';
import {
  assignmentNote,
  contextLeftText,
  isCurrent,
  modelText,
  sessionTitle,
  shareOfAccount,
  stateLabels,
  timeInState,
  waitingAlert,
  waitingOn,
  windowNote,
} from '../src/model/describe';
import { accountOf, sessionOf } from './fixtures';

// A Saturday. Tests run in UTC, so local times read as written.
const now = new Date('2026-11-21T18:00:00Z');

function windowOf(fields: Record<string, unknown>) {
  const week = accountOf({
    sevenDay: { usedPct: 93, resetsAt: '2026-11-23T09:00:00Z', observedAt: '2026-11-21T17:59:00Z', projection: null, ...fields },
  }).sevenDay;
  if (week === null) {
    throw new Error('the fixture lost its window');
  }
  return week;
}

describe('stateLabels', () => {
  it('names every state', () => {
    for (const state of sessionStates) {
      expect(stateLabels[state]).toMatch(/^[A-Z][a-z]+( [a-z]+)?$/);
    }
    expect(stateLabels.needs_you).toBe('Needs you');
    expect(stateLabels[unrecognised]).toBe('Unknown state');
  });
});

describe('sessionTitle', () => {
  it('is the name, or the start of the ID for a session without one', () => {
    expect(sessionTitle(sessionOf({ name: 'harbor-api' }))).toBe('harbor-api');
    expect(sessionTitle(sessionOf({ name: '', id: '6d1f0c2a-41b7-4e5d' }))).toBe('6d1f0c2a');
  });
});

describe('modelText', () => {
  it.each<[string, string, string, string | null]>([
    ['Opus 5.5', 'xhigh', 'Opus 5.5', '· xhigh'],
    ['claude-opus-5-5', 'high', 'Opus 5.5', '· high'],
    ['Opus 5.5', '', 'Opus 5.5', null],
    ['', 'high', '—', '· high'],
    ['', '', '—', null],
  ])('words model "%s" with effort "%s" as %s and %s', (model, effort, wantModel, wantEffort) => {
    expect(modelText(sessionOf({ model, effort }))).toEqual({ model: wantModel, effort: wantEffort });
  });
});

describe('contextLeftText', () => {
  it.each<[number, string | null]>([
    [138_000, '· 138k left'],
    [999, '· 999 left'],
    [1, '· 1 left'],
    [0, null],
    [-1, null],
  ])('words %s tokens left as %s', (left, want) => {
    expect(contextLeftText(left)).toBe(want);
  });
});

describe('timeInState', () => {
  it.each<[SessionState, string, string]>([
    ['needs_you', 'permission prompt', 'waiting 1m 12s (permission prompt)'],
    ['needs_you', '', 'waiting 1m 12s'],
    ['working', '', 'working 1m 12s'],
    ['compacting', '', 'compacting 1m 12s'],
    ['idle', '', 'idle 1m 12s'],
    ['starting', '', 'starting 1m 12s'],
    ['error', '', 'failed 1m 12s'],
    ['parked', '', 'parked 1m ago'],
    ['ended', '', 'ended 1m ago'],
    [unrecognised, 'something new', 'in this state 1m 12s'],
  ])('describes a %s session waiting for %j as %s', (state, waitReason, want) => {
    expect(timeInState(sessionOf({ state, waitReason, stateAt: '2026-11-21T17:58:48Z' }), now)).toBe(want);
  });

  it('counts no time when the browser clock is behind the server', () => {
    expect(timeInState(sessionOf({ state: 'working', stateAt: '2026-11-21T18:00:05Z' }), now)).toBe('working 0s');
  });

  it('counts no wait when the browser clock is behind the server', () => {
    const waiting = sessionOf({ state: 'needs_you', stateAt: '2026-11-21T18:00:02Z', waitSince: null, waitReason: '' });
    expect(timeInState(waiting, now)).toBe('waiting 0s');
  });

  it('shows a dash for the time when now is not a time', () => {
    expect(timeInState(sessionOf({ state: 'idle' }), new Date(Number.NaN))).toBe('idle —');
  });

  it('shows how long since the latest prompt, not since the session began waiting', () => {
    const session = sessionOf({ state: 'needs_you', stateAt: '2026-11-21T17:50:00Z', waitSince: '2026-11-21T17:58:48Z' });
    expect(timeInState(session, now)).toBe('waiting 1m 12s');
  });

  it('falls back to the state\'s time when waitSince is null', () => {
    const session = sessionOf({ state: 'needs_you', stateAt: '2026-11-21T17:58:48Z', waitSince: null });
    expect(timeInState(session, now)).toBe('waiting 1m 12s');
  });

  it('carries the waiting tool and its target', () => {
    const session = sessionOf({ state: 'needs_you', stateAt: '2026-11-21T17:58:48Z', waitTool: 'Edit', waitTarget: '…/tracker/view.go' });
    expect(timeInState(session, now)).toBe('waiting 1m 12s (Edit …/tracker/view.go)');
  });
});

describe('waitingOn', () => {
  it('names a question without its text', () => {
    expect(waitingOn(sessionOf({ state: 'needs_you', waitTool: 'AskUserQuestion' }))).toBe('a question');
  });

  it('shows only the reason when there is no tool', () => {
    expect(waitingOn(sessionOf({ state: 'needs_you', waitTool: '', waitReason: 'permission prompt' }))).toBe('permission prompt');
    const nothing = waitingOn(sessionOf({ state: 'needs_you', waitTool: '', waitReason: '' }));
    expect(nothing).toBe('');
    expect(nothing).not.toMatch(/unknown/i);
  });

  it('names the tool and the target it is for', () => {
    expect(waitingOn(sessionOf({ state: 'needs_you', waitTool: 'Edit', waitTarget: '…/tracker/view.go' }))).toBe('Edit …/tracker/view.go');
  });

  it('shows the tool alone when the prompt names no target', () => {
    expect(waitingOn(sessionOf({ state: 'needs_you', waitTool: 'Bash', waitTarget: '' }))).toBe('Bash');
  });

  it('names a tool-less prompt by its reason, ignoring a target that cannot be its', () => {
    expect(waitingOn(sessionOf({ state: 'needs_you', waitTool: '', waitTarget: '…/x', waitReason: 'permission prompt' }))).toBe(
      'permission prompt',
    );
  });

  it('leaves a question its name even were a target sent', () => {
    expect(waitingOn(sessionOf({ state: 'needs_you', waitTool: 'AskUserQuestion', waitTarget: 'ignored' }))).toBe('a question');
  });
});

describe('waitingAlert', () => {
  it('names the session and what it waits on', () => {
    const session = sessionOf({ name: 'copper-lantern', state: 'needs_you', waitTool: 'Edit', waitTarget: '…/tracker/view.go' });
    expect(waitingAlert(session)).toBe('copper-lantern needs you: Edit …/tracker/view.go');
  });

  it('says only that the session needs the user when it can name nothing', () => {
    const session = sessionOf({ name: 'copper-lantern', state: 'needs_you', waitTool: '', waitReason: '' });
    expect(waitingAlert(session)).toBe('copper-lantern needs you');
  });
});

describe('assignmentNote', () => {
  it('states a session that runs on another account than its project is assigned to', () => {
    expect(assignmentNote(sessionOf({ account: 'Main', assignedAccount: 'B', mismatch: true }))).toBe(
      'runs on Main; project assigned to B',
    );
  });

  it('is null when the session runs on its project account, or none is assigned', () => {
    expect(assignmentNote(sessionOf({ account: 'Main', assignedAccount: 'Main', mismatch: false }))).toBeNull();
    expect(assignmentNote(sessionOf({ account: 'Main', assignedAccount: '', mismatch: false }))).toBeNull();
  });
});

describe('shareOfAccount', () => {
  it.each<[number, string | null]>([
    [0.41, "~41% of Main's last hour"],
    [1, "~100% of Main's last hour"],
    [0.004, "<1% of Main's last hour"],
    [0, null],
    [-0.2, null],
  ])('describes a share of %s as %j', (share, want) => {
    expect(shareOfAccount(sessionOf({ share, account: 'Main' }))).toBe(want);
  });
});

describe('windowNote', () => {
  it('gives the burn rate, when it runs out and when it resets for a window that runs out first', () => {
    const w = windowOf({
      projection: { ratePerHour: 2.13, atReset: 100, eta: '2026-11-22T14:00:00Z', runsOutBeforeReset: true },
    });
    expect(windowNote(w, now)).toEqual({ text: '+2.1%/h · runs out Sun 14:00 · resets Mon 09:00', runsOut: true });
  });

  // A window at or past its limit has run out already rather than being on
  // pace to, and its burn rate no longer says anything.
  it.each([100, 120])('says a window at %d percent is at its limit, and when it resets', (usedPct) => {
    const w = windowOf({
      usedPct,
      projection: { ratePerHour: 2.13, atReset: 100, eta: '2026-11-21T18:00:00Z', runsOutBeforeReset: true },
    });
    expect(windowNote(w, now)).toEqual({ text: 'at limit · resets Mon 09:00', runsOut: true });
  });

  it('says a window is at its limit while its trend is unknown, or its reset', () => {
    expect(windowNote(windowOf({ usedPct: 100 }), now)).toEqual({ text: 'at limit · resets Mon 09:00', runsOut: true });
    expect(windowNote(windowOf({ usedPct: 100, resetsAt: null }), now)).toEqual({ text: 'at limit', runsOut: true });
  });

  it('gives a window just short of its limit when it runs out', () => {
    const w = windowOf({
      usedPct: 99.9,
      projection: { ratePerHour: 2.13, atReset: 100, eta: '2026-11-21T18:03:00Z', runsOutBeforeReset: true },
    });
    expect(windowNote(w, now)?.text).toBe('+2.1%/h · runs out in 3m · resets Mon 09:00');
  });

  it('gives when it resets and where it is heading for a window on pace', () => {
    const w = windowOf({
      resetsAt: '2026-11-27T14:00:00Z',
      projection: { ratePerHour: 0.3, atReset: 22.4, eta: '2026-12-04T00:00:00Z', runsOutBeforeReset: false },
    });
    expect(windowNote(w, now)).toEqual({ text: 'resets Fri 14:00 · +0.3%/h · on pace for 22% at reset', runsOut: false });
  });

  it('leaves the rate out when usage is not rising', () => {
    const w = windowOf({ projection: { ratePerHour: 0, atReset: 93, eta: null, runsOutBeforeReset: false } });
    expect(windowNote(w, now)).toEqual({ text: 'resets Mon 09:00 · on pace for 93% at reset', runsOut: false });
  });

  it('gives only the reset while the trend is unknown', () => {
    expect(windowNote(windowOf({}), now)).toEqual({ text: 'resets Mon 09:00', runsOut: false });
  });

  it('gives nothing without a reset time or a trend', () => {
    expect(windowNote(windowOf({ resetsAt: null }), now)).toBeNull();
  });

  it('counts down a reset within the hour', () => {
    expect(windowNote(windowOf({ resetsAt: '2026-11-21T18:42:00Z' }), now)?.text).toBe('resets in 42m');
  });
});

describe('isCurrent', () => {
  it.each<[string | null, boolean]>([
    ['2026-11-21T18:00:01Z', true],
    ['2026-11-21T18:00:00Z', false],
    ['2026-11-21T12:00:00Z', false],
    [null, true],
  ])('holds a window resetting at %s current: %s', (resetsAt, want) => {
    expect(isCurrent(windowOf({ resetsAt }), now)).toBe(want);
  });
});
