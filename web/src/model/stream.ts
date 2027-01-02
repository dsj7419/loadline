import { isServerInfo, readView } from '../api/guard';
import type { ServerInfo, View } from '../api/types';
import { knownVersion } from './version';

/**
 * Where the page's link to the server stands:
 *
 * - live: the page reads the server's views.
 * - updated: it reads them, but the server is of another version, whose own
 *   page a reload would bring.
 * - outdated: it cannot read them, as the server is of another version.
 * - unreadable: it cannot read them, though nothing says that the versions
 *   differ, so that a reload may not help.
 * - replaced: it takes none, as a demo has the real server's place, or the real
 *   server that of the demo the page is from.
 * - reconnecting: the connection fails.
 * - signed_out: the server is up but refuses the page.
 */
export type StreamStatus = 'live' | 'updated' | 'outdated' | 'unreadable' | 'replaced' | 'reconnecting' | 'signed_out';

/** What createStream works through, replaceable in tests. */
export type StreamSeams = {
  /** The browser's EventSource by default. */
  readonly eventSource?: typeof EventSource;
  /**
   * Gives the HTTP status of a request that needs the page's sign-in, so a
   * failing stream can tell a signed-out page (401) from a server that is
   * down. Without it, a failure always reads as reconnecting.
   */
  readonly probe?: () => Promise<number>;
  /**
   * The version the page is from, or null when it is unknown, as it is
   * without it. Then nothing is said about versions.
   */
  readonly pageVersion?: string | null;
  /** Whether the page is from a demo, and so takes views from demos alone. */
  readonly pageDemo?: boolean;
};

// The waits before the first reconnects in a row. Later ones wait the most,
// which stays under the 3 s a restarted server waits for open dashboards to
// come back before it opens a window of its own.
const firstRetryDelaysMs = [1_000];
const maxRetryDelayMs = 2_000;

const unauthorized = 401;

// A server until it says what it is, before its first view. One from before
// 0.2.0 never does: it is a real one, of another version than this page, which
// only matters once the page cannot read its views.
const unnamed: ServerInfo = { version: '' };

/**
 * Follows the server's stream of views at url and passes each valid one to
 * onView; a payload that is not a View is dropped. When the connection
 * fails, or a view comes from a server of the other kind, it closes the
 * connection and reconnects after 1 s and then every 2 s, starting over once
 * it passes a view on. onStatus hears each change: live or updated once a
 * valid view arrives (an open connection alone proves nothing), outdated or
 * unreadable once one that is not valid does, replaced once any comes from a
 * server of the other kind, and reconnecting when the connection fails. An
 * EventSource cannot see why a connection failed, so the first failure of
 * each run asks the probe, and later failures ask again for as long as the
 * server gives no answer at all: a sign-out can happen while it is down. A
 * 401 reports signed out, which lasts until a view arrives. The returned
 * function stops it.
 */
export function createStream(
  url: string,
  onView: (view: View) => void,
  onStatus: (status: StreamStatus) => void,
  { eventSource = EventSource, probe, pageVersion = null, pageDemo = false }: StreamSeams = {},
): () => void {
  let source: EventSource | null = null;
  let retry: ReturnType<typeof setTimeout> | null = null;
  let failures = 0;
  let status: StreamStatus | null = null;
  let stopped = false;
  // Each view, readable or not, comes from a server that has let the page in,
  // so it starts a new run of failures, which asks afresh.
  let run = 0;
  let question: 'none' | 'asking' | 'answered' | 'unanswered' = 'none';

  const report = (next: StreamStatus): void => {
    if (next !== status) {
      status = next;
      onStatus(next);
    }
  };

  // A view may arrive, or the stream stop, before the answer does; then the
  // answer is out of date.
  const checkSignIn = async (ask: () => Promise<number>): Promise<void> => {
    const asked = run;
    question = 'asking';
    let answer: number;
    try {
      answer = await ask();
    } catch {
      // Unreachable: the server is down, which reconnecting already says.
      // The next failure asks again.
      if (asked === run) {
        question = 'unanswered';
      }
      return;
    }
    if (asked !== run || stopped) {
      return;
    }
    question = 'answered';
    if (answer === unauthorized && status === 'reconnecting') {
      report('signed_out');
    }
  };

  // Left open, the browser would retry on its own schedule alongside ours.
  const reconnectLater = (current: EventSource): void => {
    current.close();
    source = null;
    retry = setTimeout(connect, firstRetryDelaysMs[failures] ?? maxRetryDelayMs);
    failures += 1;
  };

  const connect = (): void => {
    retry = null;
    const current = new eventSource(url);
    source = current;
    let server = unnamed;

    current.addEventListener(
      'server',
      (event) => {
        server = parseServer(event.data);
      },
      { once: true },
    );

    current.addEventListener('view', (event) => {
      if (current !== source) {
        return;
      }
      run += 1;
      question = 'none';
      if ((server.demo ?? false) !== pageDemo) {
        report('replaced');
        // A server that starts opens no dashboard while one is connected, and
        // this page shows nothing of it.
        reconnectLater(current);
        return;
      }
      const view = readView(parseJSON(event.data));
      const serverVersion = knownVersion(server.version);
      const versionsDiffer = pageVersion !== null && serverVersion !== pageVersion;
      if (view === null) {
        report(versionsDiffer ? 'outdated' : 'unreadable');
        return;
      }
      failures = 0;
      onView(view);
      report(versionsDiffer && serverVersion !== null ? 'updated' : 'live');
    });

    current.addEventListener('error', () => {
      if (current !== source) {
        return;
      }
      reconnectLater(current);
      if (status !== 'signed_out') {
        report('reconnecting');
      }
      if (probe !== undefined && (question === 'none' || question === 'unanswered')) {
        void checkSignIn(probe);
      }
    });
  };

  connect();

  return () => {
    stopped = true;
    if (retry !== null) {
      clearTimeout(retry);
      retry = null;
    }
    source?.close();
    source = null;
  };
}

function parseServer(data: unknown): ServerInfo {
  const server = parseJSON(data);
  return isServerInfo(server) ? server : unnamed;
}

// The value in data, or undefined, which no payload holds, when data is not
// JSON text.
function parseJSON(data: unknown): unknown {
  if (typeof data !== 'string') {
    return undefined;
  }
  try {
    return JSON.parse(data);
  } catch {
    return undefined;
  }
}
