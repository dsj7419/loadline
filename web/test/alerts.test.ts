import { describe, expect, it } from 'vitest';
import { alertTitle } from '../src/model/alerts';

describe('alertTitle', () => {
  it.each<[number, string]>([
    [0, 'Loadline'],
    [1, '(1) Loadline'],
    [2, '(2) Loadline'],
    [120, '(120) Loadline'],
    [-1, 'Loadline'],
    [1.5, 'Loadline'],
    [Number.NaN, 'Loadline'],
  ])('titles %s alerts %s', (count, want) => {
    expect(alertTitle(count)).toBe(want);
  });

  it('says the page is not updating, and claims no number, while it is behind', () => {
    expect(alertTitle('behind')).toBe('Not updating · Loadline');
  });

  it('is the plain name before the first view, with no number', () => {
    expect(alertTitle('pending')).toBe('Loadline');
  });
});
