import { useEffect, useRef } from 'preact/hooks';

/**
 * Keeps what has the keyboard's focus in sight as it moves. It notes, as the
 * user moves the focus or scrolls, whether what has focus shows its ring and is
 * in sight. Call the function it returns once a render is drawn, with what puts
 * the focus back if the render made it fall. If both were so, the page then
 * scrolls as far as it takes to show the whole row. It stays where it is after
 * a click, and for a user who has scrolled away.
 */
export function useFollowFocus(): (restoreFocus: () => void) => void {
  const noted = useRef({ ring: false, inSight: false });
  useEffect(() => {
    const listening = new AbortController();
    const { signal } = listening;
    // Only now: the browser shows no ring while another window is the active
    // one, as it is when the user answers a session in the terminal.
    const noteFocus = (): void => {
      noted.current = { ring: document.activeElement?.matches(':focus-visible') === true, inSight: isInSight() };
    };
    const noteScroll = (): void => {
      noted.current = { ...noted.current, inSight: isInSight() };
    };
    document.addEventListener('focusin', noteFocus, { signal });
    document.addEventListener('scroll', noteScroll, { signal, passive: true });
    return () => {
      listening.abort();
    };
  }, []);

  return (restoreFocus) => {
    const before = noted.current;
    restoreFocus();
    // The user did not move this focus.
    noted.current = before;
    if (before.ring && before.inSight) {
      const focused = document.activeElement;
      (focused?.closest('li') ?? focused)?.scrollIntoView({ block: 'nearest' });
    }
  };
}

// Asks for no more than the button of a row, which is all that the browser
// brings into sight on Tab.
function isInSight(): boolean {
  const box = document.activeElement?.getBoundingClientRect();
  return box !== undefined && box.top >= 0 && box.bottom <= window.innerHeight;
}
