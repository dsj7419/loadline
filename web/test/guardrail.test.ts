// @vitest-environment jsdom
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';
import { accountOf, sessionOf, viewOf } from './fixtures';
import { renderApp } from './render';

// The same wording the Go guardrail forbids, compiled case-insensitively: one
// RE2 expression per line in phrases.txt, blank and # lines left out. The page
// must never render any of it, whatever an account has used.
const phrasesFile = join(import.meta.dirname, '..', '..', 'internal', 'guardrail', 'testdata', 'phrases.txt');
const phrases = readFileSync(phrasesFile, 'utf8')
  .split('\n')
  .map((line) => line.trim())
  .filter((line) => line !== '' && !line.startsWith('#'))
  .map((pattern) => new RegExp(pattern, 'i'));

function windowAt(usedPct: number) {
  return { usedPct, resetsAt: '2026-11-23T09:00:00Z', observedAt: '2026-11-21T17:59:00Z', projection: null };
}

// Every element's text, plus tooltips and spoken labels. An ancestor repeats
// its children's text merged together, which only makes the check stricter.
function renderedText(): string {
  const texts = [...document.body.querySelectorAll('*')].map((el) => el.textContent ?? '');
  const attrs = [...document.body.querySelectorAll('[title], [aria-label]')].flatMap((el) => [
    el.getAttribute('title') ?? '',
    el.getAttribute('aria-label') ?? '',
  ]);
  return [...texts, ...attrs].join('\n');
}

describe('the page keeps the guardrail', () => {
  it('has a forbidden-phrase list to check against', () => {
    // An empty or moved phrases.txt would let the check below pass vacuously.
    expect(phrases.length).toBeGreaterThan(0);
  });

  it('lists accounts in the order the view gives, whatever their usage', () => {
    const accounts = [
      accountOf({ dir: 'C:/one', label: 'One', sevenDay: windowAt(5) }),
      accountOf({ dir: 'C:/two', label: 'Two', sevenDay: windowAt(99) }),
      accountOf({ dir: 'C:/three', label: 'Three', sevenDay: windowAt(40) }),
    ];
    renderApp().send(viewOf({ accounts }));

    expect([...document.querySelectorAll('.account-label')].map((el) => el.textContent)).toEqual(['One', 'Two', 'Three']);
  });

  it('never renders a phrase the guardrail forbids', () => {
    const credits = {
      balanceUSD: 20,
      spentUSD: 19.8,
      remainingUSD: 0.2,
      days: 30,
      onCreditsSince: '2026-11-21T17:42:00Z',
      active: true,
      source: 'estimate',
    };
    const valuePerPct = { usd: 0.82, since: '2026-11-21T09:00:00Z' };
    const accounts = [
      accountOf({ dir: 'C:/main', label: 'Main', purpose: 'Client work — Acme', sevenDay: windowAt(99), credits, valuePerPct }),
      accountOf({ dir: 'C:/b', label: 'B', purpose: 'Personal projects', sevenDay: windowAt(99), credits, valuePerPct }),
    ];
    const sessions = [
      sessionOf({
        id: 's1',
        name: 'harbor',
        account: 'Main',
        assignedAccount: 'B',
        mismatch: true,
        state: 'needs_you',
        waitTool: 'Edit',
        waitTarget: '…/tracker/view.go',
        waitReason: 'permission prompt',
      }),
      sessionOf({ id: 's2', name: 'ledger', account: 'B', assignedAccount: 'B', mismatch: false }),
    ];
    renderApp().send(viewOf({ accounts, sessions }));

    const text = renderedText();
    // A page that shows nothing holds no phrase either.
    expect(text).toContain('Client work — Acme');
    expect(text).toContain('harbor');
    for (const phrase of phrases) {
      expect(text).not.toMatch(phrase);
    }
  });
});
