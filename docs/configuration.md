# Configuration

Loadline works without a config file. Create one to change a default, to name your accounts, or to
say which folders belong to them.

## Where the file is

| System | Config file |
| --- | --- |
| Windows | `%APPDATA%\loadline\config.json` |
| macOS | `~/Library/Application Support/loadline/config.json` |
| Linux | `$XDG_CONFIG_HOME/loadline/config.json`, by default `~/.config/loadline/config.json` |

With [`LOADLINE_HOME`](how-it-works.md#move-it) set, the file is `config.json` in that folder.

It is JSON, and holds only the keys you want to change:

```json
{
  "browser": "brave",
  "alerts": { "weeklyPct": 80 },
  "accounts": [
    { "configDir": "~/.claude", "label": "Main", "purpose": "Personal projects" },
    { "configDir": "~/.claude-work", "label": "Work", "purpose": "Client work" }
  ],
  "projects": [
    { "path": "~/clients", "account": "Work" }
  ]
}
```

**When a change counts.** `loadline start` reads the file each time. The server reads it when it
starts: run `loadline stop`, and the next session, or `loadline open`, starts it again. After a
change of `port`, run `loadline install` instead.

**When the file has an error.** An unknown key and a value out of range are errors, and
`loadline doctor` names the first one. Until you correct it:

- The server doesn't start, `loadline install` changes nothing, and `status` and `token rotate` fail.
  `loadline stop` needs `--port`.
- `loadline start` runs nothing if the error is in `accounts` or `projects`, or if the file isn't
  valid JSON. For an error elsewhere it prints a warning and goes on.
- Hooks and status lines go on with the file's `port`, and with the defaults for the rest. If the
  file isn't valid JSON, or names no valid port, they look for the server on port 8289.

## Server

| Key | Default | Meaning |
| --- | --- | --- |
| `port` | `8289` | The port of the dashboard on `127.0.0.1`, from 1024 to 65535. See [below](#port). |
| `idleExitMinutes` | `30` | How long the server stays when no session is live. `0` keeps it running. |
| `retentionDays` | `30` | How many days of history the server keeps, at least 1. The totals on the dashboard go back no further. |
| `claudePath` | `""` | Which `claude` to run. See [below](#claudepath). |

### port

Run `loadline install` after you change it. Install writes the new port into Claude Code's settings
and moves a running server to it. If something else answers on the new port, it leaves both running
and says what to do. It doesn't move a server that you started with `loadline serve --port`: stop
that one with `loadline stop --port` and its port.

### claudePath

An absolute path, or a name to look up on `PATH`. Empty means `claude`. Any other path, such as
`bin/claude`, is refused.

Loadline also refuses a `claude` that it finds only through the folder it runs in: in that folder
itself, or behind a `PATH` entry that is not a full path. On Windows it refuses a batch file, such
as npm's `claude.cmd`, with `&`, `^` or `%` in its path, or with `\\?\` in front of it. The message
says what to write instead, such as the full path of `claude.exe`.

## Dashboard

| Key | Default | Meaning |
| --- | --- | --- |
| `openOnStart` | `once_per_login` | When a starting server opens the dashboard: `once_per_login`, `always` or `never`. `once_per_login` means the first start after the computer boots, and not each sign-in. |
| `browser` | `auto` | Which browser opens it. See [below](#browser). |
| `appWindow` | `true` | Opens it in a window without tabs or an address bar, in browsers that can. |
| `browserProfile` | `dedicated` | Whether that window has a browser profile of its own. See [below](#browserprofile). |

### browser

- `auto` is your system's default browser.
- `brave`, `chrome`, `edge` or `firefox` is that browser. If it is not installed, the default
  browser opens.
- An absolute path is a browser's program, or a batch file (`.cmd` or `.bat`) that starts one.

Loadline takes a path for a Chromium browser's, unless it is Firefox's. `appWindow` works in
Chromium browsers only; Firefox and `auto` ignore it.

A batch file always opens the dashboard in your normal profile. On Windows, one with a character
such as `&` or `%` in its path is refused: move it, or name the browser's program instead.

### browserProfile

`dedicated` opens the app window in a [profile of its
own](how-it-works.md#the-dashboards-browser-profile), which shares nothing with your browsing and
runs without your extensions. `default` opens it in your normal profile.

These always use your normal profile: a tab, Firefox, `auto`, and a batch file. So does a browser
installed with Snap, where Snap keeps it out of Loadline's data directory, as it does by default;
`loadline open` says so then. Ubuntu's `/usr/bin/chromium-browser` is a script that starts one: set
`browser` to `/snap/bin/chromium`.

## Alerts

| Key | Default | Alerts when |
| --- | --- | --- |
| `alerts.weeklyPct` | `90` | an account has used this percentage of its weekly limit |
| `alerts.contextPct` | `85` | a session's context is this full, in percent |
| `alerts.needsYouSeconds` | `20` | a session has waited for you this long, at least 1 |

The dashboard also alerts when an account has reached a limit or is on pace to reach one before the
reset, when it goes on with usage credits, when it has spent 80% of them, and when it has spent its
`dailyBudgetUSD`.

Alerts stand at the top of the dashboard. **Notifications** there turns on desktop notifications as
well, which are off at first. They come while the dashboard is open, and for three kinds of alert: a
session waits for you, an account has reached a limit or is on pace to, and an account goes on with
usage credits.

## accounts

One entry for each Claude Code config folder that you want to name or describe:

| Key | Meaning |
| --- | --- |
| `configDir` | The folder: absolute, or starting with `~/`. Required. `~/.claude` is the main account's. |
| `label` | The name shown for the account, up to 32 characters. Without one, it is the part of the account's email before the `@`. |
| `purpose` | What the account is for, up to 40 characters. The dashboard shows it. |
| `plan` | A plan name to show instead of the one that Claude Code reports, up to 32 characters. Claude Code may report an old name. |
| `dailyBudgetUSD` | A daily budget for an account that [pays per token](accounts.md#api-key-spend). |
| `credits` | The [usage credits](accounts.md#usage-credits) that you bought: a list of `usd` and `addedAt`. |

A `label` or a `purpose` with a line break or a hidden character, such as a zero-width space, is an
error.

Accounts that aren't listed show up too, with their first session. `loadline accounts add` writes
the entry of the account that it makes.

## projects

Says which folders belong to which account. `loadline start` goes by it, and the dashboard marks a
session that runs on another account than its folder's.

| Key | Meaning |
| --- | --- |
| `path` | The folder: absolute, or starting with `~/`. Every folder below it belongs to it too. |
| `account` | The `label` of an entry in `accounts`, in any letter case. |

**Each account named here has to be listed in `accounts` with a label, the main one too.** Otherwise
the file has an error, and `loadline start` runs nothing in any folder. For the main account, add
`{ "configDir": "~/.claude", "label": "Main" }`.

A `path` can have wildcards:

| Wildcard | Stands for | Example |
| --- | --- | --- |
| `*` | any characters within one folder name | `~/work/acme-*` |
| `?` | one character | `~/work/v?` |
| `**` | any number of folders, none included | `~/**/client-work` |

When several entries match, the one with the most characters that are no wildcards wins, so
`~/clients/acme` wins over `~/clients`. Of two that are equal in that, the first one wins. On
Windows, letter case doesn't matter, and `/` and `\` are the same; in JSON, write `/`, or `\\`. A
path can't hold `.` or `..`, and no two entries can have the same path.

On the way to a folder there may be a link. `loadline start` goes by where the folder really is
first, and then by the path you went there by.
