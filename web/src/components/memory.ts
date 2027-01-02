import { ownStorage, type PageStorage } from '../model/storage';
import { browserNotifications, type NotificationApi } from './Notifier';

/** What holds the choices that the user makes on the page. */
export type Memory = {
  readonly storage: () => PageStorage;
  /** Null for none. The browser remembers whether the user allowed them. */
  readonly notifications: NotificationApi | null;
};

/** The browser's, for every page from this address. */
export function browserMemory(notifications: NotificationApi | null = browserNotifications()): Memory {
  return { storage: () => localStorage, notifications };
}

/**
 * A demo's own, which ends with it, as the real dashboard has the same address.
 * Notifications turn on without asking the browser, and show nothing.
 */
export function demoMemory(): Memory {
  const storage = ownStorage();
  return {
    storage: () => storage,
    notifications: { permission: () => 'granted', requestPermission: async () => 'granted', show: () => {} },
  };
}
