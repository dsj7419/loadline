import type { ReadonlySignal } from '@preact/signals';
import { useId } from 'preact/hooks';
import { unrecognised, type AccountView, type CreditSource, type CreditsView, type WindowView } from '../api/types';
import { isCurrent, windowNote } from '../model/describe';
import { formatPace, formatPct, formatUSD, formatUSDBrief, formatWhen, paceCap, roundPace } from '../model/format';
import { Gauge, type Tone } from './Gauge';
import { WarningIcon } from './Icons';
import { ModelSplit, rangeLegend, type Range } from './ModelsBar';

type AccountCardProps = {
  readonly account: AccountView;
  readonly now: ReadonlySignal<Date>;
  /** The period the card's model split covers, as the models bar shows. */
  readonly range: Range;
};

/**
 * One account: who it is, and either its rate-limit windows or, for an
 * account billed per token, its spend, then, for a subscription, its usage
 * credits when it has any. The windows count down against the page's clock
 * and drop out as soon as they reset.
 */
export function AccountCard({ account, now, range }: AccountCardProps) {
  const titleId = useId();
  const plan = planOf(account);
  return (
    <article class="panel account" aria-labelledby={titleId}>
      <header class="account-head">
        <h3 id={titleId} class="account-label">
          {account.label}
        </h3>
        {plan !== '' && <span class="chip">{plan}</span>}
        {account.email !== '' && <p class="account-email">{account.email}</p>}
      </header>
      {billedPerToken(account) ? (
        <Spend account={account} ownerId={titleId} />
      ) : (
        <Windows account={account} ownerId={titleId} now={now.value} />
      )}
      {mayHaveCredits(account) && account.credits !== null && (
        <Credits credits={account.credits} now={now.value} />
      )}
      <div class="account-foot">
        <ModelSplit
          models={range === 'today' ? account.models : account.modelsWeek}
          label={rangeLegend(range, account.label)}
          compact
        />
      </div>
    </article>
  );
}

function billedPerToken(account: AccountView): boolean {
  return account.auth === 'api_key' || account.auth === 'third_party';
}

// Usage credits come with a subscription. An account that signs in a way the
// page does not know may be one, and hiding its credits would say it has none.
function mayHaveCredits(account: AccountView): boolean {
  return account.auth === 'subscription' || account.auth === unrecognised;
}

function planOf(account: AccountView): string {
  switch (account.auth) {
    case 'api_key':
      return 'API key';
    case 'third_party':
      return account.plan !== '' ? account.plan : 'Cloud provider';
    case unrecognised:
      return account.plan !== '' ? account.plan : 'Unknown sign-in';
    case 'subscription':
    case 'unknown':
      return account.plan;
  }
}

type WindowsProps = {
  readonly account: AccountView;
  readonly ownerId: string;
  readonly now: Date;
};

function Windows({ account, ownerId, now }: WindowsProps) {
  const reported = [
    { label: '5-hour', window: account.fiveHour },
    { label: 'Weekly', window: account.sevenDay },
  ].filter((w): w is { label: string; window: WindowView } => w.window !== null);
  if (reported.length === 0) {
    return <p class="empty">No rate limits reported yet.</p>;
  }
  // The server drops a window once a status line shows it has reset; until
  // then the page knows only that its figures are out of date.
  const windows = reported.filter(({ window }) => isCurrent(window, now));
  if (windows.length === 0) {
    return <p class="empty">Limits reset; waiting for new figures</p>;
  }
  return (
    <>
      {windows.map(({ label, window }) => (
        <WindowGauge key={label} label={label} window={window} ownerId={ownerId} now={now} />
      ))}
    </>
  );
}

type WindowGaugeProps = {
  readonly label: string;
  readonly window: WindowView;
  readonly ownerId: string;
  readonly now: Date;
};

function WindowGauge({ label, window, ownerId, now }: WindowGaugeProps) {
  const note = windowNote(window, now);
  const runsOut = note?.runsOut ?? false;
  return (
    <Gauge
      label={label}
      ownerId={ownerId}
      value={window.usedPct}
      reading={formatPct(window.usedPct)}
      spoken={`${formatPct(window.usedPct)} used`}
      heading={window.projection?.atReset ?? null}
      tone={runsOut ? 'bad' : usageTone(window.usedPct)}
    >
      {note !== null && (
        <p class={runsOut ? 'note note-bad' : 'note'}>
          {runsOut && <WarningIcon />}
          {note.text}
        </p>
      )}
      {window.pace !== undefined && <Pace pace={window.pace} />}
    </Gauge>
  );
}

