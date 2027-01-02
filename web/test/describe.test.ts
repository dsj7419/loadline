import { describe, expect, it } from 'vitest';
import { sessionStates, unrecognised, type SessionState } from '../src/api/types';
import {
  assignmentNote,
  contextLeftText,
  modelText,
  sessionTitle,
  shareOfAccount,
  stateLabels,
  timeInState,
  waitingAlert,
  waitingOn,
} from '../src/model/describe';
import { sessionOf } from './fixtures';

const now = new Date('2026-11-21T18:00:00Z');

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
  it.each<[number, boolean, string | null]>([
    [138_000, false, '· 138k left'],
    [100_000, true, '· about 100k left'],
    [999, false, '· 999 left'],
    [1, false, '· 1 left'],
    [0, false, null],
    [0, true, null],
    [-1, false, null],
  ])('words %s tokens left, estimated: %s, as %s', (contextLeft, contextLeftEstimated, want) => {
    expect(contextLeftText(sessionOf({ contextLeft, contextLeftEstimated }))).toBe(want);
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
    [0.005, "~1% of Main's last hour"],
    [0.996, ">99% of Main's last hour"],
    [0, null],
    [-0.2, null],
  ])('describes a share of %s as %j', (share, want) => {
    expect(shareOfAccount(sessionOf({ share, account: 'Main' }))).toBe(want);
  });
});
