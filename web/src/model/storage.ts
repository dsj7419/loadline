/** The parts of the browser's storage that the page uses. */
export type PageStorage = Pick<Storage, 'getItem' | 'setItem'>;

/** A storage of the page's own, which ends with it. */
export function ownStorage(): PageStorage {
  const kept = new Map<string, string>();
  return {
    getItem: (key) => kept.get(key) ?? null,
    setItem: (key, value) => {
      kept.set(key, value);
    },
  };
}