// How fast a window is burning, as a multiplier of the pace that reaches 100%
// at reset. A screen reader hears it in words rather than as a × sign, and
// the tooltip, on the figure itself, is not read out a second time. The
// colour and the words both go by the figure shown.
function Pace({ pace }: { readonly pace: number }) {
  const rounded = roundPace(pace);
  const shown = formatPace(pace);
  const spoken = rounded > paceCap ? `more than ${paceCap}` : shown;
  return (
    <>
      <span class={`pace num tone-${paceTone(rounded)}`} aria-hidden="true" title={paceTooltip(rounded, shown)}>
        ×{shown}
      </span>
      <span class="visually-hidden">Pace {spoken} times the rate that reaches 100% at reset</span>
    </>
  );
}

// The tooltip says a pace above ×1.0 is faster than the one that reaches 100%
// at reset, and one below it a fraction of that pace.
function paceTooltip(rounded: number, shown: string): string {
  const target = 'the pace that reaches 100% at reset.';
  if (rounded > paceCap) {
    return `Burning more than ${paceCap}× faster than ${target}`;
  }
  if (rounded > 1) {
    return `Burning ${shown}× faster than ${target}`;
  }
  return rounded === 1 ? `Burning at ${target}` : `Burning at ${shown}× ${target}`;
}

// A pace of 1 uses the window up just as it resets. Near it is worth
// watching; well past it, the limit comes first. It is judged as shown, so
// two equal figures never differ in colour.
function paceTone(shown: number): Tone {
  if (shown > 1.2) {
    return 'bad';
  }
  return shown >= 0.9 ? 'warn' : 'ok';
}

function usageTone(pct: number): Tone {
  if (pct >= 90) {
    return 'bad';
  }
  return pct >= 75 ? 'warn' : 'ok';
}

type CreditsProps = {
  readonly credits: CreditsView;
  readonly now: Date;
};

// Why the page shows no figures for credits from a source, or null when it
// shows them. Those from a source it does not know may mean nothing, as those
// of unrecorded credits do.
const noFigures: Readonly<Record<CreditSource, string | null>> = {
  estimate: null,
  reported: null,
  unrecorded: 'No credits are recorded for this account in config.json, so their spend is not estimated.',
  unrecognised: 'This page does not know where the figures for these credits come from, so it leaves them out.',
};

// A subscription's usage credits: what they come to, unless there is nothing
// to take figures from, and whether the account is on them.
function Credits({ credits, now }: CreditsProps) {
  const why = noFigures[credits.source];
  return (
    <div class="credits">
      {why === null && <CreditFigures credits={credits} />}
      {credits.active && (
        <p class="credits-state">
          <span class="badge badge-bad">
            <WarningIcon />
            On credits
          </span>
          {credits.onCreditsSince !== null && ` since ${formatWhen(credits.onCreditsSince, now)}`}
        </p>
      )}
      {why !== null && <p class="fine credits-no-figures">{why}</p>}
    </div>
  );
}

// What the credits come to. Worked-out figures are marked as estimates, and
// say what they are made from; a reported spend limit's are shown as they are.
function CreditFigures({ credits }: { readonly credits: CreditsView }) {
  const estimate = credits.source === 'estimate';
  const days = credits.days === 1 ? '1 day' : `${credits.days} days`;
  return (
    <p
      class="credits-figures"
      title={estimate ? `Estimated from the last ${days} of usage` : 'As the spend limit reports them'}
    >
      Credits {estimate ? '≈ ' : ''}
      <Amount usd={credits.spentUSD} /> of <Amount usd={credits.balanceUSD} /> used ·{' '}
      <Amount usd={credits.remainingUSD} /> left
    </p>
  );
}

function Amount({ usd }: { readonly usd: number }) {
  return <span class="num">{formatUSDBrief(usd)}</span>;
}

type SpendProps = {
  readonly account: AccountView;
  readonly ownerId: string;
};

// What an account billed per token has spent, which Claude Code estimates at
// list price.
function Spend({ account, ownerId }: SpendProps) {
  const budget = account.budgetUSD;
  const spent = formatUSD(account.spendTodayUSD);
  return (
    <>
      {budget > 0 ? (
        <Gauge
          label="Spent today"
          ownerId={ownerId}
          value={(100 * account.spendTodayUSD) / budget}
          reading={spent}
          spoken={`${spent} of ${formatUSD(budget)}`}
          tone={usageTone((100 * account.spendTodayUSD) / budget)}
        >
          <p class="note">of {formatUSD(budget)} daily budget</p>
        </Gauge>
      ) : (
        <p class="figure">
          <span class="figure-label">Spent today</span>
          <span class="figure-value num">{spent}</span>
        </p>
      )}
      <dl class="periods">
        <div>
          <dt>7 days</dt>
          <dd class="num">{formatUSD(account.spendWeekUSD)}</dd>
        </div>
        <div>
          <dt>30 days</dt>
          <dd class="num">{formatUSD(account.spendMonthUSD)}</dd>
        </div>
      </dl>
      <p class="fine">All figures estimated at list price</p>
    </>
  );
}
