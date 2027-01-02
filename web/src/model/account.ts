import { unrecognised, type AccountView, type CreditsView, type WindowView } from '../api/types';
import { formatPct, formatReset, spokenPace } from './format';

// What the page makes of an account: its sign-in, its limits, and how its
// figures stand.

/** How a reading stands: fine, getting close, or at the limit. */
export type Tone = 'ok' | 'warn' | 'bad';

/** Whether an account pays for each token, and so has spend to show rather than rate limits. */
export function billedPerToken(account: AccountView): boolean {
  return account.auth === 'api_key' || account.auth === 'third_party';
}

/**
 * The credits to show for an account, or null for none. A spend limit is shown
 * whatever the account signs in with. Usage credits come with a subscription,
 * which an account that signs in a way the page does not know may be: hiding
 * its credits would say it has none.
 */
export function creditsOf(account: AccountView): CreditsView | null {
  const { auth, credits } = account;
  return credits?.source === 'reported' || auth === 'subscription' || auth === unrecognised ? credits : null;
}

/** What the page calls an account's plan; empty when there is nothing to say of it. */
export function planOf(account: AccountView): string {
  switch (account.auth) {
    case 'api_key':
      return 'API key';
    case 'third_party':
      return account.plan !== '' ? account.plan : 'Cloud provider';
    case unrecognised:
      return account.plan !== '' ? account.plan : 'Unknown sign-in';
    case 'subscription':
    case 'unknown':
      return account.plan;
  }
}

/** A pace in words. */
export function paceInWords(pace: number): string {
  return `Using ${spokenPace(pace)} times the rate that would reach 100% at reset.`;
}

/**
 * How a pace stands. A pace of 1 uses the window up just as it resets. Near it
 * is worth watching; well past it, the limit comes first. It is judged as
 * shown, so two equal figures never differ in color.
 */
export function paceTone(shown: number): Tone {
  if (shown > 1.2) {
    return 'bad';
  }
  return shown >= 0.9 ? 'warn' : 'ok';
}

/** Where a limit or a budget without a threshold in the config turns red, in percent. */
export const fixedAlertPct = 90;

/**
 * How a share of a limit, a budget or a context window stands, given the share
 * from which it alerts, both in percent. It is worth watching once it has come
 * five sixths of the way there.
 */
export function usageTone(pct: number, alertPct: number): Tone {
  if (pct >= alertPct) {
    return 'bad';
  }
  return pct >= Math.floor((alertPct * 5) / 6) ? 'warn' : 'ok';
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
  const rate = risePerHour(projection.ratePerHour);
  if (projection.runsOutBeforeReset && projection.eta !== null) {
    return { text: joined([rate, `runs out ${formatReset(projection.eta, now)}`, resets]), runsOut: true };
  }
  return { text: joined([resets, rate, `on pace for ${formatPct(projection.atReset)} at reset`]), runsOut: false };
}

// A rise that rounds to nothing is a rise all the same.
function risePerHour(points: number): string | null {
  if (!(points > 0)) {
    return null;
  }
  return points < 0.05 ? '<0.1%/h' : `+${points.toFixed(1)}%/h`;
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
