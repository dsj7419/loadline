import type { SessionState, SessionView } from '../api/types';

// The groups in the order the page shows them, most urgent first. A state the
// page does not know may be one that cannot wait, so Other stands above those
// that can.
const groups = [
  { key: 'needs_you', label: 'Needs you' },
  { key: 'working', label: 'Working' },
  { key: 'other', label: 'Other' },
  { key: 'idle', label: 'Idle' },
  { key: 'parked', label: 'Parked' },
  { key: 'ended', label: 'Ended' },
] as const;

export type GroupKey = (typeof groups)[number]['key'];

/** Sessions that the page shows under one heading. */
export type Group = {
  readonly key: GroupKey;
  readonly label: string;
  readonly sessions: readonly SessionView[];
};

// Compacting is part of working, and a session that is starting has no work
// yet. A failed turn waits on the user as a prompt does, though not for good:
// see groupFor.
const groupOf: Readonly<Record<SessionState, GroupKey>> = {
  needs_you: 'needs_you',
  error: 'needs_you',
  working: 'working',
  compacting: 'working',
  starting: 'idle',
  idle: 'idle',
  parked: 'parked',
  ended: 'ended',
  unrecognised: 'other',
};

// How long a failure needs the user once its process has gone: long enough to
// be noticed on coming back to the desk. Nothing waits for an answer by then.
const failureNeedsYouMs = 60 * 60 * 1_000;

/**
 * The group a session belongs to at now, by the server's clock. A failure
 * ahead of that clock, as after it was set back, still needs the user.
 */
export function groupFor(session: SessionView, now: Date): GroupKey {
  const failedLongAgo =
    session.state === 'error' && session.exited && now.getTime() - Date.parse(session.stateAt) >= failureNeedsYouMs;
  return failedLongAgo ? 'ended' : groupOf[session.state];
}

/**
 * Sorts sessions into groups as of now, by the server's clock, and leaves out
 * empty groups. Within a group they are in the order of newestFirst.
 */
export function groupSessions(sessions: readonly SessionView[], now: Date): readonly Group[] {
  const ordered = newestFirst(sessions);
  return groups
    .map(({ key, label }) => ({
      key,
      label,
      sessions: ordered.filter((session) => groupFor(session, now) === key),
    }))
    .filter((group) => group.sessions.length > 0);
}

/**
 * The session listed after the one with this ID, or before it when it is the
 * last. Null when it is the only one, or not listed.
 */
export function neighbourOf(groups: readonly Group[], id: string): string | null {
  const ids = groups.flatMap(({ sessions }) => sessions.map((session) => session.id));
  const at = ids.indexOf(id);
  return at === -1 ? null : (ids[at + 1] ?? ids[at - 1] ?? null);
}

/**
 * Sessions with the newest first, then by the lowest ID. The server's own
 * order moves with every status line; this one never does, so rows hold still
 * under the reader's eyes and keyboard until a session changes group.
 */
export function newestFirst(sessions: readonly SessionView[]): readonly SessionView[] {
  return [...sessions].sort(byStart);
}

function byStart(a: SessionView, b: SessionView): number {
  const difference = Date.parse(b.startedAt) - Date.parse(a.startedAt);
  if (difference !== 0) {
    return difference;
  }
  if (a.id === b.id) {
    return 0;
  }
  return a.id < b.id ? -1 : 1;
}
