/** Words for a screen reader, and which ones they are of those said so far. */
export type Announcement = { readonly words: string; readonly turn: number };

/**
 * Has a screen reader say each announcement once. Render it from the start and
 * outside of what is ever inert: a reader hears of what changes in a region that
 * it knows already. The same words in another turn are said again.
 */
export function Announcer({ words, turn }: Announcement) {
  return (
    <div class="visually-hidden" role="status">
      <p key={turn}>{words}</p>
    </div>
  );
}
