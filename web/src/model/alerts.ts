/**
 * How many alerts there are, or why the page cannot tell: 'pending' before the
 * first view, and 'behind' while it is behind the server.
 */
export type AlertCount = number | 'pending' | 'behind';

/** The page title, led by the number of alerts when there are any: (2) Loadline. */
export function alertTitle(count: AlertCount): string {
  if (count === 'behind') {
    return 'Not updating · Loadline';
  }
  if (count === 'pending') {
    return 'Loadline';
  }
  return Number.isInteger(count) && count > 0 ? `(${count}) Loadline` : 'Loadline';
}
