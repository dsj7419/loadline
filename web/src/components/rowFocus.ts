import type { RefObject } from 'preact';
import { useCallback, useLayoutEffect, useRef } from 'preact/hooks';
import { useFollowFocus } from './followFocus';

// Where keyboard focus goes as session rows come and go. A row is found by
// its session's id each time, because a row that changes group is a new
// element in another list.

function rowOf(id: string): HTMLElement | undefined {
  const rows = document.querySelectorAll<HTMLElement>('[data-session]');
  return [...rows].find((row) => row.dataset['session'] === id);
}

// The button beside a row's own that takes this action, which is to dismiss
// its session or to restore it. A session that moves between the two lists has
// the other one, where a key meant for the first would do the opposite.
function actionOf(id: string, action: string | undefined): HTMLElement | undefined {
  const buttons = document.querySelectorAll<HTMLElement>('[data-session-action]');
  return [...buttons].find(({ dataset }) => dataset['sessionAction'] === id && dataset['action'] === action);
}

// Notes the button of the session list that holds focus, if one does, as a
// function that finds it again, or else its session's row.
function focusedInList(): (() => HTMLElement | undefined) | null {
  const active = document.activeElement;
  if (!(active instanceof HTMLElement)) {
    return null;
  }
  const { session, sessionAction, action, dismissedToggle } = active.dataset;
  if (session !== undefined) {
    return () => rowOf(session);
  }
  if (sessionAction !== undefined) {
    return () => actionOf(sessionAction, action) ?? rowOf(sessionAction);
  }
  // The one toggle there is goes only when there is nothing left to show.
  return dismissedToggle !== undefined ? () => undefined : null;
}

function focusFell(): boolean {
  return document.activeElement === null || document.activeElement === document.body;
}

/**
 * Keeps focus in the session list across renders. A browser drops focus to
 * the body when the focused element moves or is replaced, which a row does
 * when its session changes group. Call it in the component that renders the
 * rows: it notes the focused button as the render begins, and if focus fell to
 * the body by the time the render is drawn, puts it back on that button, on
 * its session's row when only the button has gone, or on fallback when the
 * session has. The page then follows it as useFollowFocus says. Focus the user
 * moved off the list stays where it is.
 *
 * The function it returns moves focus once the next render is drawn: to the
 * row of the session with this ID, or to fallback for null.
 */
export function useKeepRowFocus(fallback: RefObject<HTMLElement | null>): (id: string | null) => void {
  const before = focusedInList();
  const follow = useFollowFocus();
  const next = useRef<{ readonly id: string | null } | null>(null);
  useLayoutEffect(() => {
    const asked = next.current;
    next.current = null;
    if (asked !== null) {
      ((asked.id === null ? undefined : rowOf(asked.id)) ?? fallback.current)?.focus();
      return;
    }
    if (before === null) {
      return;
    }
    follow(() => {
      if (focusFell()) {
        (before() ?? fallback.current)?.focus({ preventScroll: true });
      }
    });
  });
  return useCallback((id) => {
    next.current = { id };
  }, []);
}

/**
 * Once the details close, puts focus back on the row they were opened from,
 * or on fallback when the session has left the view.
 */
export function useReturnFocus(openId: string | null, fallback: RefObject<HTMLElement | null>): void {
  const opened = useRef<string | null>(null);
  useLayoutEffect(() => {
    if (openId !== null) {
      opened.current = openId;
      return;
    }
    const id = opened.current;
    opened.current = null;
    if (id === null) {
      return;
    }
    (rowOf(id) ?? fallback.current)?.focus();
  }, [openId]);
}
