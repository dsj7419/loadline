import { signal, type ReadonlySignal } from '@preact/signals';
import type { AlertKind, AlertView } from '../api/types';
import type { PageStorage } from '../model/storage';

/** The parts of the browser's Notification API the dashboard uses. */
export type NotificationApi = {
  readonly permission: () => NotificationPermission;
  readonly requestPermission: () => Promise<NotificationPermission>;
  readonly show: (title: string, body: string, tag: string) => void;
};

/** The browser's notifications, or null in a browser without them. */
export function browserNotifications(): NotificationApi | null {
  if (typeof Notification === 'undefined') {
    return null;
  }
  return {
    permission: () => Notification.permission,
    requestPermission: () => Notification.requestPermission(),
    show: (title, body, tag) => {
      try {
        const notification = new Notification(title, { body, tag });
        notification.onclick = () => {
          window.focus();
          notification.close();
        };
      } catch {
        // Some browsers only notify from a service worker. Notifications
        // are extra: the banner, title and icon still show the alert.
      }
    },
  };
}

/** Remembers whether the user turned notifications on. */
export type OptInStore = {
  readonly load: () => boolean;
  readonly save: (on: boolean) => void;
};

/** Where local storage keeps the opt-in, shared by every tab of the page. */
export const optInKey = 'loadline.notifications';

/**
 * Keeps the opt-in in storage. The browser's can be disabled, full or refused
 * outright; then the choice lasts only as long as the page.
 */
export function storedOptIn(storage: () => PageStorage): OptInStore {
  return {
    load: () => {
      try {
        return storage().getItem(optInKey) === 'on';
      } catch {
        return false;
      }
    },
    save: (on) => {
      try {
        storage().setItem(optInKey, on ? 'on' : 'off');
      } catch {
        // Without storage the choice is not remembered, which is all.
      }
    },
  };
}

/** Whether the notifier shows notifications: off until the user turns it on. */
export type NotifierState = 'off' | 'on' | 'blocked';

export type Notifier = {
  readonly state: ReadonlySignal<NotifierState>;
  /**
   * Turns notifications on or off. Turning them on asks the browser for
   * permission when it has none yet, so it must only run on the user's click.
   */
  readonly toggle: () => Promise<void>;
  /**
   * Takes on the choice another tab stored. It never asks for permission, which
   * takes a click, nor notifies of alerts that are already showing.
   */
  readonly sync: () => void;
  /** Hears each view's alerts, and notifies of those that are new while on. */
  readonly update: (alerts: readonly AlertView[]) => void;
};

// The alerts worth interrupting for: they want something done now, and an
// account on credits is spending money.
const notifyingKinds: ReadonlySet<AlertKind> = new Set<AlertKind>(['needs_you', 'runs_out', 'credits_active']);

/**
 * Notifies once for each needs-you, runs-out or credits-active alert that no
 * earlier update had. One that clears and comes back is new, because it comes
 * back with a new since. With the same one it never cleared: a server that
 * starts sends a view without alerts before it has read its history. The
 * first update is the baseline: alerts already showing when the page loads,
 * or when notifications are turned on, never notify.
 *
 * It starts on only when the user turned it on before and the browser still
 * allows notifications; it never asks the browser by itself.
 */
export function createNotifier(api: NotificationApi, optIn: OptInStore): Notifier {
  const state = signal<NotifierState>(initialState(api.permission(), optIn.load()));
  const known = new Set<string>();
  // The first update only records what is showing.
  let first = true;

  return {
    state,
    toggle: async () => {
      if (state.value === 'on') {
        state.value = 'off';
        optIn.save(false);
        return;
      }
      if (state.value === 'blocked') {
        return;
      }
      const permission = api.permission() === 'granted' ? 'granted' : await askPermission(api);
      state.value = stateFor(permission);
      optIn.save(state.value === 'on');
    },
    sync: () => {
      state.value = initialState(api.permission(), optIn.load());
    },
    update: (alerts) => {
      for (const alert of alerts) {
        if (!notifyingKinds.has(alert.kind)) {
          continue;
        }
        const key = keyOf(alert);
        if (state.value === 'on' && !first && !known.has(key)) {
          api.show('Loadline', alert.message, key);
        }
        known.add(key);
      }
      first = false;
    },
  };
}

function initialState(permission: NotificationPermission, optedIn: boolean): NotifierState {
  if (permission === 'denied') {
    return 'blocked';
  }
  return optedIn && permission === 'granted' ? 'on' : 'off';
}

async function askPermission(api: NotificationApi): Promise<NotificationPermission> {
  try {
    return await api.requestPermission();
  } catch {
    // Treated as dismissed: the user can try again.
    return 'default';
  }
}

function stateFor(permission: NotificationPermission): NotifierState {
  switch (permission) {
    case 'granted':
      return 'on';
    case 'denied':
      return 'blocked';
    case 'default':
      return 'off';
  }
}

// To the millisecond, which is all that a server knows of the time once it has
// restarted.
function keyOf(alert: AlertView): string {
  return [alert.kind, alert.dir, alert.session, Date.parse(alert.since)].join('\n');
}
