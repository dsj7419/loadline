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
 * What a pace's tooltip says: one above ×1.0 is faster than the pace that
 * reaches 100% at reset, and one below it a fraction of that pace. It takes
 * the pace as rounded and as shown.
 */
export function paceTooltip(rounded: number, shown: string): string {
  const target = 'the pace that reaches 100% at reset.';
  if (rounded > paceCap) {
    return `Burning more than ${paceCap}× faster than ${target}`;
  }
  if (rounded > 1) {
    return `Burning ${shown}× faster than ${target}`;
  }
  return rounded === 1 ? `Burning at ${target}` : `Burning at ${shown}× ${target}`;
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

/** How a share of a limit or a budget, in percent, stands. */
export function usageTone(pct: number, alertPct = 90): Tone {
  if (pct >= alertPct) {
    return 'bad';
  }
  const warnPct = alertPct > 15 ? alertPct - 15 : 0;
  return pct >= warnPct && pct > 0 ? 'warn' : 'ok';
}

/** How full a context window stands, in percent. The context alert fires at 85% by default. */
export function contextTone(pct: number, alertPct = 85): Tone {
  if (pct >= alertPct) {
    return 'bad';
  }
  const warnPct = alertPct > 15 ? alertPct - 15 : 0;
  return pct >= warnPct && pct > 0 ? 'warn' : 'ok';
}
