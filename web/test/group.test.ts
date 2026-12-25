import { describe, expect, it } from 'vitest';
import { sessionStates, unrecognised, type SessionState } from '../src/api/types';
import { groupFor, groupSessions, neighbourOf, type GroupKey } from '../src/model/group';
import { sessionOf } from './fixtures';

function summary(groups: ReturnType<typeof groupSessions>): [GroupKey, string, string[]][] {
  return groups.map(({ key, label, sessions }) => [key, label, sessions.map(({ id }) => id)]);
}

// When the server made the view.
const now = new Date('2026-11-21T18:00:00Z');

describe('groupSessions', () => {
  // A state the page does not know may be one that cannot wait, so its group
  // stands above those that can.
  it('orders the groups needs you, working, other, idle, parked, ended', () => {
    const sessions = [
      sessionOf({ id: 'u', state: unrecognised }),
      sessionOf({ id: 'e', state: 'ended' }),
      sessionOf({ id: 'i', state: 'idle' }),
      sessionOf({ id: 'p', state: 'parked' }),
      sessionOf({ id: 'w', state: 'working' }),
      sessionOf({ id: 'n', state: 'needs_you' }),
    ];
    expect(summary(groupSessions(sessions, now))).toEqual([
      ['needs_you', 'Needs you', ['n']],
      ['working', 'Working', ['w']],
      ['other', 'Other', ['u']],
      ['idle', 'Idle', ['i']],
      ['parked', 'Parked', ['p']],
      ['ended', 'Ended', ['e']],
    ]);
  });

  it.each<[SessionState, GroupKey]>([
    ['needs_you', 'needs_you'],
    ['error', 'needs_you'],
    ['working', 'working'],
    ['compacting', 'working'],
    ['idle', 'idle'],
    ['starting', 'idle'],
    ['parked', 'parked'],
    ['ended', 'ended'],
    [unrecognised, 'other'],
  ])('puts a %s session under %s', (state, key) => {
    expect(groupSessions([sessionOf({ state })], now).map((group) => group.key)).toEqual([key]);
  });

  it('keeps a failed session that still has its process in Needs you', () => {
    const failed = sessionOf({ state: 'error', exited: false, stateAt: '2026-11-20T18:00:00Z' });
    expect(groupFor(failed, now)).toBe('needs_you');
  });

  it('keeps a failed session whose process exited in Needs you for an hour, then Ended', () => {
    const failedAt = (stateAt: string) => sessionOf({ state: 'error', exited: true, stateAt });
    expect(groupFor(failedAt('2026-11-21T18:00:00Z'), now)).toBe('needs_you');
    expect(groupFor(failedAt('2026-11-21T17:00:00.001Z'), now)).toBe('needs_you');
    expect(groupFor(failedAt('2026-11-21T17:00:00Z'), now)).toBe('ended');
    expect(groupFor(failedAt('2026-11-20T18:30:00Z'), now)).toBe('ended');
  });

  it('keeps a failure ahead of the clock, as after the clock was set back, in Needs you', () => {
    expect(groupFor(sessionOf({ state: 'error', exited: true, stateAt: '2026-11-21T20:00:00Z' }), now)).toBe('needs_you');
  });

  it('groups a session in any other state alike, whether its process exited or not, and however long ago', () => {
    for (const state of sessionStates.filter((s) => s !== 'error')) {
      const old = { state, stateAt: '2026-11-20T18:30:00Z' };
      expect(groupFor(sessionOf({ ...old, exited: true }), now)).toBe(groupFor(sessionOf({ ...old, exited: false }), now));
    }
  });

  it('keeps every session, whatever its state', () => {
    const sessions = sessionStates.map((state) => sessionOf({ id: state, state }));
    const grouped = groupSessions(sessions, now).flatMap((group) => group.sessions.map(({ id }) => id));
    expect(grouped.sort()).toEqual([...sessionStates].sort());
  });

  it('orders each group by when its sessions started, newest first, then by ID', () => {
    const sessions = [
      sessionOf({ id: 'old', state: 'working', startedAt: '2026-11-21T15:00:00Z' }),
      sessionOf({ id: 'b-new', state: 'compacting', startedAt: '2026-11-21T17:00:00Z' }),
      sessionOf({ id: 'n', state: 'needs_you' }),
      sessionOf({ id: 'a-new', state: 'working', startedAt: '2026-11-21T17:00:00Z' }),
      sessionOf({ id: 'mid', state: 'working', startedAt: '2026-11-21T16:00:00Z' }),
    ];
    expect(summary(groupSessions(sessions, now))).toEqual([
      ['needs_you', 'Needs you', ['n']],
      ['working', 'Working', ['a-new', 'b-new', 'mid', 'old']],
    ]);
  });

  it('ignores the order the server lists sessions in, which moves with every status line', () => {
    const first = sessionOf({ id: 'first', state: 'idle', startedAt: '2026-11-21T17:00:00Z', lastSeenAt: '2026-11-21T17:59:00Z' });
    const second = sessionOf({ id: 'second', state: 'idle', startedAt: '2026-11-21T16:00:00Z', lastSeenAt: '2026-11-21T18:00:00Z' });
    const seenLater = sessionOf({ id: 'first', state: 'idle', startedAt: '2026-11-21T17:00:00Z', lastSeenAt: '2026-11-21T18:00:05Z' });

    expect(summary(groupSessions([second, first], now))).toEqual([['idle', 'Idle', ['first', 'second']]]);
    expect(summary(groupSessions([seenLater, second], now))).toEqual([['idle', 'Idle', ['first', 'second']]]);
  });

  it('moves a session that changes state to its new group, and keeps the order inside each group', () => {
    const at = (hour: number) => `2026-11-21T${String(hour).padStart(2, '0')}:00:00Z`;
    const before = [
      sessionOf({ id: 'a', state: 'working', startedAt: at(10) }),
      sessionOf({ id: 'b', state: 'working', startedAt: at(12) }),
      sessionOf({ id: 'c', state: 'working', startedAt: at(11) }),
      sessionOf({ id: 'd', state: 'idle', startedAt: at(9) }),
    ];
    const after = before.map((s) => (s.id === 'c' ? sessionOf({ id: 'c', state: 'idle', startedAt: at(11) }) : s));

    expect(summary(groupSessions(before, now))).toEqual([
      ['working', 'Working', ['b', 'c', 'a']],
      ['idle', 'Idle', ['d']],
    ]);
    expect(summary(groupSessions(after, now))).toEqual([
      ['working', 'Working', ['b', 'a']],
      ['idle', 'Idle', ['c', 'd']],
    ]);
  });

  it('omits empty groups', () => {
    const sessions = [sessionOf({ id: 'a', state: 'idle' }), sessionOf({ id: 'b', state: 'idle' })];
    expect(summary(groupSessions(sessions, now))).toEqual([['idle', 'Idle', ['a', 'b']]]);
  });

  it('gives no groups for no sessions', () => {
    expect(groupSessions([], now)).toEqual([]);
  });
});

describe('neighbourOf', () => {
  const groups = groupSessions(
    [
      sessionOf({ id: 'n', state: 'needs_you' }),
      sessionOf({ id: 'p1', state: 'parked', startedAt: '2026-11-21T16:00:00Z' }),
      sessionOf({ id: 'p2', state: 'parked', startedAt: '2026-11-21T15:00:00Z' }),
      sessionOf({ id: 'e', state: 'ended' }),
    ],
    now,
  );

  it.each([
    ['the next in its group', 'p1', 'p2'],
    ['the first of the next group after the last of its own', 'p2', 'e'],
    ['the one before the last of all', 'e', 'p2'],
  ])('gives %s', (_, id, neighbour) => {
    expect(neighbourOf(groups, id)).toBe(neighbour);
  });

  it('gives none for the only session, or for one that is not listed', () => {
    expect(neighbourOf(groupSessions([sessionOf({ id: 'only' })], now), 'only')).toBeNull();
    expect(neighbourOf(groups, 'gone')).toBeNull();
  });
});
