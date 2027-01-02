import { useEffect, useState } from 'preact/hooks';
import type { View } from '../api/types';
import { createAlertWatch } from '../model/alerts';
import type { Announcement } from './Announcer';
import type { Notifier } from './Notifier';

type Options = {
  readonly view: View | null;
  /** Whether the page is behind the server, so that its alerts may be gone. */
  readonly behind: boolean;
  readonly notifier: Notifier | null;
};

/**
 * Tells the notifier of each alert that is new, and returns what a screen reader
 * is to be told of the alerts: nothing until they change.
 */
export function useAlertNews({ view, behind, notifier }: Options): Announcement {
  const [watchAlerts] = useState(createAlertWatch);
  const [announcement, setAnnouncement] = useState<Announcement>({ words: '', turn: 0 });
  useEffect(() => {
    if (view === null) {
      return;
    }
    const { fresh, words } = watchAlerts(view);
    notifier?.notify(fresh);
    if (words !== null) {
      setAnnouncement(({ turn }) => ({ words, turn: turn + 1 }));
    }
  }, [view, notifier, watchAlerts]);
  useEffect(() => {
    if (behind) {
      setAnnouncement(({ turn }) => ({ words: '', turn }));
    }
  }, [behind]);
  return announcement;
}
