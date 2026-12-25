import { usageTone } from '../model/account';
import { contextLeftText } from '../model/describe';
import { formatPct } from '../model/format';

type ContextBarProps = {
  readonly pct: number;
  /** Tokens left in the window; 0 when its size is unknown. */
  readonly left: number;
  /** The percentage from which the session alerts. */
  readonly alertPct: number;
};

/** How full a session's context window is: a short bar, the percentage and the tokens left. */
export function ContextBar({ pct, left, alertPct }: ContextBarProps) {
  const filled = Number.isFinite(pct) ? Math.min(100, Math.max(0, pct)) : 0;
  const leftText = contextLeftText(left);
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
