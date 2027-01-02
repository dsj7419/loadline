import type { ReadonlySignal } from '@preact/signals';
import { useEffect, useId, useRef, useState } from 'preact/hooks';
import { unrecognised, type SessionView } from '../api/types';
import { assignmentNote, modelText, sessionTitle, shareOfAccount, timeInState } from '../model/describe';
import { formatUSD } from '../model/format';
import { ContextBar } from './ContextBar';
import { InfoIcon } from './Icons';
import { StateTag } from './StateTag';

type SessionRowProps = {
  readonly session: SessionView;
  readonly now: ReadonlySignal<Date>;
  /** The context usage, in percent, from which a session alerts. */
  readonly contextAlertPct: number;
  /** Opens the session's details. */
  readonly onOpen: (id: string) => void;
  /** What the button of a session whose process has exited says and does. */
  readonly action: 'Dismiss' | 'Restore';
  readonly onAction: (session: SessionView) => void;
};

// How long, in milliseconds, a row stays marked after a new prompt arrives.
const newPromptMs = 600;

// Whether a new wait has just begun, so the row can mark itself for a moment.
// The first render is never marked, only a later change of the time to another:
// a session that stops needing the user stays calm, and so does one whose server
// has restarted, which keeps that time to the millisecond. In a wait that no
// hook tells of, each finished tool may have begun the next, so it marks too.
function useNewPrompt(waitSince: number | null): boolean {
  const [fresh, setFresh] = useState(false);
  const previous = useRef(waitSince);
  useEffect(() => {
    if (waitSince === previous.current) {
      return;
    }
    previous.current = waitSince;
    if (waitSince === null) {
      setFresh(false);
      return;
    }
    setFresh(true);
    const timer = setTimeout(() => setFresh(false), newPromptMs);
    return () => clearTimeout(timer);
  }, [waitSince]);
  return fresh;
}

/**
 * One session as a row that opens its details, by click, Enter or Space. The
 * row reads the page's clock, so its time in state counts up between views.
 *
 * The button covers the whole row but holds only the session's name and
 * account, and is named by its state, name and account. It is described by
 * its model when that is known; a bare dash is not worth announcing. The
 * figures beside it are plain text: they tick every second, and a button
 * named by them would be announced afresh each time.
 *
 * Once the session's process has exited, a second button dismisses the
 * session, or restores it. A session that runs has none: it may wait on the
 * user.
 */
export function SessionRow({ session, now, contextAlertPct, onOpen, action, onAction }: SessionRowProps) {
  const stateId = useId();
  const nameId = useId();
  const accountId = useId();
  const modelId = useId();
  const share = shareOfAccount(session);
  const assignment = assignmentNote(session);
  const { model, effort } = modelText(session);
  const newPrompt = useNewPrompt(session.waitSince === null ? null : Date.parse(session.waitSince));
  // Only a needs_you row's time carries the tool and its target, which the
  // layout cuts to one line; its title gives the whole of it on hover. No
  // other row's time overflows, so none other gets a title that repeats it.
  const timeText = timeInState(session, now.value);
  const timeTitle = session.state === 'needs_you' ? timeText : undefined;
  return (
    <li
      class={`session row is-${session.state}${session.exited ? ' has-action' : ''}${newPrompt ? ' waiting-changed' : ''}`}
    >
      <span class="row-state">
        <StateTag state={session.state} labelId={stateId} />
      </span>
      <button
        type="button"
        class="row-name row-open"
        aria-haspopup="dialog"
        aria-labelledby={`${stateId} ${nameId} ${accountId}`}
        aria-describedby={session.model !== '' ? modelId : undefined}
        data-session={session.id}
        onClick={() => onOpen(session.id)}
      >
        <span id={nameId} class="name beside-chip">
          {sessionTitle(session)}
        </span>{' '}
        <span id={accountId} class="chip chip-account">
          {session.account}
        </span>
      </button>
      <span id={modelId} class="row-model">
        {model}
        {effort !== null && (
          <>
            {' '}
            <span class="effort">{effort}</span>
          </>
        )}
      </span>
      <span class="row-context">
        <ContextBar session={session} alertPct={contextAlertPct} />
      </span>
      <span class="row-cost num">{formatUSD(session.costUSD)}</span>
      <span class="row-meta">
        <span class="meta-item meta-time" title={timeTitle}>{timeText}</span>
        {share !== null && <span class="meta-item">{share}</span>}
        {session.subagents > 0 && (
          <span class="meta-item">
            {session.subagents} {session.subagents === 1 ? 'subagent' : 'subagents'}
          </span>
        )}
        {session.kind === 'background' && <span class="meta-item">background</span>}
        {session.kind === unrecognised && <span class="meta-item">unknown kind</span>}
        {session.lost && <span class="meta-item meta-lost">lost</span>}
        {assignment !== null && (
          <span class="meta-item meta-assignment">
            <InfoIcon />
            {assignment}
          </span>
        )}
      </span>
      {session.exited && (
        <button
          type="button"
          class="row-action"
          aria-label={`${action} ${sessionTitle(session)}`}
          data-session-action={session.id}
          data-action={action}
          onClick={() => onAction(session)}
        >
          {action}
        </button>
      )}
    </li>
  );
}
