// What the component tests share. Importing it freezes the date and tidies the
// page after each test, so a test file that uses nothing else from it imports
// it all the same.
import { act, cleanup, render, screen, within } from '@testing-library/preact';
import { afterEach, beforeEach, vi } from 'vitest';
import type { View } from '../src/api/types';
import { App } from '../src/components/App';
import type { NotificationApi, OptInStore } from '../src/components/Notifier';
import type { StreamStatus } from '../src/model/stream';

// A Saturday. Tests run in UTC, so local times read as written.
export const now = new Date('2026-11-21T18:00:00Z');

beforeEach(() => {
  // Only the date is frozen, so timers and user events run as usual.
  vi.useFakeTimers({ toFake: ['Date'], now });
  // jsdom lays nothing out, and has no such method.
  Element.prototype.scrollIntoView = () => {};
});

afterEach(() => {
  // Preact ends the effects of what it removes only after the next paint, when
  // a test file that is done has no window left. act does not wait for that.
  act(cleanup);
  vi.useRealTimers();
  // Spies on shared prototypes, such as HTMLElement's focus, must not outlive
  // their test, even one that fails.
  vi.restoreAllMocks();
  document.title = '';
  localStorage.clear();
});

// Lets Preact render what a plain DOM event changed, without flushing the
// effects it runs after paint, as a real browser would not have yet.
export async function rendered(): Promise<void> {
  await Promise.resolve();
  await Promise.resolve();
}

export function pressKey(key: string, init: KeyboardEventInit = {}): void {
  document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init }));
}

// Matches the innermost element that reads text as a whole, though parts of
// it sit in child elements, as amounts set in their own type do.
export function wholeText(text: string): (content: string, element: Element | null) => boolean {
  return (_, element) =>
    element !== null && element.textContent === text && [...element.children].every((child) => child.textContent !== text);
}

// The text in element, leaving out each child element that keep turns away,
// with all it holds.
function textOf(element: Element, keep: (child: Element) => boolean): string {
  return [...element.childNodes]
    .map((node) => (node instanceof Element ? (keep(node) ? textOf(node, keep) : '') : (node.textContent ?? '')))
    .join('');
}

// What a sighted user reads: all but the text set aside for screen readers.
export function seenText(element: Element): string {
  return textOf(element, (child) => !child.classList.contains('visually-hidden'));
}

// What a screen reader reads: all but what aria-hidden hides.
export function spokenText(element: Element): string {
  return textOf(element, (child) => child.getAttribute('aria-hidden') !== 'true');
}

export function memoryOptIn(initial = false): { store: OptInStore; saved: boolean[] } {
  let on = initial;
  const saved: boolean[] = [];
  return {
    store: {
      load: () => on,
      save: (value: boolean) => {
        on = value;
        saved.push(value);
      },
    },
    saved,
  };
}

export function fakeNotifications(permission: NotificationPermission = 'default', answer: NotificationPermission = 'granted') {
  let current = permission;
  const shown: string[] = [];
  const requestPermission = vi.fn(async () => {
    current = answer;
    return answer;
  });
  const api: NotificationApi = {
    permission: () => current,
    requestPermission,
    show: (_title, body) => {
      shown.push(body);
    },
  };
  return { api, requestPermission, shown };
}

// Renders the page with the stream, notifications and favicon replaced, and
// returns what plays the server.
export function renderApp({ notifications = null, demo = false }: { notifications?: NotificationApi | null; demo?: boolean } = {}) {
  let onView: (view: View) => void = () => {};
  let onStatus: (status: StreamStatus) => void = () => {};
  const drawFavicon = vi.fn<(alerting: boolean) => void>();
  const reload = vi.fn<() => void>();
  render(
    <App
      connect={(view, status) => {
        onView = view;
        onStatus = status;
        return () => {};
      }}
      notifications={notifications}
      demo={demo}
      drawFavicon={drawFavicon}
      reload={reload}
    />,
  );
  return {
    drawFavicon,
    reload,
    // What the stream says of its connection, apart from the views it reads.
    report: (status: StreamStatus) => {
      act(() => onStatus(status));
    },
    send: (view: View) => {
      act(() => {
        onView(view);
        onStatus('live');
      });
    },
    lose: (status: StreamStatus = 'reconnecting') => {
      act(() => onStatus(status));
    },
  };
}

// What the header says of the page's link to the server.
export function linkText(): string | null {
  return within(screen.getByRole('banner')).getByRole('status').textContent;
}

export function sessionsRegion() {
  return screen.getByRole('region', { name: 'Sessions' });
}

// The row a session's button sits in, which holds the session's figures.
export function rowOf(button: HTMLElement): HTMLElement {
  const row = button.closest('li');
  if (row === null) {
    throw new Error('the button is not in a row');
  }
  return row;
}

export const waiting = {
  id: 'waiting-1',
  name: 'copper-lantern',
  state: 'needs_you',
  waitReason: 'permission prompt',
  stateAt: '2026-11-21T17:58:48Z',
  effort: 'xhigh',
};
