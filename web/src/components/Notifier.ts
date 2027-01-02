import { signal, type ReadonlySignal } from '@preact/signals';
import type { AlertView } from '../api/types';
import { alertKey } from '../model/alerts';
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
  /** Notifies of each of the alerts while on, and of none while off. */
  readonly notify: (alerts: readonly AlertView[]) => void;
};

/**
 * Desktop notifications, which start on only when the user turned them on before
 * and the browser still allows them; it never asks the browser by itself.
 */
export function createNotifier(api: NotificationApi, optIn: OptInStore): Notifier {
  const state = signal<NotifierState>(initialState(api.permission(), optIn.load()));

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
    notify: (alerts) => {
      if (state.value !== 'on') {
        return;
      }
      for (const alert of alerts) {
        api.show('Loadline', alert.message, alertKey(alert));
      }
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
