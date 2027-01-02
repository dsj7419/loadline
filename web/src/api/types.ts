// The dashboard's API: the JSON form of the server's tracker.View, field for
// field. Every list is an array, never null, and every time is UTC.

/**
 * What readView puts in place of a value that the lists below do not hold, as
 * a server newer than the page may send. It is part of each type, so that the
 * compiler has every place that shows one say something neutral for it.
 */
export const unrecognised = 'unrecognised';
export type Unrecognised = typeof unrecognised;

export const sessionStates = [
  'starting',
  'working',
  'needs_you',
  'idle',
  'compacting',
  'error',
  'parked',
  'ended',
] as const;
export type SessionState = (typeof sessionStates)[number] | Unrecognised;

export const sessionKinds = ['interactive', 'background'] as const;
export type SessionKind = (typeof sessionKinds)[number] | Unrecognised;

export const authKinds = ['unknown', 'subscription', 'api_key', 'third_party'] as const;
export type AuthKind = (typeof authKinds)[number] | Unrecognised;

export const alertKinds = [
  'needs_you',
  'runs_out',
  'credits_active',
  'credits_low',
  'budget',
  'weekly_threshold',
  'context_high',
] as const;
export type AlertKind = (typeof alertKinds)[number] | Unrecognised;

/**
 * Where an account's credit figures come from: worked out, or reported by its
 * spend limit. Unrecorded credits have no figures: the account is on credits,
 * but none are recorded for it and no spend limit was reported.
 */
export const creditSources = ['estimate', 'reported', 'unrecorded'] as const;
export type CreditSource = (typeof creditSources)[number] | Unrecognised;

declare const brand: unique symbol;

/**
 * An RFC 3339 time. The brand keeps plain strings out, so only a value that
 * isView has checked can be a Timestamp.
 */
export type Timestamp = string & { readonly [brand]: 'Timestamp' };

/** A whole number: a count, a token total or a pid. Branded like Timestamp. */
export type Int = number & { readonly [brand]: 'Int' };

/** What the server says of itself as each connection to it begins. */
export type ServerInfo = {
  readonly version: string;
  /** Left out by a server that is not a demo. */
  readonly demo?: boolean;
};

/** Everything the dashboard shows, as of generatedAt. */
export type View = {
  readonly generatedAt: Timestamp;
  readonly accounts: readonly AccountView[];
  readonly sessions: readonly SessionView[];
  /** Today's usage across all accounts. */
  readonly models: readonly ModelTotal[];
  /** Usage over the last seven local days that the history keeps, today included. */
  readonly modelsWeek: readonly ModelTotal[];
  readonly alerts: readonly AlertView[];
  readonly alertsAt: AlertsAtView;
  /**
   * Whether the server runs without its history, so that the totals count only
   * since it started. A server before 0.2.0 leaves it out.
   */
  readonly historyOff?: boolean;
};

/** The usage, in percent, from which an account's weekly limit and a session's context window alert. */
export type AlertsAtView = {
  readonly weeklyPct: number;
  readonly contextPct: number;
};

/** One account, its rate limits and its spend. */
export type AccountView = {
  readonly dir: string;
  readonly label: string;
  /** What the account is for, in the user's words, or empty. */
  readonly purpose: string;
  readonly email: string;
  readonly plan: string;
  readonly auth: AuthKind;
  /** Null when the account reports no such window, or it has reset since. */
  readonly fiveHour: WindowView | null;
  readonly sevenDay: WindowView | null;
  /** Spend today and over the last 7 and 30 local days that the history keeps. */
  readonly spendTodayUSD: number;
  readonly spendWeekUSD: number;
  readonly spendMonthUSD: number;
  /** The daily budget, or 0 for none. */
  readonly budgetUSD: number;
  /**
   * Null unless the account's spend limit was reported within the hour and
   * has not reset, or the account is a subscription, and usage credits were recorded for it or
   * it is on credits now.
   */
  readonly credits: CreditsView | null;
  /**
   * Null unless the account is a subscription, and enough of its current
   * weekly window has been used, since a first reading whose age is known, to
   * estimate from.
   */
  readonly valuePerPct: ValuePerPctView | null;
  readonly models: readonly ModelTotal[];
  readonly modelsWeek: readonly ModelTotal[];
};

/**
 * Where an account's usage credits stand, in US dollars. The amounts are zero,
 * and mean nothing, when the source is unrecorded.
 */
export type CreditsView = {
  readonly balanceUSD: number;
  readonly spentUSD: number;
  readonly remainingUSD: number;
  /** How many days back an estimate counts spend: the history the server keeps, up to 30. */
  readonly days: Int;
  /** When the account went on credits; null unless active. */
  readonly onCreditsSince: Timestamp | null;
  /** The account is at a plan limit and working on credits. */
  readonly active: boolean;
  readonly source: CreditSource;
};

