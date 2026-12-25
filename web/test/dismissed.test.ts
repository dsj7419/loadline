import { describe, expect, it } from 'vitest';
import type { SessionView } from '../src/api/types';
import { dismiss, dismissedKey, hidden, load, prune, read, restore, save, visible, type Dismissed } from '../src/model/dismissed';
import { sessionOf } from './fixtures';

const failedAt = '2026-11-21T16:30:00Z';

function exitedSession(id: string, fields: Parameters<typeof sessionOf>[0] = {}): SessionView {
  return sessionOf({ id, state: 'error', exited: true, stateAt: failedAt, ...fields });
}

function dismissedOf(...sessions: SessionView[]): Dismissed {
  return sessions.reduce(dismiss, load(() => memoryStorage()));
}

function idsOf(sessions: readonly SessionView[]): string[] {
  return sessions.map(({ id }) => id);
}

// A browser's storage that holds text under the page's key, or nothing.
function memoryStorage(text?: string): Storage {
  const items = new Map<string, string>(text === undefined ? [] : [[dismissedKey, text]]);
  return {
    get length() {
      return items.size;
    },
    clear: () => items.clear(),
    key: (index) => [...items.keys()][index] ?? null,
    getItem: (key) => items.get(key) ?? null,
    removeItem: (key) => {
      items.delete(key);
    },
    setItem: (key, value) => {
      items.set(key, value);
    },
  };
}

describe('visible', () => {
  it('hides a dismissed session until its state changes', () => {
    const other = exitedSession('other');
    const dismissed = dismissedOf(exitedSession('a'));

    expect(idsOf(visible([exitedSession('a'), other], dismissed))).toEqual(['other']);
    expect(idsOf(hidden([exitedSession('a'), other], dismissed))).toEqual(['a']);

    const failedAgain = exitedSession('a', { stateAt: '2026-11-21T17:59:00Z' });
    expect(idsOf(visible([failedAgain, other], dismissed))).toEqual(['a', 'other']);
    expect(hidden([failedAgain, other], dismissed)).toEqual([]);
  });

  it('shows a session that failed again before the time it was dismissed at, as after the clock was set back', () => {
    const again = exitedSession('a', { stateAt: '2026-11-21T16:00:00Z' });
    expect(visible([again], dismissedOf(exitedSession('a')))).toEqual([again]);
  });

  it('never hides a session whose process has not exited, though its state is the same', () => {
    const resumed = exitedSession('a', { exited: false });
    expect(visible([resumed], dismissedOf(exitedSession('a')))).toEqual([resumed]);
  });

  // The history keeps times to the millisecond.
  it('knows the time of a state again after the server has restarted', () => {
    const dismissed = dismissedOf(exitedSession('a', { stateAt: '2026-11-21T16:30:00.123456789Z' }));
    expect(visible([exitedSession('a', { stateAt: '2026-11-21T16:30:00.123Z' })], dismissed)).toEqual([]);
    expect(visible([exitedSession('a', { stateAt: '2026-11-21T16:30:00.124Z' })], dismissed)).toHaveLength(1);
  });
});

describe('restore', () => {
  it('shows a dismissed session again, and leaves the others dismissed', () => {
    const sessions = [exitedSession('a'), exitedSession('b')];
    expect(idsOf(visible(sessions, restore(dismissedOf(...sessions), 'a')))).toEqual(['a']);
  });
});

