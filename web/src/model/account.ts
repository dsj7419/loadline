import { unrecognised, type AccountView } from '../api/types';
import { paceCap } from './format';

// What the page makes of an account's sign-in, and how its figures stand.

/** How a reading stands: fine, getting close, or at the limit. */
export type Tone = 'ok' | 'warn' | 'bad';

/** Whether an account pays for each token, and so has spend to show rather than rate limits. */
export function billedPerToken(account: AccountView): boolean {
  return account.auth === 'api_key' || account.auth === 'third_party';
}

/**
 * Whether an account may have usage credits, which come with a subscription.
 * An account that signs in a way the page does not know may be one, and hiding
 * its credits would say it has none.
 */
export function mayHaveCredits(account: AccountView): boolean {
  return account.auth === 'subscription' || account.auth === unrecognised;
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

/**
 * What a pace means, in one sentence whatever the figure: it is a multiple of
 * the rate that would use the whole window exactly at reset. Above the cap it
 * says "more than Nx" rather than a figure. It takes the pace as rounded and as
 * shown, and both the tooltip and the screen-reader text use this one wording.
 */
export function paceTooltip(rounded: number, shown: string): string {
  const rate = rounded > paceCap ? `more than ${paceCap}x` : `${shown}x`;
  return `Using ${rate} the rate that would reach 100% at reset.`;
}

/**
 * How a pace stands. A pace of 1 uses the window up just as it resets. Near it
 * is worth watching; well past it, the limit comes first. It is judged as
 * shown, so two equal figures never differ in colour.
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