/**
 * An estimate of what one percent of an account's own week is worth, in US
 * dollars at list prices: the list price of its calls between the reading of
 * the week at since and the latest one, over the percent used between them.
 * It reads low when the account is also used where Loadline does not see it.
 */
export type ValuePerPctView = {
  readonly usd: number;
  /** Null when the time is not one the API can hold. */
  readonly since: Timestamp | null;
};

/** One rate-limit window. */
export type WindowView = {
  readonly usedPct: number;
  /** Null when the reset time is unknown. */
  readonly resetsAt: Timestamp | null;
  readonly observedAt: Timestamp | null;
  /** Null while the trend is unknown. */
  readonly projection: ProjectionView | null;
  /**
   * How fast the usage has burned against the pace that reaches 100% at
   * reset: 1 is on that pace. Left out until an hour of the window has gone,
   * and while the reset time is unknown. Unrounded.
   */
  readonly pace?: number;
};

/** Where a window's usage is heading. */
export type ProjectionView = {
  readonly ratePerHour: number;
  readonly atReset: number;
  /** When usage reaches 100% at the current rate; null when it is not rising. */
  readonly eta: Timestamp | null;
  readonly runsOutBeforeReset: boolean;
};

/** One session. */
export type SessionView = {
  readonly id: string;
  /** The session's account directory; account is its label. */
  readonly dir: string;
  readonly account: string;
  readonly kind: SessionKind;
  readonly state: SessionState;
  readonly waitReason: string;
  /**
   * The tool that a session in needs_you asks its user about. Empty in any
   * other state, and in needs_you when the prompt named no tool, or one too
   * long to send, or when it isn't certain which prompt the user is asked.
   */
  readonly waitTool: string;
  /**
   * The short target of that prompt — what it is for, a file's name, a
   * program's or a web host — or empty when it has none. Set and cleared with
   * waitTool. The hook works it out from the tool's input, so it can hold
   * anything; it is cut to length already, and rendered as plain text.
   */
  readonly waitTarget: string;
  /**
   * When the newest wait of a session in needs_you began. Its alert has that
   * time as well, once the wait has lasted long enough to alert. Null in any
   * other state.
   */
  readonly waitSince: Timestamp | null;
  readonly name: string;
  readonly project: string;
  /**
   * The label of the account that the config assigns project to, and the
   * pattern that does so, as the user wrote it. Both are empty when project
   * belongs to none.
   */
  readonly assignedAccount: string;
  readonly assignedBy: string;
  /** The session runs in another account than the one project is assigned to. */
  readonly mismatch: boolean;
  /** 0 when the process is unknown or has exited. */
  readonly pid: Int;
  /** The session's process has gone, and it doesn't go on by itself in another. */
  readonly exited: boolean;
  readonly startedAt: Timestamp;
  readonly stateAt: Timestamp;
  /** The newest event about the session, a poll that only lists it included. */
  readonly lastSeenAt: Timestamp;
  /** When the session last did something itself. */
  readonly lastActivityAt: Timestamp;
  readonly subagents: Int;
  readonly model: string;
  readonly effort: string;
  readonly contextPct: number;
  /** Tokens left of the window that contextPct is of; 0 when it can't be told. */
  readonly contextLeft: Int;
  /** contextLeft is a rounded estimate. */
  readonly contextLeftEstimated: boolean;
  readonly costUSD: number;
  readonly cacheHitRatio: number;
  readonly linesAdded: Int;
  readonly linesRemoved: Int;
  /** The session's estimated fraction of its account's recent spend. */
  readonly share: number;
  readonly lost: boolean;
  /** The session that /clear ended to start this one, or empty. */
  readonly replaces: string;
  /** Usage over the session's whole life. */
  readonly models: readonly ModelTotal[];
  readonly timeline: readonly TransitionView[];
};

/** A session entering a state. */
export type TransitionView = {
  readonly at: Timestamp;
  readonly state: SessionState;
  readonly reason: string;
};

/** The usage of one model. */
export type ModelTotal = {
  readonly model: string;
  readonly input: Int;
  readonly output: Int;
  readonly cacheRead: Int;
  readonly cacheWrite: Int;
  readonly costUSD: number;
  readonly requests: Int;
};

/** Something the user should look at. Account alerts have an empty session. */
export type AlertView = {
  readonly kind: AlertKind;
  readonly dir: string;
  readonly session: string;
  /** The limit that a runs_out alert is about, and empty for others. */
  readonly window: string;
  readonly since: Timestamp;
  readonly message: string;
};
