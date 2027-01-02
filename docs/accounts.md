# Accounts

A Claude Code account is a config folder with its own sign-in. The main account's is `~/.claude`.
Loadline tells accounts apart by that folder, and shows a card for each. This page is about working
with more than one, each for a purpose of its own, and about what the cards say of [API-key
spend](#api-key-spend) and [usage credits](#usage-credits).

## Add an account

```sh
loadline accounts add work --purpose "Client work"
```

This sets up `~/.claude-work` as an account that signs in for itself and shares the main account's
files. It lists every step and asks first; `--dry-run` only lists them. You need a main account: run
`claude` once before you add another. If the installed Loadline is another version than the one you
typed, the command changes nothing and asks you to run `loadline install` first.

| Shared with the main account | The account's own |
| --- | --- |
| skills, agents, commands, rules, plugins | the sign-in |
| `settings.json`, when you start it as described below | its own `settings.json`, which alone counts for any other start |
| `CLAUDE.md`, which imports the main one | what you add to its `CLAUDE.md` |
| transcripts, prompt history, and the file history that `/rewind` uses | MCP servers, copied once |

Transcripts and history are shared because they belong to your projects. A project keeps them when
you assign it to another account.

**On an added account, the shared settings win over a project's.** It gets them through
`--settings`, which Claude Code ranks above a project's own settings. On the main account, the
project's win. So where a project asks for plan mode and your settings for another
`permissions.defaultMode`, the main account starts in plan mode and the added one doesn't. Lists of
permission rules merge on both.

The command also does this:

- **It writes launchers,** if Claude Code's native install is in `~/.local/bin`. `claude-work` then
  starts Claude Code on the account from any folder. On Windows there is one for Command Prompt and
  PowerShell and one for Git Bash.
- **It copies your MCP servers,** the ones you added for every project. The keys and tokens in a
  server's definition are copied with it, and `claude` keeps them in `~/.claude-work/.claude.json`.
  Sign-ins are not copied: if a server asks for one, run `/mcp` in the account. `--no-mcp` leaves
  the servers out.
- **It adds the account to `config.json`,** with its label and its purpose.

**What is there stays.** If something that Loadline did not make is in the way, the command names it
and changes nothing. A prompt history that the account already has gets another name beside the
shared one. Run the command again to finish a setup that stopped, or to put back what is missing.
Close the account's sessions first.

**Transcripts are kept as long as the main account keeps them.** Claude Code deletes transcripts
that are older than `cleanupPeriodDays`, and an account that shares them would delete the main one's
too. So an account with a shorter time gets the main account's number in its own `settings.json`,
with a backup beside it. To keep transcripts longer, raise the number in `~/.claude/settings.json`.
A higher number in the other account's own settings keeps nothing longer.

**A sign-in in the shared settings is shared too.** If `~/.claude/settings.json` holds an API key or
switches on a cloud provider, every account uses that, and not its own sign-in. `accounts add` and
`loadline doctor` warn about it.

## Say which folders belong to it

`accounts add` doesn't assign folders. Do that in
[`config.json`](configuration.md#where-the-file-is), under `projects`:

```json
{
  "accounts": [
    { "configDir": "~/.claude", "label": "Main", "purpose": "Personal projects" },
    { "configDir": "~/.claude-work", "label": "Work", "purpose": "Client work" }
  ],
  "projects": [
    { "path": "~/clients", "account": "Work" },
    { "path": "~/personal", "account": "Main" }
  ]
}
```

`accounts add` lists only the account that it makes. **Add the main account yourself.** Without an
entry it has no label, so `projects` can't name it, and Loadline refuses a file that tries.
[projects](configuration.md#projects) describes wildcards, and which entry wins.

`loadline accounts list` shows the result:

```text
ACCOUNT  PURPOSE            FOLDER          SHARING  PROJECTS
Main     Personal projects  ~/.claude       main     1
Work     Client work        ~/.claude-work  shared   1
```

`SHARING` is `shared` when the account shares everything in the table above, `incomplete` when some
of it is missing, and `own files` when it shares nothing. `no folder` means that `configDir` leads
nowhere, and `unknown` that Loadline can't look at it. This is about the folder only: an account
with `own files` can still [run with the main account's settings](#accounts-you-set-up-yourself).

## Start Claude Code on the right account

```sh
loadline start
```

runs `claude` on the account that the current folder belongs to, and says which one:

```text
loadline: account Work (Client work)
```

Sign in the first time. Whatever you type after `start` goes to `claude`.

### How loadline start chooses

1. If the variable `LOADLINE_ACCOUNT` holds an account's label, it is that account. Letter case
   doesn't matter.
2. Otherwise it is the account whose entry in `projects` matches the folder.
3. Otherwise no account is chosen. Claude Code runs as it would without Loadline, and Loadline says
   nothing.

Nothing else counts. Loadline doesn't look at how much of its limits an account has used, and it
suggests no account. A project whose account has reached a limit waits for the reset, or goes on
with that account's own usage credits.

When Loadline can't be sure which account you mean, it runs nothing and says what to correct. That
is so, for example, when `LOADLINE_ACCOUNT` names no account, when `accounts` or `projects` has an
error, and when the account's folder is missing.

To choose an account for one start, whatever the folder:

```sh
# bash, zsh
LOADLINE_ACCOUNT=Work loadline start
```

```powershell
# PowerShell: the variable stays set until you remove it
$env:LOADLINE_ACCOUNT = 'Work'
loadline start
Remove-Item Env:LOADLINE_ACCOUNT
```

### What it changes for claude

- It sets `CLAUDE_CONFIG_DIR` to the account's folder. For the main account, it removes that
  variable.
- For every account but the main one, it adds `--settings ~/.claude/settings.json`, with the full
  path. That is how the accounts share settings, Loadline's hooks and status line included.
- It takes `LOADLINE_ACCOUNT` out, and counts its own starts in `LOADLINE_STARTS`, to notice a
  `claude` that leads back to `loadline start`.

Everything else in your environment reaches `claude` as it is. If `ANTHROPIC_API_KEY` is set in your
shell, for example, Claude Code finds it on every account.

If you give `--settings` yourself, Claude Code uses yours and not the shared file. Loadline says so,
because the permission rules and hooks in the shared file don't apply then.

### Type claude as before

In bash and zsh, a function named `claude` can call `loadline start` for you. It is off until you
add it. Put this line into your shell's profile, below the line that puts Loadline on your `PATH`:

```sh
# ~/.bashrc
eval "$(loadline shell-init bash)"
```

```sh
# ~/.zshrc
eval "$(loadline shell-init zsh)"
```

`claude` then goes by the folder in every new terminal. To run it without Loadline once, type
`command claude`. To stop, delete the line. Loadline never edits your profile.

If Loadline is removed while the function is still loaded, the function says so and runs `claude`
itself. An alias named `claude` can go past the function; you get a warning when that may be so.

In PowerShell, type `loadline start`.

## What the dashboard shows

- **The purpose** stands on the account's card.
- **A session on another account than its folder's** carries a note, such as
  `runs on API; project assigned to Work`. Its details name the entry in `projects`. The note is
  there to tell you; Loadline changes nothing about the session.
- **The API value of 1% of the weekly limit,** on a subscription's card:
  `API value ≈ $1.83 per 1% (estimate)`. It is the list price of the account's calls on this
  computer, divided by the share of the weekly limit that was used meanwhile. It appears once the
  weekly usage has risen by 5 percentage points. Use on claude.ai or on another computer makes it
  read low. With `retentionDays` below 7 there is none, as it takes a week of history.

## Remove an account

```sh
loadline accounts remove work
```

First give the account's folders to another account in `projects`, or delete those entries: the
command refuses while an entry names the account. Close the account's sessions, too.

It takes out the links to the main account, the launchers that it wrote, and the entry in
`config.json`. No file of yours is deleted. `~/.claude-work` stays, with the account's sign-in and
the keys of its MCP servers. A launcher that you changed stays as well.

The command says whether links still connect `~/.claude` or another account in `config.json` with
that folder, and which links lead out of it. Remove those before you delete the folder: some
programs that delete a folder also delete what the links in it lead to. The command doesn't look for
settings or a `CLAUDE.md` of these accounts that name a file in the folder. If one does, change it
first.

**The account's card stays for a while.** Loadline keeps the account's history as long as any other.
When nothing of it is left, the server's next start [forgets the
account](how-it-works.md#what-loadline-keeps).

If you mean to delete the folder, sign out of Claude Code in it first, with `/logout`. Do that
before `accounts remove`, while you can still start the account.

## Accounts you set up yourself

Loadline also shows accounts that it did not make. It learns of a config folder from the first
session there, or from an entry in `accounts`.

Each config folder has its own `settings.json`. Install Loadline into each one:

```sh
loadline install --config-dir ~/.claude --config-dir ~/.claude-other
```

**Such an account can still run with the main account's settings.** `loadline start` adds them to
every account that it chooses, except the main one. So does a launcher of your own that passes
`--settings ~/.claude/settings.json`. Don't install into an account that is always started like
that, nor into one made with `loadline accounts add`: the main account's settings have Loadline's
hooks already. A second copy adds nothing, and `loadline uninstall` leaves it behind unless you name
the folder.

**To keep its settings apart,** start `claude` yourself with `CLAUDE_CONFIG_DIR` set to the folder,
or give `loadline start` the full path of the account's own `settings.json` with `--settings`. In
bash and zsh, type `command claude` if [your `claude` calls `loadline
start`](#type-claude-as-before). The main account's hooks don't run there, so install Loadline into
such an account, as above.

**Such an account can miss your instructions.** From Claude Code 2.1.347 on, an account with a
folder of its own no longer reads `~/.claude/CLAUDE.md` and `~/.claude/rules` by itself. If the
folder's name has the form `~/.claude-NAME`, `loadline accounts add` with that name shows what is
missing, and adds it.

**One folder is one account.** When Claude Code reaches a config folder by two paths, a link and the
folder's own for example, the dashboard shows one account. Its path is the one that `accounts` lists,
or else `~/.claude`, or else the one that Loadline met first. Two entries in `accounts` that lead to
one folder stay two accounts; `loadline doctor` warns about them. On macOS each path is an account of
its own, since Claude Code can keep a sign-in for each path there.

## API-key spend

For an account that pays per token, with an API key or through a cloud provider such as Amazon
Bedrock or Google Cloud, the card shows what it spent today, in the last 7 days and in the last 30
days, as far as `retentionDays` goes back. That is the sum of the costs that Claude Code reports with
each request: an estimate at list price, not your bill.

Set `dailyBudgetUSD` on the account in `config.json` to see the day's spend against a budget, and to
get an alert when it is reached.

A session's share of its account's last hour is an estimate too, since Anthropic doesn't publish how
plan usage is counted.

## Usage credits

A subscription account that has reached a plan limit can go on with usage credits that you buy for
it. Claude Code reports no balance, so Loadline estimates what is spent. Record each purchase in
`config.json`:

```json
{
  "accounts": [
    {
      "configDir": "~/.claude",
      "label": "Main",
      "credits": [{ "usd": 20, "addedAt": "2026-11-21T12:00:00-08:00" }]
    }
  ]
}
```

`addedAt` is a time with its offset from UTC, in the form shown. The card then says, for example,
`Credits ≈ $6.40 of $20 used · $13.60 left`.

- **How it counts:** the list price of each call that began while the 5-hour or weekly limit was at
  100%, from the first purchase on. It covers the last 30 days, or the last `retentionDays` if that
  is shorter; the tooltip says how many. After a restart it can differ a little for calls within the
  minute in which a limit was reached or reset.
- **The On credits badge** shows whenever a subscription account at a limit goes on making calls,
  even if you recorded no credits. The checks that Claude Code makes by itself as it starts, and
  replies that broke off, don't bring it up, though what they cost is counted.
- **Fast mode** draws on usage credits even while the plan has room. Loadline doesn't count that.
- **Alerts** come when an account starts to use credits, and when it has spent 80% of them.

### Spend limit

Behind a Claude apps gateway, Claude Code reports a spend limit with its own figures. The card then
shows those, however the account signs in: `Spend limit $12.50 of $50 used · $37.50 left`. They take
the place of an estimate until the limit resets, or an hour has passed without a report. An alert
comes at 80%.
