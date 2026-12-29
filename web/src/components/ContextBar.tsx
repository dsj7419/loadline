import type { SessionView } from '../api/types';
import { usageTone } from '../model/account';
import { contextLeftText } from '../model/describe';
import { formatPct } from '../model/format';

type ContextBarProps = {
  readonly session: SessionView;
  /** The percentage from which the session alerts. */
  readonly alertPct: number;
};

/** How full a session's context is: a short bar, the percentage and the tokens left. */
export function ContextBar({ session, alertPct }: ContextBarProps) {
  const pct = session.contextPct;
  const filled = Number.isFinite(pct) ? Math.min(100, Math.max(0, pct)) : 0;
  const leftText = contextLeftText(session);
  return (
    <span class={`ctx tone-${usageTone(pct, alertPct)}`}>
      <span class="ctx-label" aria-hidden="true">
        ctx
      </span>
      <span class="visually-hidden">Context</span>
      <span class="ctx-track" aria-hidden="true">
        <span class="ctx-fill" style={{ width: `${filled}%` }} />
      </span>
      <span class="ctx-text num">
        {formatPct(pct)}
        {leftText !== null && <span class="ctx-left"> {leftText}</span>}
      </span>
    </span>
  );
}
