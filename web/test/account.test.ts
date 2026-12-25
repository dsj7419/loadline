import { describe, expect, it } from 'vitest';
import { unrecognised, type AuthKind } from '../src/api/types';
import {
  billedPerToken,
  contextTone,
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
  ])('shows %s% used as %s', (pct, want) => {
    expect(usageTone(pct)).toBe(want);
  });
});

describe('contextTone', () => {
  it.each<[number, Tone]>([
    [0, 'ok'],
    [69.9, 'ok'],
    [70, 'warn'],
    [84.9, 'warn'],
    [85, 'bad'],
    [100, 'bad'],
    [Number.NaN, 'ok'],
  ])('shows a context window %s% full as %s', (pct, want) => {
    expect(contextTone(pct)).toBe(want);
  });

  it('follows a configured alert threshold', () => {
    expect(contextTone(44.9, 60)).toBe('ok');
    expect(contextTone(45, 60)).toBe('warn');
    expect(contextTone(60, 60)).toBe('bad');
    expect(usageTone(54.9, 70)).toBe('ok');
    expect(usageTone(55, 70)).toBe('warn');
    expect(usageTone(70, 70)).toBe('bad');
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
  it.each<[number, string, string]>([
    [0, '0.0', 'Burning at 0.0× the pace that reaches 100% at reset.'],
    [0.9, '0.9', 'Burning at 0.9× the pace that reaches 100% at reset.'],
    [1, '1.0', 'Burning at the pace that reaches 100% at reset.'],
    [1.1, '1.1', 'Burning 1.1× faster than the pace that reaches 100% at reset.'],
    [99, '99', 'Burning 99× faster than the pace that reaches 100% at reset.'],
    [100, '99+', 'Burning more than 99× faster than the pace that reaches 100% at reset.'],
  ])('words a pace of %s, shown as ×%s', (rounded, shown, want) => {
    expect(paceTooltip(rounded, shown)).toBe(want);
  });
});
