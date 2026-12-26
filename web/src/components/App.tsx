import { useSignal, type ReadonlySignal } from '@preact/signals';
import type { Ref } from 'preact';
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'preact/hooks';
import type { AccountView, SessionView, Timestamp, View } from '../api/types';
import { alertTitle, type AlertCount } from '../model/alerts';
import { hidden, visible, type Dismissed } from '../model/dismissed';
import { groupSessions, neighbourOf } from '../model/group';
import { createStream, type StreamStatus } from '../model/stream';
import { pageVersion } from '../model/version';
import { AccountCard } from './AccountCard';
import { AlertBanner } from './AlertBanner';
import { DetailPanel } from './DetailPanel';
import { DismissedSessions } from './DismissedSessions';
import { drawFavicon as drawTabIcon } from './Favicon';
import { Header, type LinkStatus } from './Header';
import { ModelsBar, type Range } from './ModelsBar';
import { Notice, UpdateNotice } from './Notice';
import { browserNotifications, browserOptIn, createNotifier, optInKey, type NotificationApi } from './Notifier';
import { useKeepRowFocus, useReturnFocus } from './rowFocus';
import { SessionGroup } from './SessionGroup';
import { useDismissed } from './useDismissed';

/** Follows the server's views until the returned function is called. */
export type Connect = (onView: (view: View) => void, onStatus: (status: StreamStatus) => void) => () => void;

// The snapshot needs the same sign-in as the stream, so its status tells a
// signed-out page from a server that is down.
async function snapshotStatus(): Promise<number> {
  const response = await fetch('/api/snapshot', { cache: 'no-store' });
  return response.status;
}

const followServer: Connect = (onView, onStatus) =>
  createStream('/api/events', onView, onStatus, { probe: snapshotStatus, pageVersion: pageVersion() });

const reloadPage = (): void => location.reload();

// The statuses under which the page shows what the server holds now, or shows
// nothing yet.
const upToDate: ReadonlySet<LinkStatus> = new Set<LinkStatus>(['connecting', 'live', 'updated']);

// The statuses under which a view may still come without the user's doing
// anything.
const awaitingView: ReadonlySet<LinkStatus> = new Set<LinkStatus>(['connecting', 'reconnecting']);

// Whether the page has missed a view, given whether it had before status: one
// it cannot read leaves it behind the server until it reads one again,
// whatever becomes of the connection meanwhile.
function missesViews(before: boolean, status: StreamStatus): boolean {
  switch (status) {
    case 'outdated':
    case 'unreadable':
      return true;
    case 'live':
    case 'updated':
      return false;
    case 'reconnecting':
    case 'signed_out':
      return before;
  }
}

const tick = 1_000;

type AppProps = {
  readonly connect?: Connect;
  /** The browser's notifications by default; null for none. */
  readonly notifications?: NotificationApi | null;
  readonly drawFavicon?: (alerting: boolean) => void;
  readonly reload?: () => void;
};

/**
 * The dashboard. It shows the latest view the server sent and keeps its own
 * clock, ticking each second, so times in state and countdowns move between
 * views: the server publishes only when something visible changes.
 */
