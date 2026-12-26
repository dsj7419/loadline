import { isTimestamp } from '../api/guard';
import type { SessionState, SessionView, WindowView } from '../api/types';
import { formatDuration, formatPct, formatRelative, formatReset, formatTokens } from './format';
import { modelLabel } from './models';

// The words the page puts to sessions and rate-limit windows.

/** Each state's name, as the page labels it beside its icon. */
export const stateLabels: Readonly<Record<SessionState, string>> = {
  starting: 'Starting',
  working: 'Working',
  needs_you: 'Needs you',
  idle: 'Idle',
  compacting: 'Compacting',
  error: 'Error',
  parked: 'Parked',
  ended: 'Ended',
  unrecognised: 'Unknown state',
};

// How a session's time in its state reads: a live state counts how long, a
// finished one says how long ago.
const timeVerbs: Readonly<Record<SessionState, { readonly verb: string; readonly finished: boolean }>> = {
  starting: { verb: 'starting', finished: false },
  working: { verb: 'working', finished: false },
  needs_you: { verb: 'waiting', finished: false },
  idle: { verb: 'idle', finished: false },
  compacting: { verb: 'compacting', finished: false },
  error: { verb: 'failed', finished: false },
  parked: { verb: 'parked', finished: true },
  ended: { verb: 'ended', finished: true },
  unrecognised: { verb: 'in this state', finished: false },
};

// The wire name of the tool Claude asks a question with. The page names it a
// question rather than showing the raw tool, which carries none of the text.
const questionTool = 'AskUserQuestion';

/**
 * What a session that needs the user is waiting on: the tool it asks about and
 * the short target that tool is for (Edit …/tracker/view.go), the tool alone
 * when the prompt names no target, a question when it asks one, or the wait
 * reason when it names no tool. Empty when it can name nothing — the row then
 * shows only how long it has waited, with no invented placeholder. The tool is
 * Claude Code's or an MCP server's own text, and the target is worked out from
 * the tool's input, so whoever shows them must render them as plain text.
 */
export function waitingOn(session: SessionView): string {
  if (session.waitTool === questionTool) {
    return 'a question';
  }
  // A target without a tool cannot come from the hook, which derives one only
  // beside a tool, so a tool-less prompt is named by its reason alone.
  if (session.waitTool === '') {
    return session.waitReason;
  }
  return session.waitTarget !== '' ? `${session.waitTool} ${session.waitTarget}` : session.waitTool;
}

/**
 * What a waiting session's alert says: that the session needs the user, and
 * what it is waiting on, so the alert names the same thing the row and the
 * detail panel show through waitingOn.
 */
export function waitingAlert(session: SessionView): string {
  const on = waitingOn(session);
  const needsYou = `${sessionTitle(session)} needs you`;
  return on === '' ? needsYou : `${needsYou}: ${on}`;
}

/**
 * States, as a plain fact, that a session runs on an account other than the one
 * its project is assigned to. Null when it runs where its project is assigned,
 * or no account is assigned to it.
 */
export function assignmentNote(session: SessionView): string | null {
  return session.mismatch ? `runs on ${session.account}; project assigned to ${session.assignedAccount}` : null;
}

const idLength = 8;

/** What the page calls a session: its name, or the start of its ID. */
export function sessionTitle(session: SessionView): string {
  return session.name !== '' ? session.name : session.id.slice(0, idLength);
}

/** A session's model, and its effort as it follows the model; null when it has none. */
export type ModelText = {
  readonly model: string;
  readonly effort: string | null;
};

/**
 * What the page says of a session's model: Opus 5.5, then · xhigh, or a dash
 * for a model not known yet. The two are apart because a row sets the effort
 * in a quieter colour.
 */
export function modelText(session: SessionView): ModelText {
  return {
    model: session.model !== '' ? modelLabel(session.model) : '—',
    effort: session.effort !== '' ? `· ${session.effort}` : null,
  };
}

