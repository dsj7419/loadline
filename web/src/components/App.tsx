import { useSignal } from '@preact/signals';
import { useCallback, useEffect, useMemo, useRef, useState } from 'preact/hooks';
import type { View } from '../api/types';
import { alertTitle, type AlertCount } from '../model/alerts';
import { pageIsDemo } from '../model/demo';
import { createStream, type StreamStatus } from '../model/stream';
import { pageVersion } from '../model/version';
import { Accounts } from './Accounts';
import { AlertBanner } from './AlertBanner';
import { Announcer } from './Announcer';
import { DetailPanel } from './DetailPanel';
import { drawFavicon as drawTabIcon } from './Favicon';
import { Header, type LinkStatus } from './Header';
import { browserMemory, demoMemory } from './memory';
import { ModelsBar, type Range } from './ModelsBar';
import { HistoryNotice, Notice, UpdateNotice } from './Notice';
import { createNotifier, optInKey, storedOptIn, type NotificationApi } from './Notifier';
import { followOtherTabs } from './otherTabs';
import { useKeepRowFocus, useReturnFocus } from './rowFocus';
import { Sessions } from './Sessions';
import { useAlertNews } from './useAlertNews';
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
  createStream('/api/events', onView, onStatus, { probe: snapshotStatus, pageVersion: pageVersion(), pageDemo: pageIsDemo() });

const reloadPage = (): void => location.reload();

// The statuses under which a view may still come without the user's doing
// anything.
const awaitingView: ReadonlySet<LinkStatus> = new Set<LinkStatus>(['connecting', 'reconnecting']);

// Whether the page has missed a view, given whether it had before status: one
// it cannot read, or must not show, leaves it behind the server until it reads
// one again, whatever becomes of the connection meanwhile.
function missesViews(before: boolean, status: StreamStatus): boolean {
  switch (status) {
    case 'outdated':
    case 'unreadable':
    case 'replaced':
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
  /** Whether a demo served the page. */
  readonly demo?: boolean;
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
  demo = pageIsDemo(),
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
  const memory = useMemo(() => (demo ? demoMemory() : browserMemory(notifications)), [demo, notifications]);
  const notifier = useMemo(
    () => (memory.notifications === null ? null : createNotifier(memory.notifications, storedOptIn(memory.storage))),
    [memory],
  );

  useEffect(() => (notifier === null ? undefined : followOtherTabs(optInKey, notifier.sync)), [notifier]);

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
  const announcement = useAlertNews({ view, behind, notifier });

  const open = openId === null ? null : (view?.sessions.find(({ id }) => id === openId) ?? null);
  const closeDetail = useCallback(() => setOpenId(null), []);
  const sessionsHeading = useRef<HTMLHeadingElement>(null);
  useReturnFocus(openId, sessionsHeading);
  const moveFocus = useKeepRowFocus(sessionsHeading);
  const { dismissed, onDismiss, onRestore } = useDismissed(view, memory.storage);
  useEffect(() => {
    // A session that leaves the view takes its details with it.
    if (openId !== null && view !== null && open === null) {
      setOpenId(null);
    }
  }, [openId, view, open]);

  const notice = <Notice status={status} demo={demo} onReload={reload} hasView={view !== null} />;
  return (
    <>
      <div class="page" inert={open !== null}>
        <Header status={status} demo={demo} alertCount={alertCount} notifier={notifier} />
        <main class="main">
          {/* The page behind open details is inert, so they show the notice then. */}
          {open === null && notice}
          <UpdateNotice status={status} onReload={reload} />
          <HistoryNotice off={view?.historyOff === true} />
          {view === null ? (
            awaitingView.has(status) && <p class="waiting">Waiting for the Loadline server…</p>
          ) : (
            <>
              <AlertBanner alerts={view.alerts} sessions={view.sessions} />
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
      {open !== null && <DetailPanel session={open} now={now} notice={notice} onClose={closeDetail} />}
      <Announcer {...announcement} />
    </>
  );
}
