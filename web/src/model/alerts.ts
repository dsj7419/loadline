/**
 * The alert count the page shows, or why it shows none: 'pending' before the
 * first view has arrived, and 'behind' once the page has fallen behind the
 * server and can no longer say how many alerts there are.
 */
export type AlertCount = number | 'pending' | 'behind';

/**
 * The page title, led by the number of current alerts when there are any:
 * (2) Loadline. It is the plain name before the first view, and says the page
 * is not updating once it has fallen behind the server.
 */
export function alertTitle(count: AlertCount): string {
  if (count === 'behind') {
    return 'Not updating · Loadline';
  }
  if (count === 'pending') {
    return 'Loadline';
  }
  return Number.isInteger(count) && count > 0 ? `(${count}) Loadline` : 'Loadline';
}
