import type { ReadonlySignal } from '@preact/signals';
import { useId } from 'preact/hooks';
import type { AccountView } from '../api/types';
import { AccountCard } from './AccountCard';
import type { Range } from './ModelsBar';

type AccountsProps = {
  readonly accounts: readonly AccountView[];
  readonly now: ReadonlySignal<Date>;
  readonly range: Range;
  readonly weeklyAlertPct: number;
};

/** The accounts, a card for each. */
export function Accounts({ accounts, now, range, weeklyAlertPct }: AccountsProps) {
  const headingId = useId();
  return (
    <section class="accounts" aria-labelledby={headingId}>
      <div class="section-head">
        <h2 id={headingId}>Accounts</h2>
      </div>
      {accounts.length === 0 ? (
        <p class="empty">No accounts yet. They appear once a Claude Code session reports in.</p>
      ) : (
        <div class="account-grid">
          {accounts.map((account) => (
            <AccountCard key={account.dir} account={account} now={now} range={range} weeklyAlertPct={weeklyAlertPct} />
          ))}
        </div>
      )}
    </section>
  );
}
