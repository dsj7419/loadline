// @vitest-environment jsdom
import { signal } from '@preact/signals';
import { render, screen, within } from '@testing-library/preact';
import { describe, expect, it } from 'vitest';
import { unrecognised } from '../src/api/types';
import { AccountCard } from '../src/components/AccountCard';
import type { Tone } from '../src/components/Gauge';
import { accountOf, modelOf } from './fixtures';
import { now, seenText, spokenText, wholeText } from './render';

describe('AccountCard', () => {
  const week = { usedPct: 93, resetsAt: '2026-11-23T09:00:00Z', observedAt: '2026-11-21T17:59:00Z', projection: null };
  const fiveHour = { usedPct: 38, resetsAt: '2026-11-21T20:10:00Z', observedAt: '2026-11-21T17:59:00Z', projection: null };

  it('hides the 5-hour gauge when the account has no 5-hour window', () => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ fiveHour: null, sevenDay: week })} now={signal(now)} />);
    expect(screen.getByRole('meter', { name: /weekly/i }).getAttribute('aria-valuenow')).toBe('93');
    expect(screen.queryByRole('meter', { name: /5-hour/i })).toBeNull();
  });

  it('shows a gauge for each window the account has', () => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ fiveHour, sevenDay: week })} now={signal(now)} />);
    expect(screen.getByRole('meter', { name: /weekly/i })).toBeTruthy();
    expect(screen.getByRole('meter', { name: /5-hour/i }).getAttribute('aria-valuenow')).toBe('38');
  });

  it('colors the weekly gauge by its alert, and the 5-hour one, which has none, as ever', () => {
    const account = accountOf({ fiveHour: { ...fiveHour, usedPct: 70 }, sevenDay: { ...week, usedPct: 70 } });
    render(<AccountCard range="today" weeklyAlertPct={60} account={account} now={signal(now)} />);
    expect(screen.getByRole('meter', { name: /weekly/i }).closest('.gauge')?.className).toBe('gauge tone-bad');
    expect(screen.getByRole('meter', { name: /5-hour/i }).closest('.gauge')?.className).toBe('gauge tone-ok');
  });

  it.each<[number, Tone]>([
    [74.9, 'ok'],
    [75, 'warn'],
    [89.9, 'warn'],
    [90, 'bad'],
  ])('colors the 5-hour limit and the daily budget, which have no alert setting, at %s% as %s', (pct, tone) => {
    const { unmount } = render(
      <AccountCard range="today" weeklyAlertPct={100} account={accountOf({ fiveHour: { ...fiveHour, usedPct: pct } })} now={signal(now)} />,
    );
    expect(screen.getByRole('meter', { name: /5-hour/i }).closest('.gauge')?.className).toBe(`gauge tone-${tone}`);
    unmount();

    const perToken = accountOf({ auth: 'api_key', plan: '', budgetUSD: 100, spendTodayUSD: pct });
    render(<AccountCard range="today" weeklyAlertPct={100} account={perToken} now={signal(now)} />);
    expect(screen.getByRole('meter', { name: /spent today/i }).closest('.gauge')?.className).toBe(`gauge tone-${tone}`);
  });

  it.each<[number, string, string]>([
    [0.4, '<1%', 'less than 1% used'],
    [99.6, '>99%', 'more than 99% used'],
  ])('reads a window at %s% as %s, says it in words, and draws it as it is', (usedPct, reading, spoken) => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: { ...week, usedPct } })} now={signal(now)} />);
    const weekly = screen.getByRole('meter', { name: /weekly/i });
    expect(weekly.closest('.gauge')?.querySelector('.gauge-reading')?.textContent).toBe(reading);
    expect(weekly.getAttribute('aria-valuetext')).toBe(spoken);
    expect(weekly.getAttribute('aria-valuenow')).toBe(String(usedPct));
  });

  it('hides a window once its reset time has passed', () => {
    const later = signal(new Date('2026-11-21T20:10:00Z'));
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ fiveHour, sevenDay: week })} now={later} />);
    expect(screen.queryByRole('meter', { name: /5-hour/i })).toBeNull();
    expect(screen.getByRole('meter', { name: /weekly/i })).toBeTruthy();
  });

  it('shows where each window is heading', () => {
    const runningOut = {
      ...week,
      projection: { ratePerHour: 2.13, atReset: 100, eta: '2026-11-22T14:00:00Z', runsOutBeforeReset: true },
    };
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: runningOut })} now={signal(now)} />);
    expect(screen.getByText('+2.1%/h · runs out Sun 14:00 · resets Mon 09:00')).toBeTruthy();
  });


  it('shows how fast each window is burning after when it resets', () => {
    const account = accountOf({ fiveHour: { ...fiveHour, pace: 0.41 }, sevenDay: { ...week, pace: 1.44 } });
    render(<AccountCard range="today" weeklyAlertPct={90} account={account} now={signal(now)} />);

    const card = screen.getByRole('article', { name: 'Main' });
    expect(seenText(card)).toMatch(/5-hour\s*38%\s*resets Sat 20:10\s*×0\.4\s*Weekly\s*93%\s*resets Mon 09:00\s*×1\.4/);
  });

  it.each<[number, string, string]>([
    [0.017, '<×0.1', 'Using less than 0.1 times the rate that would reach 100% at reset.'],
    [0.41, '×0.4', 'Using 0.4 times the rate that would reach 100% at reset.'],
    [0.96, '×1.0', 'Using 1.0 times the rate that would reach 100% at reset.'],
    [1.04, '×1.0', 'Using 1.0 times the rate that would reach 100% at reset.'],
    [1.05, '×1.1', 'Using 1.1 times the rate that would reach 100% at reset.'],
    [1.44, '×1.4', 'Using 1.4 times the rate that would reach 100% at reset.'],
    [12.4, '×12', 'Using 12 times the rate that would reach 100% at reset.'],
    [1680, '×99+', 'Using more than 99 times the rate that would reach 100% at reset.'],
  ])('explains a pace of %s, shown as %s, the same way in the tooltip and to a screen reader', (pace, shown, sentence) => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: { ...week, pace } })} now={signal(now)} />);

    expect(screen.getByText(shown).getAttribute('title')).toBe(sentence);
    const heard = spokenText(screen.getByRole('article', { name: 'Main' }));
    expect(heard).toContain(sentence);
    expect(heard).not.toMatch(/[×<]|99\+/);
  });

  // The color follows the figure shown, so equal figures always get equal
  // colors. The inputs sit either side of a rounding edge without resting on
  // a binary tie, except 1.25, which binary holds exactly.
  it.each<[number, string, Tone]>([
    [0.017, '<×0.1', 'ok'],
    [0.84, '×0.8', 'ok'],
    [0.849, '×0.8', 'ok'],
    [0.851, '×0.9', 'warn'],
    [0.89, '×0.9', 'warn'],
    [0.9, '×0.9', 'warn'],
    [1.2, '×1.2', 'warn'],
    [1.21, '×1.2', 'warn'],
    [1.24, '×1.2', 'warn'],
    [1.249, '×1.2', 'warn'],
    [1.25, '×1.3', 'bad'],
    [1680, '×99+', 'bad'],
  ])('colors a pace of %s, shown as %s, as %s', (pace, shown, tone) => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: { ...week, pace } })} now={signal(now)} />);

    const tones = [...screen.getByText(shown).classList].filter((name) => name.startsWith('tone-'));
    expect(tones).toEqual([`tone-${tone}`]);
  });

  it('shows no pace for a window without one', () => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ fiveHour, sevenDay: week })} now={signal(now)} />);

    const text = screen.getByRole('article', { name: 'Main' }).textContent;
    expect(text).not.toContain('×');
    expect(text).not.toContain('times the rate');
  });

  it("shows an API account's spend against its daily budget, as an estimate", () => {
    render(
      <AccountCard
        range="today"
        weeklyAlertPct={90}
        account={accountOf({
          label: 'API',
          auth: 'api_key',
          plan: '',
          email: '',
          spendTodayUSD: 8.6,
          spendWeekUSD: 47.6,
          spendMonthUSD: 63.2,
          budgetUSD: 25,
        })}
        now={signal(now)}
      />,
    );

    const today = screen.getByRole('meter', { name: /today/i });
    expect(today.getAttribute('aria-valuetext')).toBe('$8.60 of $25.00');
    const card = screen.getByRole('article', { name: 'API' });
    for (const text of ['$47.60', '$63.20', 'estimated at list price']) {
      expect(card.textContent).toContain(text);
    }
  });

  it("shows the account's model split for today", () => {
    render(
      <AccountCard
        range="today"
        weeklyAlertPct={90}
        account={accountOf({
          sevenDay: week,
          models: [modelOf({ model: 'claude-opus-5-5', costUSD: 3 }), modelOf({ model: 'claude-haiku-5-5', costUSD: 1 })],
        })}
        now={signal(now)}
      />,
    );
    const card = screen.getByRole('article', { name: 'Main' });
    expect(card.textContent).toContain('Opus 5.5');
    expect(card.textContent).toContain('75%');
    expect(card.textContent).not.toContain('claude-');
  });

  it("shows the account's purpose under its label, and nothing when it has none", () => {
    const { unmount } = render(
      <AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, purpose: 'Client work — Acme' })} now={signal(now)} />,
    );
    expect(screen.getByRole('article', { name: 'Main' }).querySelector('.account-purpose')?.textContent).toBe('Client work — Acme');
    unmount();

    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, purpose: '' })} now={signal(now)} />);
    expect(screen.getByRole('article', { name: 'Main' }).querySelector('.account-purpose')).toBeNull();
  });

  const value = { usd: 0.82, since: '2026-11-21T09:00:00Z' };

  it('shows the API value per 1% on a subscription card, with the word estimate', () => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, valuePerPct: value })} now={signal(now)} />);

    const line = screen.getByRole('article', { name: 'Main' }).querySelector('.value-per-pct');
    expect(line?.textContent).toBe('API value ≈ $0.82 per 1% (estimate) · since 09:00');
    expect(line?.getAttribute('title')).toContain('list-price cost');
  });

  it('shows no value per 1% for an API account or without one', () => {
    // The server sends null for an account billed per token; the card shows none.
    const api = accountOf({ label: 'API', auth: 'api_key', plan: '', email: '', budgetUSD: 25, valuePerPct: null });
    const { unmount } = render(<AccountCard range="today" weeklyAlertPct={90} account={api} now={signal(now)} />);
    expect(screen.getByRole('article', { name: 'API' }).querySelector('.value-per-pct')).toBeNull();
    unmount();

    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, valuePerPct: null })} now={signal(now)} />);
    expect(screen.getByRole('article', { name: 'Main' }).querySelector('.value-per-pct')).toBeNull();
  });

  it('renders purposes, labels and patterns as text, never markup', () => {
    const markup = '<img src=x onerror=alert(1)>';
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ label: markup, purpose: markup, sevenDay: week })} now={signal(now)} />);

    const card = screen.getByRole('article', { name: markup });
    expect(card.querySelector('img')).toBeNull();
    expect(card.querySelector('.account-label')?.textContent).toBe(markup);
    expect(card.querySelector('.account-purpose')?.textContent).toBe(markup);
  });

  // A narrow card cuts both to one line.
  it('gives the whole label and the whole plan to a pointer that rests on them', () => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ label: 'Acme Corporation', plan: 'Enterprise' })} now={signal(now)} />);

    expect(screen.getByText('Acme Corporation').getAttribute('title')).toBe('Acme Corporation');
    expect(screen.getByText('Enterprise').getAttribute('title')).toBe('Enterprise');
  });

  // The server leaves a window out once it has reset, so the page cannot tell
  // that from one that was never reported.
  it.each([
    ['has no window from the server', accountOf({ fiveHour: null, sevenDay: null }), now],
    ['has only windows that have reset since', accountOf({ fiveHour, sevenDay: null }), new Date('2026-11-21T20:10:00Z')],
  ])('says that no current limits are reported when the account %s', (_, account, at) => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={account} now={signal(at)} />);
    expect(screen.queryByRole('meter')).toBeNull();
    expect(screen.getByText('No current rate limits reported yet.')).toBeTruthy();
  });

  const onCredits = {
    balanceUSD: 20,
    spentUSD: 6.4,
    remainingUSD: 13.6,
    days: 30,
    onCreditsSince: '2026-11-21T17:42:00Z',
    active: true,
    source: 'estimate',
  };

  it('estimates the credits spent, with a badge while the account is on them', () => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, credits: onCredits })} now={signal(now)} />);
    const card = screen.getByRole('article', { name: 'Main' });

    expect(within(card).getByText(wholeText('Credits ≈ $6.40 of $20 used · $13.60 left'))).toBeTruthy();
    const badge = within(card).getByText('On credits');
    // An icon and words, never color alone.
    expect(badge.querySelector('svg')).not.toBeNull();
    expect(badge.classList.contains('badge-warn')).toBe(true);
    expect(badge.closest('p')?.textContent).toBe('On credits since 17:42');
  });

  // The credits row says the account is on credits; the window says only
  // that it is at its limit, as its gauge shows.
  it('says a window at its limit is at its limit, never that it runs out', () => {
    const atLimit = {
      ...week,
      usedPct: 100,
      projection: { ratePerHour: 2.13, atReset: 100, eta: '2026-11-21T18:00:00Z', runsOutBeforeReset: true },
    };
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: atLimit, credits: onCredits })} now={signal(now)} />);

    const note = screen.getByRole('meter', { name: /weekly/i }).closest('.gauge')?.querySelector('.note');
    expect(note?.textContent).toBe('at limit · resets Mon 09:00');
    expect(note?.classList.contains('note-bad')).toBe(true);
    expect(seenText(screen.getByRole('article', { name: 'Main' }))).not.toMatch(/runs out/);
  });

  it.each(['subscription', 'api_key', 'third_party', 'unknown'])('shows the spend limit that is reported for an account that signs in with %s', (auth) => {
    const reported = { ...onCredits, active: false, onCreditsSince: null, spentUSD: 314.12, balanceUSD: 500, remainingUSD: 185.88, source: 'reported' };
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ auth, credits: reported })} now={signal(now)} />);

    expect(screen.getByText(wholeText('Spend limit $314.12 of $500 used · $185.88 left'))).toBeTruthy();
    expect(screen.queryByText('On credits')).toBeNull();
  });

  // What the server sends for an account on credits that has none recorded.
  const unrecorded = { ...onCredits, balanceUSD: 0, spentUSD: 0, remainingUSD: 0, source: 'unrecorded' };
  const nothingRecorded = 'No credits are recorded for this account in config.json, so their spend is not estimated.';

  it('shows On credits on a subscription card with nothing recorded, without figures', () => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, credits: unrecorded })} now={signal(now)} />);
    const card = screen.getByRole('article', { name: 'Main' });

    const badge = within(card).getByText('On credits');
    expect(badge.querySelector('svg')).not.toBeNull();
    expect(badge.closest('p')?.textContent).toBe('On credits since 17:42');
    expect(card.querySelector('.credits-figures')).toBeNull();
    expect(card.querySelector('.credits')?.textContent).not.toContain('$');
  });

  it('says no credits are recorded as a plain fact, with nothing to click', () => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, credits: unrecorded })} now={signal(now)} />);

    const fact = screen.getByText(nothingRecorded);
    expect(fact.tagName).toBe('P');
    expect(fact.closest('.credits')?.querySelectorAll('a, button, [role]')).toHaveLength(0);
  });

  it('shows the figures as before for estimated and reported credits', () => {
    for (const [source, figures] of [
      ['estimate', 'Credits ≈ $6.40 of $20 used · $13.60 left'],
      ['reported', 'Spend limit $6.40 of $20 used · $13.60 left'],
    ] as const) {
      const credits = { ...onCredits, source };
      const { unmount } = render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, credits })} now={signal(now)} />);

      expect(screen.getByText(wholeText(figures))).toBeTruthy();
      expect(screen.getByText('On credits').closest('p')?.textContent).toBe('On credits since 17:42');
      expect(screen.queryByText(nothingRecorded)).toBeNull();
      unmount();
    }
  });

  it('drops the badge while the account is off credits', () => {
    const off = { ...onCredits, active: false, onCreditsSince: null };
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, credits: off })} now={signal(now)} />);

    expect(screen.getByText(wholeText('Credits ≈ $6.40 of $20 used · $13.60 left'))).toBeTruthy();
    expect(screen.queryByText('On credits')).toBeNull();
  });

  it('shows no credits for an account that has none', () => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, credits: null })} now={signal(now)} />);

    expect(screen.getByRole('article', { name: 'Main' }).textContent).not.toContain('Credits');
  });

  it.each(['api_key', 'third_party', 'unknown'])('shows no credits for an account that signs in with %s', (auth) => {
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ label: 'Other', auth, credits: onCredits })} now={signal(now)} />);

    const card = screen.getByRole('article', { name: 'Other' });
    expect(card.textContent).not.toContain('Credits');
    expect(card.textContent).not.toMatch(/on credits/i);
  });

  const unknownSource = 'This page does not know where the figures for these credits come from, so it leaves them out.';

  it('leaves out the figures of credits from a source it does not know, and keeps the badge', () => {
    const credits = { ...onCredits, source: unrecognised };
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, credits })} now={signal(now)} />);

    const card = screen.getByRole('article', { name: 'Main' });
    expect(within(card).getByText(unknownSource)).toBeTruthy();
    expect(card.querySelector('.credits')?.textContent).not.toContain('$');
    expect(within(card).getByText('On credits').closest('p')?.textContent).toBe('On credits since 17:42');
    expect(screen.queryByText(nothingRecorded)).toBeNull();
  });

  it('does not say an account is off credits when it does not know their source', () => {
    const credits = { ...onCredits, active: false, onCreditsSince: null, source: unrecognised };
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, credits })} now={signal(now)} />);
    expect(screen.getByText(unknownSource)).toBeTruthy();
  });

  it('shows an account that signs in a way it does not know with what the server reports', () => {
    const account = accountOf({ auth: unrecognised, plan: '', sevenDay: week, credits: onCredits });
    render(<AccountCard range="today" weeklyAlertPct={90} account={account} now={signal(now)} />);

    const card = screen.getByRole('article', { name: 'Main' });
    expect(within(card).getByText('Unknown sign-in')).toBeTruthy();
    expect(within(card).getByRole('meter', { name: /weekly/i })).toBeTruthy();
    expect(within(card).getByText('On credits')).toBeTruthy();
  });

  it.each([
    ['Estimated from the last 30 days of usage', 30],
    ['Estimated from the last 7 days of usage', 7],
    ['Estimated from the last 1 day of usage', 1],
  ])('says what an estimate is made from: %s', (title, days) => {
    const credits = { ...onCredits, days };
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, credits })} now={signal(now)} />);

    const row = screen.getByText(wholeText('Credits ≈ $6.40 of $20 used · $13.60 left'));
    expect(row.getAttribute('title')).toBe(title);
  });

  it('gives reported figures as the spend limit reports them', () => {
    const reported = { ...onCredits, source: 'reported' };
    render(<AccountCard range="today" weeklyAlertPct={90} account={accountOf({ sevenDay: week, credits: reported })} now={signal(now)} />);

    const row = screen.getByText(wholeText('Spend limit $6.40 of $20 used · $13.60 left'));
    expect(row.getAttribute('title')).toBe('As the spend limit reports them');
  });
});
