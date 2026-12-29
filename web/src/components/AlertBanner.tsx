import { useId } from 'preact/hooks';
import { unrecognised, type AlertKind, type AlertView, type SessionView } from '../api/types';
import { waitingAlert } from '../model/describe';
import { StateIcon } from './StateTag';
import { WarningIcon } from './Icons';

const kindLabels: Readonly<Record<AlertKind, string>> = {
  needs_you: 'Needs you',
  runs_out: 'Limit',
  credits_active: 'On credits',
  credits_low: 'Nearly spent',
  budget: 'Budget',
  weekly_threshold: 'Weekly limit',
  context_high: 'Context',
  unrecognised: 'Alert',
};

type AlertBannerProps = {
  readonly alerts: readonly AlertView[];
  readonly sessions: readonly SessionView[];
};

/**
 * The current alerts, in the server's order: the most urgent first. One of a
 * kind the page does not know is told in the server's words, and without any
 * there is nothing to tell.
 */
export function AlertBanner({ alerts, sessions }: AlertBannerProps) {
  const headingId = useId();
  const told = alerts.filter(({ kind, message }) => kind !== unrecognised || message !== '');
  if (told.length === 0) {
    return null;
  }
  return (
    <section class="alerts" aria-labelledby={headingId}>
      <h2 id={headingId} class="visually-hidden">
        Alerts
      </h2>
      <ul class="alert-list">
        {told.map((alert) => (
          <li key={keyOf(alert)} class={`alert alert-${alert.kind}`}>
            <span class="alert-kind">
              {alert.kind === 'needs_you' ? <StateIcon state="needs_you" /> : <WarningIcon />}
              {kindLabels[alert.kind]}
            </span>
            <span class="alert-message">{messageOf(alert, sessions)}</span>
          </li>
        ))}
      </ul>
    </section>
  );
}

// The server's words, which go to desktop notifications and the terminal too,
// leave out what a permission prompt is for. The page adds it.
function messageOf({ kind, session: id, message }: AlertView, sessions: readonly SessionView[]): string {
  const session = kind === 'needs_you' ? sessions.find((candidate) => candidate.id === id) : undefined;
  return session === undefined ? message : waitingAlert(session);
}

// An account or session has one alert of each kind. Alerts of kinds the page
// does not know share one kind here, so their words tell them apart.
function keyOf({ kind, dir, session, message }: AlertView): string {
  return [kind, dir, session, kind === unrecognised ? message : ''].join('\n');
}
