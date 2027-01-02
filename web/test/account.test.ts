import { describe, expect, it } from 'vitest';
import { unrecognised, type AuthKind } from '../src/api/types';
import {
  billedPerToken,
  creditsOf,
  isCurrent,
  paceTone,
  paceInWords,
  planOf,
  usageTone,
  windowNote,
  type Tone,
} from '../src/model/account';
import { accountOf } from './fixtures';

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

describe('billedPerToken', () => {
  it.each<[AuthKind, boolean]>([
    ['api_key', true],
    ['third_party', true],
    ['subscription', false],
    ['unknown', false],
    [unrecognised, false],
  ])('takes an account that signs in by %s as billed per token: %s', (auth, want) => {
    expect(billedPerToken(accountOf({ auth }))).toBe(want);
  });
});

describe('creditsOf', () => {
  const credits = { balanceUSD: 20, spentUSD: 5, remainingUSD: 15, days: 30, onCreditsSince: null, active: false };

  it.each<[AuthKind, boolean]>([
    ['subscription', true],
    [unrecognised, true],
    ['api_key', false],
    ['third_party', false],
    ['unknown', false],
  ])('takes the estimate of an account that signs in by %s: %s', (auth, want) => {
    const account = accountOf({ auth, credits: { ...credits, source: 'estimate' } });
    expect(creditsOf(account)).toBe(want ? account.credits : null);
  });

  it.each<AuthKind>(['subscription', unrecognised, 'api_key', 'third_party', 'unknown'])(
    'takes a reported spend limit of an account that signs in by %s',
    (auth) => {
      const account = accountOf({ auth, credits: { ...credits, source: 'reported' } });
      expect(creditsOf(account)).toBe(account.credits);
    },
  );
});

describe('planOf', () => {
  it.each<[AuthKind, string, string]>([
    ['subscription', 'Ultra', 'Ultra'],
    ['subscription', '', ''],
    ['unknown', 'Ultra', 'Ultra'],
    ['unknown', '', ''],
    ['api_key', 'Ultra', 'API key'],
    ['api_key', '', 'API key'],
    ['third_party', 'Bedrock', 'Bedrock'],
    ['third_party', '', 'Cloud provider'],
    [unrecognised, 'Ultra', 'Ultra'],
    [unrecognised, '', 'Unknown sign-in'],
  ])('names the plan of an account that signs in by %s with plan "%s" as "%s"', (auth, plan, want) => {
    expect(planOf(accountOf({ auth, plan }))).toBe(want);
  });
});

describe('usageTone', () => {
  it.each<[number, Tone]>([
    [0, 'ok'],
    [74.9, 'ok'],
    [75, 'warn'],
    [89.9, 'warn'],
    [90, 'bad'],
    [250, 'bad'],
    [Number.NaN, 'ok'],
  ])('shows %s% as %s when the alert fires at 90%', (pct, want) => {
    expect(usageTone(pct, 90)).toBe(want);
  });

  it.each<[number, Tone]>([
    [0, 'ok'],
    [69.9, 'ok'],
    [70, 'warn'],
    [84.9, 'warn'],
    [85, 'bad'],
    [100, 'bad'],
    [Number.NaN, 'ok'],
  ])('shows %s% as %s when the alert fires at 85%', (pct, want) => {
    expect(usageTone(pct, 85)).toBe(want);
  });

  it.each<[number, number, Tone]>([
    [49.9, 60, 'ok'],
    [50, 60, 'warn'],
    [60, 60, 'bad'],
    [0, 10, 'ok'],
    [8, 10, 'warn'],
    [99.9, 100, 'warn'],
    [100, 100, 'bad'],
    [0, 0, 'bad'],
  ])('shows %s% with an alert at %s% as %s', (pct, alertPct, want) => {
    expect(usageTone(pct, alertPct)).toBe(want);
  });
});

describe('paceTone', () => {
  it.each<[number, Tone]>([
    [0, 'ok'],
    [0.8, 'ok'],
    [0.9, 'warn'],
    [1, 'warn'],
    [1.2, 'warn'],
    [1.3, 'bad'],
    [100, 'bad'],
  ])('shows a pace of ×%s as %s', (shown, want) => {
    expect(paceTone(shown)).toBe(want);
  });
});

describe('paceInWords', () => {
  it.each<[number, string]>([
    [0, 'Using 0.0 times the rate that would reach 100% at reset.'],
    [0.017, 'Using less than 0.1 times the rate that would reach 100% at reset.'],
    [0.9, 'Using 0.9 times the rate that would reach 100% at reset.'],
    [1, 'Using 1.0 times the rate that would reach 100% at reset.'],
    [1.1, 'Using 1.1 times the rate that would reach 100% at reset.'],
    [99, 'Using 99 times the rate that would reach 100% at reset.'],
    [100, 'Using more than 99 times the rate that would reach 100% at reset.'],
  ])('words a pace of %s', (pace, want) => {
    expect(paceInWords(pace)).toBe(want);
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

  it('never rounds a rise away, nor a window up to its limit', () => {
    const w = windowOf({ projection: { ratePerHour: 0.04, atReset: 99.7, eta: null, runsOutBeforeReset: false } });
    expect(windowNote(w, now)?.text).toBe('resets Mon 09:00 · <0.1%/h · on pace for >99% at reset');
  });

  it.each<[number, string]>([
    [0.049, '<0.1%/h'],
    [0.05, '+0.1%/h'],
  ])('gives a rise of %s points an hour as %s', (ratePerHour, want) => {
    const w = windowOf({ projection: { ratePerHour, atReset: 93, eta: null, runsOutBeforeReset: false } });
    expect(windowNote(w, now)?.text).toBe(`resets Mon 09:00 · ${want} · on pace for 93% at reset`);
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
