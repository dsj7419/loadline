import { describe, expect, it } from 'vitest';
import { unrecognised, type AuthKind } from '../src/api/types';
import {
  billedPerToken,
  mayHaveCredits,
  paceTone,
  paceTooltip,
  planOf,
  usageTone,
  type Tone,
} from '../src/model/account';
import { accountOf } from './fixtures';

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

describe('mayHaveCredits', () => {
  it.each<[AuthKind, boolean]>([
    ['subscription', true],
    [unrecognised, true],
    ['api_key', false],
    ['third_party', false],
    ['unknown', false],
  ])('takes an account that signs in by %s as one that may have credits: %s', (auth, want) => {
    expect(mayHaveCredits(accountOf({ auth }))).toBe(want);
  });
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

describe('paceTooltip', () => {
  // One sentence shape for every figure, so a reader learns it once; above the
  // cap it says "more than 99x" in place of a figure.
  it.each<[number, string, string]>([
    [0, '0.0', 'Using 0.0x the rate that would reach 100% at reset.'],
    [0.9, '0.9', 'Using 0.9x the rate that would reach 100% at reset.'],
    [1, '1.0', 'Using 1.0x the rate that would reach 100% at reset.'],
    [1.1, '1.1', 'Using 1.1x the rate that would reach 100% at reset.'],
    [99, '99', 'Using 99x the rate that would reach 100% at reset.'],
    [100, '99+', 'Using more than 99x the rate that would reach 100% at reset.'],
  ])('words a pace of %s, shown as ×%s', (rounded, shown, want) => {
    expect(paceTooltip(rounded, shown)).toBe(want);
  });
});
