// The form of every version Loadline builds under, such as 0.2.0 or
// 0.2.0-rc.1+build.7.
const versionForm = /^[0-9A-Za-z.+-]{1,64}$/;

/** The version in text, or null for unknown when it has another form. */
export function knownVersion(text: string): string | null {
  return versionForm.test(text) ? text : null;
}

/**
 * The version this page is from, which the server that served it filled in,
 * or null when it is unknown. The page is built without one.
 */
export function pageVersion(): string | null {
  const element = document.querySelector('meta[name="loadline-version"]');
  return knownVersion(element?.getAttribute('content') ?? '');
}