describe('prune', () => {
  it('forgets sessions that left the view', () => {
    const dismissed = dismissedOf(exitedSession('a'), exitedSession('gone'), exitedSession('b'));
    expect([...prune(dismissed, [exitedSession('b'), exitedSession('a'), exitedSession('new')]).keys()]).toEqual(['a', 'b']);
  });

  // A server that starts sends its first views before it has read its history.
  it('forgets none for a view without a session', () => {
    const dismissed = dismissedOf(exitedSession('a'));
    expect([...prune(dismissed, []).keys()]).toEqual(['a']);
  });

  it('forgets a session that the view shows, as it runs again or its state has changed', () => {
    const dismissed = dismissedOf(exitedSession('runs'), exitedSession('changed'), exitedSession('same'));
    const sessions = [
      exitedSession('runs', { exited: false }),
      exitedSession('changed', { stateAt: '2026-11-21T17:59:00Z' }),
      exitedSession('same'),
    ];
    expect([...prune(dismissed, sessions).keys()]).toEqual(['same']);
  });

  it('counts only sessions still in the view towards the 500', () => {
    const sessions = Array.from({ length: 501 }, (_, i) => exitedSession(`s${i}`));
    expect(prune(dismissedOf(...sessions), sessions.slice(0, 500)).size).toBe(500);
  });

  it('keeps at most 500', () => {
    const sessions = Array.from({ length: 501 }, (_, i) => exitedSession(`s${i}`));
    const ids = [...prune(dismissedOf(...sessions), sessions).keys()];
    expect(ids).toHaveLength(500);
    expect(ids[0]).toBe('s1');
    expect(ids.at(-1)).toBe('s500');
  });

  it('counts a session dismissed again among the newest', () => {
    const sessions = Array.from({ length: 501 }, (_, i) => exitedSession(`s${i}`));
    const failedAgain = exitedSession('s0', { stateAt: '2026-11-21T17:00:00Z' });
    const again = dismiss(dismissedOf(...sessions), failedAgain);
    const ids = [...prune(again, [failedAgain, ...sessions.slice(1)]).keys()];
    expect(ids[0]).toBe('s2');
    expect(ids.at(-1)).toBe('s0');
  });
});

describe('load and save', () => {
  it('keep the IDs and times of the dismissed sessions, and nothing else', () => {
    const storage = memoryStorage();
    expect(save(() => storage, dismissedOf(exitedSession('a'), exitedSession('b')))).toBe(true);
    expect(storage.length).toBe(1);
    expect(JSON.parse(storage.getItem('loadline.dismissed') ?? '')).toEqual({ a: failedAt, b: failedAt });
    expect([...load(() => storage)]).toEqual([
      ['a', failedAt],
      ['b', failedAt],
    ]);
  });

  it.each([
    ['nothing', undefined],
    ['malformed JSON', '{"a":'],
    ['no text', ''],
    ['null', 'null'],
    ['a list', `["${failedAt}"]`],
    ['a string', `"${failedAt}"`],
    ['a number', '7'],
    ['values that are no times', '{"a":1,"b":null,"c":"soon","d":{"at":"2026-11-21T16:30:00Z"},"e":["2026-11-21T16:30:00Z"]}'],
  ])('survives storage that holds %s', (_, text) => {
    expect(load(() => memoryStorage(text)).size).toBe(0);
  });

  it('tell storage that holds no dismissal from storage that says nothing', () => {
    expect(read(() => memoryStorage('{}'))?.size).toBe(0);
    for (const text of [undefined, '{"a":', 'null', '[]', '7']) {
      expect(read(() => memoryStorage(text))).toBeNull();
    }
  });

  it('keeps what it can read beside what it cannot', () => {
    expect([...load(() => memoryStorage(`{"a":1,"b":"${failedAt}"}`))]).toEqual([['b', failedAt]]);
  });

  it('survives storage that throws or holds malformed JSON', () => {
    const refused = (): Storage => {
      throw new DOMException('storage is disabled', 'SecurityError');
    };
    expect(load(refused).size).toBe(0);
    expect(save(refused, dismissedOf(exitedSession('a')))).toBe(false);

    const full: Storage = {
      ...memoryStorage(),
      setItem: () => {
        throw new DOMException('quota exceeded', 'QuotaExceededError');
      },
    };
    expect(save(() => full, dismissedOf(exitedSession('a')))).toBe(false);

    // Names that every object has stand for no session unless one is stored.
    const hostile = load(() => memoryStorage(`{"__proto__":"${failedAt}","constructor":{"prototype":1},"toString":"${failedAt}"`));
    expect(hostile.size).toBe(0);
    const names = ['__proto__', 'constructor', 'toString', 'hasOwnProperty'].map((id) => exitedSession(id));
    expect(visible(names, load(() => memoryStorage('{}')))).toEqual(names);
  });

  it('treats a stored __proto__ as an ID like any other', () => {
    const storage = memoryStorage(`{"__proto__":"${failedAt}","constructor":{"stateAt":1}}`);
    const dismissed = load(() => storage);
    expect([...dismissed.keys()]).toEqual(['__proto__']);
    expect('stateAt' in {}).toBe(false);

    save(() => storage, dismissed);
    expect([...load(() => storage).keys()]).toEqual(['__proto__']);
    expect(visible([exitedSession('__proto__'), exitedSession('a')], dismissed).map(({ id }) => id)).toEqual(['a']);
  });
});
