import { signal } from '@preact/signals';
import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import type { SessionView, View } from '../api/types';
import { dismiss, dismissedKey, load, prune, read, restore, save, type Dismissed } from '../model/dismissed';

const browserStorage = (): Storage => localStorage;

type Dismissals = {
  readonly dismissed: Dismissed;
  readonly onDismiss: (session: SessionView) => void;
  readonly onRestore: (session: SessionView) => void;
};

/**
 * The sessions the user dismissed in this browser. It follows what its other
 * tabs dismiss and restore, and forgets the sessions that the view no longer
 * hides.
 */
export function useDismissed(view: View | null): Dismissals {
  const [kept] = useState(() => signal(load(browserStorage)));
  const written = useRef(true);

  // Another tab may have written since this one last read, so the change is
  // made to what storage holds now. The page's own dismissals count where
  // storage says nothing, or did not take the last change.
  const change = useCallback(
    (apply: (dismissed: Dismissed) => Dismissed) => {
      const next = apply((written.current ? read(browserStorage) : null) ?? kept.peek());
      kept.value = next;
      written.current = save(browserStorage, next);
    },
    [kept],
  );

  useEffect(() => {
    // A key of null stands for storage that was cleared as a whole.
    const follow = ({ key }: StorageEvent): void => {
      if (key === null || key === dismissedKey) {
        kept.value = load(browserStorage);
      }
    };
    window.addEventListener('storage', follow);
    return () => window.removeEventListener('storage', follow);
  }, [kept]);

  useEffect(() => {
    if (view === null) {
      return;
    }
    const forget = (dismissed: Dismissed): Dismissed => prune(dismissed, view.sessions);
    if (forget(kept.peek()).size < kept.peek().size) {
      change(forget);
    }
  }, [view, kept, change]);

  return {
    dismissed: kept.value,
    onDismiss: useCallback((session) => change((before) => dismiss(before, session)), [change]),
    onRestore: useCallback((session) => change((before) => restore(before, session.id)), [change]),
  };
}
