import type { ReadonlySignal } from '@preact/signals';
import type { Ref } from 'preact';
import { useId } from 'preact/hooks';
import type { SessionView, Timestamp } from '../api/types';
import { hidden, visible, type Dismissed } from '../model/dismissed';
import { groupSessions, neighbourOf } from '../model/group';
import { DismissedSessions } from './DismissedSessions';
import { SessionGroup } from './SessionGroup';

type SessionsProps = {
  readonly sessions: readonly SessionView[];
  readonly dismissed: Dismissed;
  readonly now: ReadonlySignal<Date>;
  /** When the server made the view, by its own clock. */
  readonly viewedAt: Timestamp;
  readonly contextAlertPct: number;
  readonly onOpen: (id: string) => void;
  readonly onDismiss: (session: SessionView) => void;
  readonly onRestore: (session: SessionView) => void;
  /** Moves focus to a session's row, or to the heading for null, once a change is drawn. */
  readonly moveFocus: (id: string | null) => void;
  /** The list's heading, which takes focus when nothing better can. */
  readonly heading: Ref<HTMLHeadingElement>;
};

/** The sessions in their groups, and those the user has dismissed. */
export function Sessions({
  sessions,
  dismissed,
  now,
  viewedAt,
  contextAlertPct,
  onOpen,
  onDismiss,
  onRestore,
  moveFocus,
  heading,
}: SessionsProps) {
  const headingId = useId();
  const listed = visible(sessions, dismissed);
  const groups = groupSessions(listed, new Date(viewedAt));
  // The button that is pressed goes with its row, and focus with it.
  const dismissRow = (session: SessionView): void => {
    moveFocus(neighbourOf(groups, session.id));
    onDismiss(session);
  };
  const restoreRow = (session: SessionView): void => {
    moveFocus(session.id);
    onRestore(session);
  };
  return (
    <section class="sessions" aria-labelledby={headingId}>
      <div class="section-head">
        <h2 id={headingId} ref={heading} tabindex={-1}>
          Sessions
        </h2>
        <span class="section-aside num">{listed.length}</span>
      </div>
      {listed.length === 0 && (
        <p class="empty">
          {sessions.length === 0
            ? 'No sessions right now. Start Claude Code and its sessions appear here.'
            : 'All sessions are dismissed.'}
        </p>
      )}
      {groups.map((group) => (
        <SessionGroup
          key={group.key}
          group={group}
          now={now}
          contextAlertPct={contextAlertPct}
          onOpen={onOpen}
          onDismiss={dismissRow}
        />
      ))}
      <DismissedSessions
        sessions={hidden(sessions, dismissed)}
        now={now}
        contextAlertPct={contextAlertPct}
        onOpen={onOpen}
        onRestore={restoreRow}
      />
    </section>
  );
}
