/**
 * Calls changed when another tab of the page changes what local storage keeps
 * under key, until the function it returns is called.
 */
export function followOtherTabs(key: string, changed: () => void): () => void {
  const heard = (event: StorageEvent): void => {
    // A key of null stands for storage that was cleared as a whole.
    if (event.key === null || event.key === key) {
      changed();
    }
  };
  window.addEventListener('storage', heard);
  return () => window.removeEventListener('storage', heard);
}
