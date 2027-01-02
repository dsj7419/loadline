import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { unrecognised, type View } from '../src/api/types';
import { createStream, type StreamStatus } from '../src/model/stream';
import { sessionOf, viewOf } from './fixtures';

const url = '/api/events';

type Listener = ((this: EventSource, event: MessageEvent) => unknown) | EventListenerObject;
type Added = { readonly listener: Listener; readonly once: boolean };

// Stands in for the browser's EventSource. Each test plays the server and
// the network through open, greet, send and fail. Every event it fires is a
// MessageEvent, which serves listeners for plain events too.
function fakeEventSources() {
  const opened: FakeEventSource[] = [];

  class FakeEventSource implements EventSource {
    static readonly CONNECTING = 0;
    static readonly OPEN = 1;
    static readonly CLOSED = 2;
    readonly CONNECTING = 0;
    readonly OPEN = 1;
    readonly CLOSED = 2;
    readonly url: string;
    readonly withCredentials = false;
    readyState: number = FakeEventSource.CONNECTING;
    onerror = null;
    onmessage = null;
    onopen = null;
    readonly #listeners = new Map<string, readonly Added[]>();

    constructor(url: string | URL) {
      this.url = String(url);
      opened.push(this);
    }

    readonly addEventListener: EventSource['addEventListener'] = (
      type: string,
      listener: Listener | null,
      options?: boolean | AddEventListenerOptions,
    ) => {
      if (listener !== null) {
        const once = typeof options === 'object' && options.once === true;
        this.#listeners.set(type, [...this.#listenersFor(type), { listener, once }]);
      }
    };

    readonly removeEventListener: EventSource['removeEventListener'] = (type: string, listener: Listener | null) => {
      this.#listeners.set(type, this.#listenersFor(type).filter((added) => added.listener !== listener));
    };

    dispatchEvent(event: Event): boolean {
      const message = event instanceof MessageEvent ? event : new MessageEvent(event.type);
      const added = this.#listenersFor(message.type);
      this.#listeners.set(message.type, added.filter(({ once }) => !once));
      for (const { listener } of added) {
        if (typeof listener === 'function') {
          listener.call(this, message);
        } else {
          listener.handleEvent(message);
        }
      }
      return true;
    }

    close(): void {
      this.readyState = FakeEventSource.CLOSED;
    }

    open(): void {
      this.readyState = FakeEventSource.OPEN;
      this.dispatchEvent(new MessageEvent('open'));
    }

    // Delivers the `event: server` message a connection begins with.
    greet(data: unknown): void {
      this.dispatchEvent(new MessageEvent('server', { data }));
    }

    // Delivers an `event: view` message.
    send(data: unknown): void {
      this.dispatchEvent(new MessageEvent('view', { data }));
    }

    // Drops the connection, which the browser would then retry by itself.
    fail(): void {
      this.readyState = FakeEventSource.CONNECTING;
      this.dispatchEvent(new MessageEvent('error'));
    }

    #listenersFor(type: string): readonly Added[] {
      return this.#listeners.get(type) ?? [];
    }
  }

  return { EventSource: FakeEventSource, opened };
}

function startStream(probe?: () => Promise<number>, pageVersion: string | null = '0.2.0', pageDemo = false) {
  const sources = fakeEventSources();
  const views: View[] = [];
  const statuses: StreamStatus[] = [];
  const close = createStream(
    url,
    (view) => views.push(view),
    (status) => statuses.push(status),
    { eventSource: sources.EventSource, pageVersion, pageDemo, ...(probe === undefined ? {} : { probe }) },
  );
  const latest = () => {
    const source = sources.opened.at(-1);
    if (source === undefined) {
      throw new Error('the stream opened no connection');
    }
    return source;
  };
  return { views, statuses, close, opened: sources.opened, latest };
}

// Lets the answers to probes arrive.
async function settled(): Promise<void> {
  for (let i = 0; i < 5; i++) {
    await Promise.resolve();
  }
}

