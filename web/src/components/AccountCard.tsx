import type { ReadonlySignal } from '@preact/signals';
import { useId } from 'preact/hooks';
import type { AccountView, CreditSource, CreditsView, ValuePerPctView, WindowView } from '../api/types';
import {
  billedPerToken,
  creditsOf,
  fixedAlertPct,
  isCurrent,
  paceInWords,
  paceTone,
  planOf,
  usageTone,
  windowNote,
} from '../model/account';
import { formatPace, formatPct, formatUSD, formatUSDBrief, formatWhen, roundPace } from '../model/format';
import { Gauge } from './Gauge';
import { WarningIcon } from './Icons';
import { ModelSplit, rangeLegend, type Range } from './ModelsBar';

type AccountCardProps = {
  readonly account: AccountView;
  readonly now: ReadonlySignal<Date>;
  /** The period the card's model split covers, as the models bar shows. */
  readonly range: Range;
  /** The weekly usage, in percent, from which an account alerts. */
  readonly weeklyAlertPct: number;
};

/**
 * One account: who it is, and either its rate-limit windows or, for an
 * account billed per token, its spend, then its usage credits or its spend
 * limit when it has any. The windows count down against the page's clock
 * and drop out as soon as they reset.
 */
export function AccountCard({ account, now, range, weeklyAlertPct }: AccountCardProps) {
  const titleId = useId();
  const plan = planOf(account);
  const credits = creditsOf(account);
  return (
    <article class="panel account" aria-labelledby={titleId}>
      <header class="account-head">
        {/* Either is cut where the card is narrow; its title gives the whole of it. */}
        <div class="account-title">
          <h3 id={titleId} class="account-label beside-chip" title={account.label}>
            {account.label}
          </h3>
          {plan !== '' && (
            <span class="chip" title={plan}>
              {plan}
            </span>
          )}
        </div>
        {account.email !== '' && <p class="account-email">{account.email}</p>}
        {account.purpose !== '' && <p class="account-purpose">{account.purpose}</p>}
      </header>
      {billedPerToken(account) ? (
        <Spend account={account} ownerId={titleId} />
      ) : (
        <Windows account={account} ownerId={titleId} now={now.value} weeklyAlertPct={weeklyAlertPct} />
      )}
      {credits !== null && <Credits credits={credits} now={now.value} />}
      {account.valuePerPct !== null && <ValuePerPct value={account.valuePerPct} now={now.value} />}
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

type WindowsProps = {
  readonly account: AccountView;
  readonly ownerId: string;
  readonly now: Date;
  readonly weeklyAlertPct: number;
};

function Windows({ account, ownerId, now, weeklyAlertPct }: WindowsProps) {
  const reported = [
    { label: '5-hour', window: account.fiveHour, alertPct: fixedAlertPct },
    { label: 'Weekly', window: account.sevenDay, alertPct: weeklyAlertPct },
  ].filter((w): w is { label: string; window: WindowView; alertPct: number } => w.window !== null);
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
      {windows.map(({ label, window, alertPct }) => (
        <WindowGauge key={label} label={label} window={window} ownerId={ownerId} now={now} alertPct={alertPct} />
      ))}
    </>
  );
}

type WindowGaugeProps = {
  readonly label: string;
  readonly window: WindowView;
  readonly ownerId: string;
  readonly now: Date;
  readonly alertPct: number;
};

function WindowGauge({ label, window, ownerId, now, alertPct }: WindowGaugeProps) {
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
      tone={runsOut ? 'bad' : usageTone(window.usedPct, alertPct)}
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

// How fast a window is burning, as a multiple of the rate that would reach
// 100% at reset. A screen reader hears the tooltip's words in place of the
// figure and its × sign. The color goes by the figure shown.
function Pace({ pace }: { readonly pace: number }) {
  const rounded = roundPace(pace);
  const shown = formatPace(pace);
  const words = paceInWords(rounded, shown);
  return (
    <>
      <span class={`pace num tone-${paceTone(rounded)}`} aria-hidden="true" title={words}>
        ×{shown}
      </span>
      <span class="visually-hidden">{words}</span>
    </>
  );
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

// A subscription's usage credits, or a spend limit: what they come to, unless
// there is nothing to take figures from, and whether the account is on credits.
function Credits({ credits, now }: CreditsProps) {
  const why = noFigures[credits.source];
  return (
    <div class="credits">
      {why === null && <CreditFigures credits={credits} />}
      {credits.active && (
        <p class="credits-state">
          <span class="badge badge-warn">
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
      {estimate ? 'Credits ≈ ' : 'Spend limit '}
      <Amount usd={credits.spentUSD} /> of <Amount usd={credits.balanceUSD} /> used ·{' '}
      <Amount usd={credits.remainingUSD} /> left
    </p>
  );
}

function Amount({ usd }: { readonly usd: number }) {
  return <span class="num">{formatUSDBrief(usd)}</span>;
}

const valueTooltip =
  "Estimate: the list-price cost of this account's calls on this computer since then, " +
  'divided by the share of the weekly limit used since then. ' +
  'Use on claude.ai or another computer makes it read low.';

// What one percent of a subscription's own week is worth, as a list-price
// estimate. The time it reckons from follows it, unless that time is one the
// API cannot hold.
function ValuePerPct({ value, now }: { readonly value: ValuePerPctView; readonly now: Date }) {
  const since = value.since === null ? null : formatWhen(value.since, now);
  return (
    <p class="fine value-per-pct" title={valueTooltip}>
      API value ≈ <span class="num">{formatUSD(value.usd)}</span> per 1% (estimate)
      {since !== null && ` · since ${since}`}
    </p>
  );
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
          tone={usageTone((100 * account.spendTodayUSD) / budget, fixedAlertPct)}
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
