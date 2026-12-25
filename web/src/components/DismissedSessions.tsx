import type { ReadonlySignal } from '@preact/signals';
import { useEffect, useState } from 'preact/hooks';
import type { SessionView } from '../api/types';
import { newestFirst } from '../model/group';
import { SessionRow } from './SessionRow';

type DismissedSessionsProps = {
  readonly sessions: readonly SessionView[];
  readonly now: ReadonlySignal<Date>;
  readonly contextAlertPct: number;
  readonly onOpen: (id: string) => void;
  readonly onRestore: (session: SessionView) => void;
};

/**
 * The line that says how many sessions are dismissed, with a button that
 * shows them below it. Its live region is there, empty, while there are none:
 * a screen reader may miss one that comes with its words.
 */
export function DismissedSessions({ sessions, now, contextAlertPct, onOpen, onRestore }: DismissedSessionsProps) {
  const [shown, setShown] = useState(false);
  const verb = shown ? 'Hide' : 'Show';
  const any = sessions.length > 0;
  useEffect(() => {
    // The next one dismissed goes out of sight, as the first did.
    if (!any) {
      setShown(false);
    }
  }, [any]);

  return (
    <div class={any ? 'dismissed' : 'dismissed-idle'}>
      <div class="dismissed-line">
        <p role="status">{any && `${sessions.length} dismissed`}</p>
        {any && (
          <>
            <span aria-hidden="true">·</span>
            <button
              type="button"
              class="dismissed-toggle"
              aria-label={`${verb} dismissed sessions`}
              aria-expanded={shown}
              data-dismissed-toggle
              onClick={() => setShown(!shown)}
            >
              {verb}
            </button>
          </>
        )}
      </div>
      {any && shown && (
        <ul class="rows" aria-label="Dismissed sessions">
          {newestFirst(sessions).map((session) => (
            <SessionRow
              key={session.id}
              session={session}
              now={now}
              contextAlertPct={contextAlertPct}
              onOpen={onOpen}
              action="Restore"
              onAction={onRestore}
            />
          ))}
        </ul>
      )}
    </div>
  );
}
