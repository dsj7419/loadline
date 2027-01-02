import { isTimestamp } from '../api/guard';
import type { SessionView, Timestamp } from '../api/types';
import type { PageStorage } from './storage';

/**
 * The sessions the user dismissed, by ID, each with the time it had entered
 * its state. The one dismissed last comes last.
 */
export type Dismissed = ReadonlyMap<string, Timestamp>;

/** Where local storage keeps them. */
export const dismissedKey = 'loadline.dismissed';

// More than anyone dismisses in the day a finished session stays in the view.
const mostKept = 500;

/** The dismissed sessions that storage holds, or none. */
export function load(storage: () => PageStorage): Dismissed {
  return read(storage) ?? new Map();
}

/**
 * The dismissed sessions that storage holds, or null when it says nothing of
 * them: it can be disabled or refused outright, be empty, or hold something
 * else. An entry that is not an ID with a time is left out.
 */
export function read(storage: () => PageStorage): Dismissed | null {
  try {
    const stored: unknown = JSON.parse(storage().getItem(dismissedKey) ?? 'null');
    if (typeof stored !== 'object' || stored === null || Array.isArray(stored)) {
      return null;
    }
    const entries: readonly [string, unknown][] = Object.entries(stored);
    return new Map(entries.flatMap(([id, at]) => (isTimestamp(at) ? [[id, at] as const] : [])));
  } catch {
    return null;
  }
}

/**
 * Writes the dismissed sessions to storage, and reports whether it took them.
 * Without it they last only as long as the page.
 */
export function save(storage: () => PageStorage, dismissed: Dismissed): boolean {
  try {
    storage().setItem(dismissedKey, JSON.stringify(Object.fromEntries(dismissed)));
    return true;
  } catch {
    return false;
  }
}

/** Adds session, as it is now, to the dismissed ones. */
export function dismiss(dismissed: Dismissed, session: SessionView): Dismissed {
  return new Map([...restore(dismissed, session.id), [session.id, session.stateAt]]);
}

/** Takes the session with this ID out of the dismissed ones. */
export function restore(dismissed: Dismissed, id: string): Dismissed {
  return new Map([...dismissed].filter(([other]) => other !== id));
}

/** The sessions that are not dismissed. */
export function visible(sessions: readonly SessionView[], dismissed: Dismissed): readonly SessionView[] {
  return sessions.filter((session) => !isDismissed(session, dismissed));
}

/** The sessions that are dismissed. */
export function hidden(sessions: readonly SessionView[], dismissed: Dismissed): readonly SessionView[] {
  return sessions.filter((session) => isDismissed(session, dismissed));
}

// A session comes back once its state changes, and one that runs is never
// hidden, as it may wait on the user. The times are compared to the
// millisecond, which is all that a server knows of them once it has restarted.
function isDismissed({ id, exited, stateAt }: SessionView, dismissed: Dismissed): boolean {
  const at = dismissed.get(id);
  return exited && at !== undefined && Date.parse(at) === Date.parse(stateAt);
}

/**
 * Forgets the sessions that the view no longer hides, as they left it, run
 * again or changed state, and all but the 500 dismissed last. A dismissal
 * that has ended stays so when its session goes again in the same state. A
 * view without any session proves nothing: a server that starts sends one
 * before it has read its history.
 */
export function prune(dismissed: Dismissed, sessions: readonly SessionView[]): Dismissed {
  const ids = new Set(hidden(sessions, dismissed).map(({ id }) => id));
  const kept = [...dismissed].filter(([id]) => sessions.length === 0 || ids.has(id));
  return new Map(kept.slice(-mostKept));
}