export function App({
  connect = followServer,
  notifications,
  drawFavicon = drawTabIcon,
  reload = reloadPage,
}: AppProps) {
  const [view, setView] = useState<View | null>(null);
  const [status, setStatus] = useState<LinkStatus>('connecting');
  const [behind, setBehind] = useState(false);
  const [openId, setOpenId] = useState<string | null>(null);
  const [range, setRange] = useState<Range>('today');
  const now = useSignal(new Date());
  const notifier = useMemo(() => {
    const api = notifications === undefined ? browserNotifications() : notifications;
    return api === null ? null : createNotifier(api, browserOptIn());
  }, [notifications]);

  useEffect(() => {
    if (notifier === null) {
      return;
    }
    // Another tab changed the notification choice; a key of null stands for
    // storage that was cleared as a whole.
    const follow = ({ key }: StorageEvent): void => {
      if (key === null || key === optInKey) {
        notifier.sync();
      }
    };
    window.addEventListener('storage', follow);
    return () => window.removeEventListener('storage', follow);
  }, [notifier]);

  useEffect(
    () =>
      connect(setView, (next) => {
        setStatus(next);
        setBehind((before) => missesViews(before, next));
      }),
    [connect],
  );

  useEffect(() => {
    const timer = setInterval(() => {
      now.value = new Date();
    }, tick);
    return () => clearInterval(timer);
  }, [now]);

  // No number while the page is behind, as alerts may have come and gone
  // since, nor before the first view, which has yet to say how many there are.
  const alertCount: AlertCount = behind ? 'behind' : view === null ? 'pending' : view.alerts.length;
  const alerting = typeof alertCount === 'number' && alertCount > 0;
  useEffect(() => {
    document.title = alertTitle(alertCount);
  }, [alertCount]);
  useEffect(() => {
    drawFavicon(alerting);
  }, [alerting, drawFavicon]);
  useEffect(() => {
    if (view !== null) {
      notifier?.update(view.alerts);
    }
  }, [view, notifier]);

  const open = openId === null ? null : (view?.sessions.find(({ id }) => id === openId) ?? null);
  const closeDetail = useCallback(() => setOpenId(null), []);
  const sessionsHeading = useRef<HTMLHeadingElement>(null);
  useReturnFocus(openId, sessionsHeading);
  const moveFocus = useKeepRowFocus(sessionsHeading);
  const { dismissed, onDismiss, onRestore } = useDismissed(view);
  useEffect(() => {
    // A session that leaves the view takes its details with it.
    if (openId !== null && view !== null && open === null) {
      setOpenId(null);
    }
  }, [openId, view, open]);

  const stale = !upToDate.has(status);
  const notice = <Notice status={status} onReload={reload} />;
  return (
    <>
      <div class="page" inert={open !== null}>
        <Header status={status} alertCount={alertCount} notifier={notifier} />
        <main class={stale ? 'main is-stale' : 'main'}>
          {/* The page behind open details is inert, so they show the notice then. */}
          {open === null && notice}
          <UpdateNotice status={status} onReload={reload} />
          {view === null ? (
            awaitingView.has(status) && <p class="waiting">Waiting for the Loadline server…</p>
          ) : (
            <>
              <AlertBanner alerts={view.alerts} />
              <Accounts accounts={view.accounts} now={now} range={range} weeklyAlertPct={view.alertsAt.weeklyPct} />
              <Sessions
                sessions={view.sessions}
                dismissed={dismissed}
                now={now}
                viewedAt={view.generatedAt}
                contextAlertPct={view.alertsAt.contextPct}
                onOpen={setOpenId}
                onDismiss={onDismiss}
                onRestore={onRestore}
                moveFocus={moveFocus}
                heading={sessionsHeading}
              />
              <ModelsBar today={view.models} week={view.modelsWeek} range={range} onRange={setRange} />
            </>
          )}
        </main>
      </div>
      {open !== null && <DetailPanel session={open} now={now} stale={stale} notice={notice} onClose={closeDetail} />}
    </>
  );
}

type AccountsProps = {
  readonly accounts: readonly AccountView[];
  readonly now: ReadonlySignal<Date>;
  readonly range: Range;
  readonly weeklyAlertPct: number;
};

function Accounts({ accounts, now, range, weeklyAlertPct }: AccountsProps) {
  const headingId = useId();
  return (
    <section class="accounts" aria-labelledby={headingId}>
      <div class="section-head">
        <h2 id={headingId}>Accounts</h2>
      </div>
      {accounts.length === 0 ? (
        <p class="empty">No accounts yet. They appear once a Claude Code session reports in.</p>
      ) : (
        <div class="account-grid">
          {accounts.map((account) => (
            <AccountCard key={account.dir} account={account} now={now} range={range} weeklyAlertPct={weeklyAlertPct} />
          ))}
        </div>
      )}
    </section>
  );
}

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

function Sessions({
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