/**
 * The tokens left in a context window, as they follow its percentage: · 138k
 * left. Null for 0, which stands for a window of unknown size.
 */
export function contextLeftText(left: number): string | null {
  return left > 0 ? `· ${formatTokens(left)} left` : null;
}

/**
 * How long the session has been in its state: waiting 1m 12s (Edit), working
 * 4m 2s, or parked 20m ago. A waiting session names what it waits on and
 * counts from its latest prompt; a browser clock behind the server's counts no
 * time.
 */
export function timeInState(session: SessionView, now: Date): string {
  const { verb, finished } = timeVerbs[session.state];
  if (finished) {
    return `${verb} ${formatRelative(session.stateAt, now)}`;
  }
  const elapsed = formatDuration(elapsedSince(session, now));
  const on = session.state === 'needs_you' ? waitingOn(session) : '';
  const note = on !== '' ? ` (${on})` : '';
  return `${verb} ${elapsed}${note}`;
}

// How long the session has been where the time counts from: since its latest
// prompt for one that needs the user, or since it entered its state. After a
// restart a waiting session has no prompt time, so it falls back to the state.
// A browser clock behind the server's counts no time rather than a negative.
function elapsedSince(session: SessionView, now: Date): number {
  if (session.state === 'needs_you' && session.waitSince !== null) {
    return Math.max(0, now.getTime() - Date.parse(session.waitSince));
  }
  if (!isTimestamp(session.stateAt)) {
    return Number.NaN;
  }
  return Math.max(0, now.getTime() - Date.parse(session.stateAt));
}

/**
 * The session's estimated part of its account's spend over the last hour:
 * ~41% of Main's last hour. Null when it has spent nothing lately.
 */
export function shareOfAccount(session: SessionView): string | null {
  if (!Number.isFinite(session.share) || session.share <= 0) {
    return null;
  }
  const pct = session.share < 0.005 ? '<1%' : `~${formatPct(session.share * 100)}`;
  return `${pct} of ${session.account}'s last hour`;
}

/** What a window gauge says under its bar. */
export type WindowNote = {
  readonly text: string;
  /** The window has reached its limit, or is on pace to before it resets. */
  readonly runsOut: boolean;
};

/** The usage, in percent, at which a window's limit is reached. */
const limitPct = 100;

/**
 * When a window resets and where its usage is heading: +2.1%/h · runs out
 * Sun 14:00 · resets Mon 09:00 for one on pace to hit its limit first, and
 * resets Fri 14:00 · +0.3%/h · on pace for 22% at reset otherwise. Without a
 * trend it gives the reset alone, and without a reset time nothing. A window
 * already at its limit reads at limit · resets Mon 09:00: it has run out, and
 * its burn rate no longer says anything.
 */
export function windowNote(window: WindowView, now: Date): WindowNote | null {
  const resets = window.resetsAt === null ? null : `resets ${formatReset(window.resetsAt, now)}`;
  if (window.usedPct >= limitPct) {
    return { text: joined(['at limit', resets]), runsOut: true };
  }
  const projection = window.projection;
  if (projection === null) {
    return resets === null ? null : { text: resets, runsOut: false };
  }
  const rate = projection.ratePerHour > 0 ? `+${projection.ratePerHour.toFixed(1)}%/h` : null;
  if (projection.runsOutBeforeReset && projection.eta !== null) {
    return { text: joined([rate, `runs out ${formatReset(projection.eta, now)}`, resets]), runsOut: true };
  }
  return { text: joined([resets, rate, `on pace for ${formatPct(projection.atReset)} at reset`]), runsOut: false };
}

function joined(parts: readonly (string | null)[]): string {
  return parts.filter((part) => part !== null).join(' · ');
}

/**
 * Reports whether a window still holds at now. Once its reset time passes,
 * the usage it shows is gone, even before the server says so.
 */
export function isCurrent(window: WindowView, now: Date): boolean {
  return window.resetsAt === null || Date.parse(window.resetsAt) > now.getTime();
}
