// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { browserOptIn } from '../src/components/Notifier';
import './render';

describe('browserOptIn', () => {
  it('keeps the choice in local storage', () => {
    browserOptIn(() => localStorage).save(true);
    expect(browserOptIn(() => localStorage).load()).toBe(true);
    browserOptIn(() => localStorage).save(false);
    expect(browserOptIn(() => localStorage).load()).toBe(false);
  });

  it('works where storage is refused', () => {
    const refused = browserOptIn(() => {
      throw new DOMException('storage is disabled', 'SecurityError');
    });
    expect(refused.load()).toBe(false);
    expect(() => refused.save(true)).not.toThrow();
  });

  it('works where storage is full', () => {
    const full: Storage = {
      length: 0,
      clear: () => {},
      key: () => null,
      getItem: () => null,
      removeItem: () => {},
      setItem: () => {
        throw new DOMException('quota exceeded', 'QuotaExceededError');
      },
    };
    expect(() => browserOptIn(() => full).save(true)).not.toThrow();
  });
});
