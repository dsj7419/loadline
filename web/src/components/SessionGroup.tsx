import type { ReadonlySignal } from '@preact/signals';
import type { SessionView } from '../api/types';
import type { Group } from '../model/group';
import { SessionRow } from './SessionRow';

type SessionGroupProps = {
  readonly group: Group;
  readonly now: ReadonlySignal<Date>;
  readonly contextAlertPct: number;
  readonly onOpen: (id: string) => void;
  readonly onDismiss: (session: SessionView) => void;
};

/** The sessions under one heading, such as Needs you. */
export function SessionGroup({ group, now, contextAlertPct, onOpen, onDismiss }: SessionGroupProps) {
  return (
    <section class={`group group-${group.key}`}>
      <div class="group-head">
        <h3>{group.label}</h3>
        <span class="group-count num">{group.sessions.length}</span>
      </div>
      <ul class="rows">
        {group.sessions.map((session) => (
          <SessionRow
            key={session.id}
            session={session}
            now={now}
            contextAlertPct={contextAlertPct}
            onOpen={onOpen}
            action="Dismiss"
            onAction={onDismiss}
          />
        ))}
      </ul>
    </section>
  );
}
