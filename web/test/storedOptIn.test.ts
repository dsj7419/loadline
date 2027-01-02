// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { storedOptIn } from '../src/components/Notifier';
import './render';

describe('storedOptIn', () => {
  it('keeps the choice in local storage', () => {
    storedOptIn(() => localStorage).save(true);
    expect(storedOptIn(() => localStorage).load()).toBe(true);
    storedOptIn(() => localStorage).save(false);
    expect(storedOptIn(() => localStorage).load()).toBe(false);
  });

  it('works where storage is refused', () => {
    const refused = storedOptIn(() => {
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
    expect(() => storedOptIn(() => full).save(true)).not.toThrow();
  });
});