// Runs the pending reconnect and gives how long it waited.
function waitForReconnect(): number {
  const before = Date.now();
  vi.advanceTimersToNextTimer();
  return Date.now() - before;
}

const view = viewOf({ sessions: [sessionOf({ id: 'a' })] });
const named = (version: unknown) => JSON.stringify({ version });
// What a server of this page's version says of itself, a demo or not.
const greeting = (demo: boolean) => JSON.stringify(demo ? { version: '0.2.0', demo } : { version: '0.2.0' });
// A view as a page from before a change to its shape gets it.
const unreadable = JSON.stringify({ ...view, sessions: { a: view.sessions[0] } });
const laterView = viewOf({ generatedAt: '2026-11-21T18:00:05Z', sessions: [sessionOf({ id: 'b' })] });

describe('createStream', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('connects to the given URL', () => {
    const stream = startStream();
    expect(stream.opened.map((source) => source.url)).toEqual([url]);
  });

  it('passes on each valid view', () => {
    const stream = startStream();
    stream.latest().send(JSON.stringify(view));
    stream.latest().send(JSON.stringify(laterView));
    expect(stream.views).toEqual([view, laterView]);
  });

  it('reports live once a valid view arrives, not when the connection opens', () => {
    const stream = startStream();
    stream.latest().open();
    expect(stream.statuses).toEqual([]);
    stream.latest().send(JSON.stringify(view));
    expect(stream.statuses).toEqual(['live']);
  });

  it.each([['not json'], ['{}'], [JSON.stringify({ ...view, sessions: null })], [unreadable], [42]])(
    'passes no view on for %s, and says it cannot read it',
    (payload) => {
      const stream = startStream();
      stream.latest().greet(named('0.2.0'));
      stream.latest().send(payload);
      expect(stream.views).toEqual([]);
      expect(stream.statuses).toEqual(['unreadable']);

      stream.latest().send(JSON.stringify(view));
      expect(stream.views).toEqual([view]);
      expect(stream.statuses).toEqual(['unreadable', 'live']);
    },
  );

  it('reads a view that holds a value added since the page was built', () => {
    const stream = startStream();
    stream.latest().send(JSON.stringify({ ...view, sessions: [{ ...view.sessions[0], state: 'asleep' }] }));
    expect(stream.views.map(({ sessions }) => sessions.map(({ state }) => state))).toEqual([[unrecognised]]);
    expect(stream.statuses).toEqual(['live']);
  });

  it('says the page is outdated while it cannot read the views of a server of another version', () => {
    const stream = startStream();
    stream.latest().greet(named('0.2.0'));
    stream.latest().send(JSON.stringify(view));
    stream.latest().fail();
    waitForReconnect();

    // The server was replaced meanwhile, by one whose views the page cannot read.
    stream.latest().greet(named('0.3.0'));
    stream.latest().send(unreadable);
    stream.latest().send(unreadable);
    expect(stream.views).toEqual([view]);
    expect(stream.statuses).toEqual(['live', 'reconnecting', 'outdated']);

    stream.latest().send(JSON.stringify(laterView));
    expect(stream.views).toEqual([view, laterView]);
    expect(stream.statuses).toEqual(['live', 'reconnecting', 'outdated', 'updated']);
  });

  it('reports a fault, not an outdated page, for an unreadable view from a server of the same version', () => {
    const stream = startStream();
    stream.latest().greet(named('0.2.0'));
    stream.latest().send(JSON.stringify(view));
    stream.latest().send(unreadable);
    expect(stream.views).toEqual([view]);
    expect(stream.statuses).toEqual(['live', 'unreadable']);
  });

  it('reports nothing new for a server of the same version whose views it can read', () => {
    const stream = startStream();
    stream.latest().greet(named('0.2.0'));
    expect(stream.statuses).toEqual([]);
    stream.latest().send(JSON.stringify(view));
    stream.latest().send(JSON.stringify(laterView));
    expect(stream.statuses).toEqual(['live']);
  });

  // Only a server from before 0.2.0 names no version, and a page can meet one
  // after a downgrade.
  it('takes a server that names no version for another one only once it cannot read its views', () => {
    const stream = startStream();
    stream.latest().send(JSON.stringify(view));
    expect(stream.statuses).toEqual(['live']);
    stream.latest().send(unreadable);
    expect(stream.statuses).toEqual(['live', 'outdated']);
  });

  it('claims nothing about versions when it does not know its own', () => {
    const stream = startStream(undefined, null);
    stream.latest().greet(named('0.3.0'));
    stream.latest().send(JSON.stringify(view));
    expect(stream.statuses).toEqual(['live']);

    stream.latest().send(unreadable);
    expect(stream.statuses).toEqual(['live', 'unreadable']);
  });

  it("reads the server's version once for each connection", () => {
    const stream = startStream();
    stream.latest().greet(named('0.2.0'));
    stream.latest().greet(named('0.3.0'));
    stream.latest().send(JSON.stringify(view));
    expect(stream.statuses).toEqual(['live']);

    stream.latest().fail();
    waitForReconnect();
    stream.latest().greet(named('0.3.0'));
    stream.latest().send(JSON.stringify(view));
    expect(stream.statuses).toEqual(['live', 'reconnecting', 'updated']);

    // The version of one connection does not carry over to the next.
    stream.latest().fail();
    waitForReconnect();
    stream.latest().send(JSON.stringify(view));
    expect(stream.statuses).toEqual(['live', 'reconnecting', 'updated', 'reconnecting', 'live']);
  });

  it.each<[unknown]>([
    ['not json'],
    ['{}'],
    ['null'],
    [named(3)],
    [named('')],
    [named('<b>0.3.0</b>')],
    [named('0'.repeat(65))],
    [42],
  ])('takes the version in %s as unknown', (data) => {
    const stream = startStream();
    stream.latest().greet(data);
    stream.latest().send(JSON.stringify(view));
    expect(stream.statuses).toEqual(['live']);
  });

  describe.each([
    ['a demo takes the place of the real server', false],
    ['the real server takes the place of a demo', true],
  ])('when %s', (_, pageDemo) => {
    // A page that has read a view of its own kind and then lost that server.
    function startFollowed(probe?: () => Promise<number>) {
      const stream = startStream(probe, '0.2.0', pageDemo);
      stream.latest().greet(greeting(pageDemo));
      stream.latest().send(JSON.stringify(view));
      stream.latest().fail();
      waitForReconnect();
      return stream;
    }

    it('takes no view, and says that the server was replaced', () => {
      const stream = startFollowed();
      stream.latest().greet(greeting(!pageDemo));
      expect(stream.statuses).toEqual(['live', 'reconnecting']);
      stream.latest().send(JSON.stringify(laterView));
      expect(stream.views).toEqual([view]);
      expect(stream.statuses).toEqual(['live', 'reconnecting', 'replaced']);
    });

    it('says so before its first view, and of one it cannot read', () => {
      const stream = startStream(undefined, '0.2.0', pageDemo);
      stream.latest().greet(greeting(!pageDemo));
      stream.latest().send(unreadable);
      expect(stream.views).toEqual([]);
      expect(stream.statuses).toEqual(['replaced']);
    });

    // A server that starts opens its dashboard unless one is connected.
    it('leaves the connection, and looks again every 2 s', () => {
      const stream = startFollowed();
      const waits: number[] = [];
      for (let attempt = 0; attempt < 3; attempt++) {
        const other = stream.latest();
        other.greet(greeting(!pageDemo));
        other.send(JSON.stringify(laterView));
        expect(other.readyState).toBe(other.CLOSED);
        other.send(JSON.stringify(laterView));
        waits.push(waitForReconnect());
      }
      expect(waits).toEqual([2_000, 2_000, 2_000]);
      expect(stream.views).toEqual([view]);
      expect(stream.statuses).toEqual(['live', 'reconnecting', 'replaced']);
    });

    it('goes on once a server of its own kind is back', () => {
      const stream = startFollowed();
      stream.latest().greet(greeting(!pageDemo));
      stream.latest().send(JSON.stringify(laterView));
      waitForReconnect();
      stream.latest().fail();
      waitForReconnect();
      stream.latest().greet(greeting(pageDemo));
      stream.latest().send(JSON.stringify(laterView));
      expect(stream.views).toEqual([view, laterView]);
      expect(stream.statuses).toEqual(['live', 'reconnecting', 'replaced', 'reconnecting', 'live']);
    });

    // A server that sends a view has let the page in, whichever kind it is.
    it('asks afresh whether the page is signed in once that server is gone too', async () => {
      const answers: ((status: number) => void)[] = [];
      const probe = vi.fn(async () => new Promise<number>((resolve) => answers.push(resolve)));
      const stream = startFollowed(probe);
      stream.latest().greet(greeting(!pageDemo));
      stream.latest().send(JSON.stringify(laterView));
      waitForReconnect();
      stream.latest().fail();
      expect(probe).toHaveBeenCalledTimes(2);

      // The first question is from before that server, so its answer is too.
      answers[0]?.(401);
      await settled();
      expect(stream.statuses.at(-1)).toBe('reconnecting');
      answers[1]?.(401);
      await settled();
      expect(stream.statuses.at(-1)).toBe('signed_out');
    });

    it('opens no connection once it is stopped', () => {
      const stream = startFollowed();
      stream.latest().greet(greeting(!pageDemo));
      stream.latest().send(JSON.stringify(laterView));
      const opened = stream.opened.length;
      stream.close();
      vi.runAllTimers();
      expect(stream.opened).toHaveLength(opened);
    });
  });

  it('follows a demo that restarts', () => {
    const stream = startStream(undefined, '0.2.0', true);
    stream.latest().greet(greeting(true));
    stream.latest().send(JSON.stringify(view));
    stream.latest().fail();
    waitForReconnect();
    stream.latest().greet(greeting(true));
    stream.latest().send(JSON.stringify(laterView));
    expect(stream.views).toEqual([view, laterView]);
    expect(stream.statuses).toEqual(['live', 'reconnecting', 'live']);
  });

  it('takes a server that says nothing of itself for a real one', () => {
    const real = startStream();
    real.latest().send(JSON.stringify(view));
    expect(real.statuses).toEqual(['live']);

    const demo = startStream(undefined, '0.2.0', true);
    demo.latest().send(JSON.stringify(view));
    expect(demo.views).toEqual([]);
    expect(demo.statuses).toEqual(['replaced']);
  });

  // A dashboard left open while the server restarts must be back within the
  // 3 s the new server waits for open dashboards, or it opens another window.
  it('closes a failed connection at once and reconnects after 1 s and then every 2 s', () => {
    const stream = startStream();
    const waits: number[] = [];
    for (let attempt = 0; attempt < 6; attempt++) {
      const failed = stream.latest();
      failed.fail();
      expect(failed.readyState).toBe(failed.CLOSED);
      expect(stream.opened).toHaveLength(attempt + 1);
      waits.push(waitForReconnect());
      expect(stream.opened).toHaveLength(attempt + 2);
    }
    expect(waits).toEqual([1_000, 2_000, 2_000, 2_000, 2_000, 2_000]);
  });

  it('starts the backoff over once a valid view arrives', () => {
    const stream = startStream();
    stream.latest().fail();
    const first = waitForReconnect();
    stream.latest().fail();
    const second = waitForReconnect();
    stream.latest().send(JSON.stringify(view));
    stream.latest().fail();
    expect([first, second, waitForReconnect()]).toEqual([1_000, 2_000, 1_000]);
  });

  it('keeps backing off when a connection opens but sends no valid view', () => {
    const stream = startStream();
    stream.latest().fail();
    const first = waitForReconnect();
    stream.latest().open();
    stream.latest().send('{}');
    stream.latest().fail();
    expect([first, waitForReconnect()]).toEqual([1_000, 2_000]);
  });

  it('reports each change of status once', () => {
    const stream = startStream();
    stream.latest().send(JSON.stringify(view));
    stream.latest().send(JSON.stringify(laterView));
    stream.latest().fail();
    waitForReconnect();
    stream.latest().fail();
    waitForReconnect();
    stream.latest().send(JSON.stringify(view));
    expect(stream.statuses).toEqual(['live', 'reconnecting', 'live']);
  });

  it('ignores a connection it has closed', () => {
    const stream = startStream();
    const failed = stream.latest();
    failed.fail();
    failed.fail();
    failed.send(JSON.stringify(view));
    expect(vi.getTimerCount()).toBe(1);
    expect(stream.views).toEqual([]);
    expect(stream.statuses).toEqual(['reconnecting']);
  });

  it('closes its connection when the stream is closed', () => {
    const stream = startStream();
    stream.close();
    expect(stream.latest().readyState).toBe(stream.latest().CLOSED);
    stream.latest().send(JSON.stringify(view));
    stream.latest().fail();
    expect(stream.views).toEqual([]);
    expect(stream.statuses).toEqual([]);
    expect(vi.getTimerCount()).toBe(0);
  });

  it('cancels a pending reconnect when closed', () => {
    const stream = startStream();
    stream.latest().fail();
    stream.close();
    expect(vi.getTimerCount()).toBe(0);
    vi.advanceTimersByTime(60_000);
    expect(stream.opened).toHaveLength(1);
  });

  it('asks once per run of failures whether the page is still signed in, once the server answers', async () => {
    const probe = vi.fn(async () => 503);
    const stream = startStream(probe);
    stream.latest().fail();
    await settled();
    waitForReconnect();
    stream.latest().fail();
    await settled();
    expect(probe).toHaveBeenCalledTimes(1);

    waitForReconnect();
    stream.latest().send(JSON.stringify(view));
    stream.latest().fail();
    await settled();
    expect(probe).toHaveBeenCalledTimes(2);
  });

  it('asks again on later failures while the server gave no answer, and so notices a sign-out made meanwhile', async () => {
    // The server is down for two failures, then back, refusing the page.
    const answers: (() => Promise<number>)[] = [
      async () => Promise.reject(new TypeError('Failed to fetch')),
      async () => Promise.reject(new TypeError('Failed to fetch')),
      async () => 401,
    ];
    const probe = vi.fn(async () => (answers.shift() ?? (async () => 401))());
    const stream = startStream(probe);
    stream.latest().send(JSON.stringify(view));

    stream.latest().fail();
    await settled();
    waitForReconnect();
    stream.latest().fail();
    await settled();
    expect(stream.statuses).toEqual(['live', 'reconnecting']);

    waitForReconnect();
    stream.latest().fail();
    await settled();
    expect(probe).toHaveBeenCalledTimes(3);
    expect(stream.statuses).toEqual(['live', 'reconnecting', 'signed_out']);

    // Answered: later failures of the run ask no more.
    waitForReconnect();
    stream.latest().fail();
    await settled();
    expect(probe).toHaveBeenCalledTimes(3);
  });

  it('does not ask again while a question is still out', async () => {
    const probe = vi.fn(async () => new Promise<number>(() => undefined));
    const stream = startStream(probe);
    stream.latest().fail();
    waitForReconnect();
    stream.latest().fail();
    await settled();
    expect(probe).toHaveBeenCalledTimes(1);
  });

  it('ignores an answer from an earlier run that lands while a later run is reconnecting', async () => {
    const answers: ((status: number) => void)[] = [];
    const probe = vi.fn(async () => new Promise<number>((resolve) => answers.push(resolve)));
    const stream = startStream(probe);
    stream.latest().fail();
    waitForReconnect();
    stream.latest().send(JSON.stringify(view));
    stream.latest().fail();
    expect(probe).toHaveBeenCalledTimes(2);

    // The first run's question, asked before the view, comes back last.
    answers[0]?.(401);
    await settled();
    expect(stream.statuses).toEqual(['reconnecting', 'live', 'reconnecting']);
  });

  it('does not let a refusal from an earlier run make a later run ask twice', async () => {
    const refusals: ((error: Error) => void)[] = [];
    const probe = vi.fn(async () => new Promise<number>((_, reject) => refusals.push(reject)));
    const stream = startStream(probe);
    stream.latest().fail();
    waitForReconnect();
    stream.latest().send(JSON.stringify(view));
    stream.latest().fail();

    // The first run's question is refused while the second run's is still out.
    refusals[0]?.(new TypeError('Failed to fetch'));
    await settled();
    waitForReconnect();
    stream.latest().fail();
    await settled();
    expect(probe).toHaveBeenCalledTimes(2);
  });

  it('reports signed out when the server refuses the page, and keeps trying until it lets it in', async () => {
    const stream = startStream(async () => 401);
    stream.latest().fail();
    await settled();
    expect(stream.statuses).toEqual(['reconnecting', 'signed_out']);

    waitForReconnect();
    stream.latest().fail();
    await settled();
    expect(stream.statuses).toEqual(['reconnecting', 'signed_out']);
    expect(waitForReconnect()).toBe(2_000);

    stream.latest().send(JSON.stringify(view));
    expect(stream.statuses).toEqual(['reconnecting', 'signed_out', 'live']);
  });

  // A server that sends a view has let the page in, readable or not.
  it('asks afresh whether the page is signed in after a view it cannot read', async () => {
    const answers = [503, 401];
    const probe = vi.fn(async () => answers.shift() ?? 401);
    const stream = startStream(probe);
    stream.latest().fail();
    await settled();
    waitForReconnect();
    stream.latest().greet(named('0.3.0'));
    stream.latest().send(unreadable);
    stream.latest().fail();
    await settled();
    expect(probe).toHaveBeenCalledTimes(2);
    expect(stream.statuses).toEqual(['reconnecting', 'outdated', 'reconnecting', 'signed_out']);

    waitForReconnect();
    stream.latest().greet(named('0.3.0'));
    stream.latest().send(unreadable);
    expect(stream.statuses.at(-1)).toBe('outdated');
  });

  it.each<[string, () => Promise<number>]>([
    ['answers 200', async () => 200],
    ['answers 503', async () => 503],
    ['cannot be reached', async () => Promise.reject(new TypeError('Failed to fetch'))],
  ])('stays reconnecting when the server %s', async (_, probe) => {
    const stream = startStream(probe);
    stream.latest().fail();
    await settled();
    expect(stream.statuses).toEqual(['reconnecting']);
  });

  it('ignores an answer that comes after a view, or after it stopped', async () => {
    let answer: (status: number) => void = () => undefined;
    const late = () => new Promise<number>((resolve) => (answer = resolve));
    const stream = startStream(late);
    stream.latest().fail();
    waitForReconnect();
    stream.latest().send(JSON.stringify(view));
    answer(401);
    await settled();
    expect(stream.statuses).toEqual(['reconnecting', 'live']);

    stream.latest().fail();
    stream.close();
    answer(401);
    await settled();
    expect(stream.statuses).toEqual(['reconnecting', 'live', 'reconnecting']);
  });

  it('uses the browser EventSource by default', () => {
    const sources = fakeEventSources();
    vi.stubGlobal('EventSource', sources.EventSource);
    const close = createStream(url, () => undefined, () => undefined);
    expect(sources.opened.map((source) => source.url)).toEqual([url]);
    close();
  });
});
