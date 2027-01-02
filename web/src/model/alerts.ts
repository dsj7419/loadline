import type { AlertKind, AlertView, SessionView, View } from '../api/types';
import { waitingAlert } from './describe';

/**
 * How many alerts there are, or why the page cannot tell: 'pending' before the
 * first view, and 'behind' while it is behind the server.
 */
export type AlertCount = number | 'pending' | 'behind';

/** The page title, led by the number of alerts when there are any: (2) Loadline. */
export function alertTitle(count: AlertCount): string {
  if (count === 'behind') {
    return 'Not updating · Loadline';
  }
  if (count === 'pending') {
    return 'Loadline';
  }
  return Number.isInteger(count) && count > 0 ? `(${count}) Loadline` : 'Loadline';
}

/** The number of alerts, in words. */
export function alertCountText(count: number): string {
  if (count === 0) {
    return 'No alerts';
  }
  return count === 1 ? '1 alert' : `${count} alerts`;
}

/**
 * What an alert says. The server's words, which go to desktop notifications and
 * the terminal too, leave out what a permission prompt is for. The page adds it.
 */
export function alertText({ kind, session: id, message }: AlertView, sessions: readonly SessionView[]): string {
  const session = kind === 'needs_you' ? sessions.find((candidate) => candidate.id === id) : undefined;
  return session === undefined ? message : waitingAlert(session);
}

/** Tells an alert from every other, and from the same one at another time. */
export function alertKey({ kind, dir, session, window, since }: AlertView): string {
  // To the millisecond, which is all that a server knows of the time once it has
  // restarted.
  return [kind, dir, session, window, Date.parse(since)].join('\n');
}

// The alerts worth interrupting for: they want something done now, and an
// account on credits is spending money.
const interruptingKinds: ReadonlySet<AlertKind> = new Set<AlertKind>(['needs_you', 'runs_out', 'credits_active']);

/** What a view changes about the alerts. */
export type AlertNews = {
  /** The alerts worth interrupting for that no earlier view had. */
  readonly fresh: readonly AlertView[];
  /** The change in words, or null for none: what is fresh, or else the new number. */
  readonly words: string | null;
};

/**
 * Returns a function that hears every view and says what is new in it. An alert
 * that clears and comes back is new, because it comes back with a new since.
 * With the same one it never cleared: a server that starts sends a view without
 * alerts before it has read its history. Nothing in the first view is new.
 */
export function createAlertWatch(): (view: View) => AlertNews {
  const known = new Set<string>();
  let count: number | null = null;
  return ({ alerts, sessions }) => {
    const before = count;
    count = alerts.length;
    const fresh = alerts.filter((alert) => interruptingKinds.has(alert.kind) && !known.has(alertKey(alert)));
    for (const alert of fresh) {
      known.add(alertKey(alert));
    }
    if (before === null) {
      return { fresh: [], words: null };
    }
    if (fresh.length > 0) {
      return { fresh, words: fresh.map((alert) => alertText(alert, sessions)).join('. ') };
    }
    return { fresh, words: count === before ? null : alertCountText(count) };
  };
}
