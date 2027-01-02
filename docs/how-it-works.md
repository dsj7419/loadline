# How it works

Loadline is one program with three parts: small helpers that Claude Code runs, a server on
`127.0.0.1`, and the dashboard that the server shows in your browser. This page says what they read,
what they keep, and what install changes.

## What Loadline reads

Four feeds from Claude Code tell the server about your sessions:

1. **The status line.** Each session's status line runs `loadline tap`. It passes the input on to
   your own status line, and sends the server the fields that Loadline uses: the session's ID and
   name, its folder and project folder, model and effort, context use, cost, time spent in API
   calls, lines changed, prompt cache, and the account's limits.
2. **Hooks.** They tell when a session starts or ends, takes a prompt, stops, fails, asks for a
   permission or an answer, runs a subagent, or compacts its context.
3. **OpenTelemetry.** Claude Code's `claude_code.api_request` events give the session's ID, the
   account's email, and the time, model, tokens, cost and duration of each API request, what it was
   for, and whether its reply broke off. The server ignores every other event.
4. **`claude agents --json --all`.** The server runs it for each account every 5 seconds while a
   session is live, every 30 seconds otherwise, and half a second after a hook. It reads each
   session's ID, name, kind, folder, process ID, start and state, and what it waits for. This
   decides which state a session is in; hooks change the state between two answers. It also finds
   sessions from before the install, and background sessions. An account that is slow to answer
   doesn't hold up the others.

The server also runs `claude auth status --json` for each account when it first sees it and every 6
hours after that, for how the account signs in, and its email, organization and plan.

### What a hook passes on

Claude Code hands a hook the whole event. For a prompt, that includes the prompt's text. The hook
passes on these fields and drops everything else before it sends anything: `session_id`,
`hook_event_name`, `source`, `reason`, `notification_type`, `tool_name`, `agent_id`, `agent_type`,
`permission_mode` and `cwd`. With each event, from a hook or a status line, go the time, an ID of
the event, the account's config folder, and Claude Code's process ID.

For a permission request it adds a short form of what the request is about: a file's name and the
folder it is in, a command's program name, or a web address's host. The server keeps that in memory
while the session waits, and shows it. It is never written to disk.

Loadline never turns on Claude Code's logging of content (`OTEL_LOG_USER_PROMPTS`,
`OTEL_LOG_TOOL_DETAILS`, `OTEL_LOG_TOOL_CONTENT`, `OTEL_LOG_RAW_API_BODIES`).

### Files that belong to Claude Code

- `settings.json`: install, uninstall, `token rotate` and `doctor` read it, and the first three edit
  it. `accounts add` reads the main account's, and can set `cleanupPeriodDays` in the new account's.
- `.claude.json`: only `accounts add` reads it. It takes the MCP servers from the main account's,
  and looks in the new account's for the ones that are there. It keeps nothing else, and writes
  neither file. With `--no-mcp` it reads neither.
- `CLAUDE.md`: `accounts add` and `accounts list` look whether the other account's file imports the
  main account's. `accounts add` makes one where there is none.
- Transcripts and sign-ins: never read.

## What Loadline keeps

The server keeps these in the data directory for `retentionDays`, 30 by default:

- accounts, with their config folder, name, email, organization, plan, way of signing in, last limits
  with the time of the response that each came with and since when each has been on pace to be
  reached, and last reported spend limit
- sessions, with their ID, kind, process ID, project folder, model, effort, context use, cost, lines
  changed, prompt cache, running subagents and times, and each change of state with its reason, such
  as `permission prompt`
- for each process of a session, its ID, the API time and the limits it last reported, and when it
  last had a response
- readings of the accounts' limits
- tokens and costs for each minute, by account, session and model
- for each account with a weekly limit, two readings of one week's usage and the list price of the
  calls since the first, for the value of 1%. These stay until `retentionDays` after that week's
  reset.

**A session that was left open stays** until Loadline has found out what became of it, however long no
server ran. Every session that is kept has at least its last change of state.

**An account goes with its history.** When the server starts and nothing else is kept of an account,
it forgets the account, and the card goes too. `~/.claude` and the accounts listed in `config.json`
keep theirs. An account that you use again is back at once.

**When the history can't be opened or read,** the server runs without one. The page then says [that
the history is off](troubleshooting.md#the-history-is-off).

What the server deletes is also overwritten in the files, once the server has stopped. After a
server that was ended hard, that is when the next one has stopped. Now and then a copy stays in an
unused part of `loadline.db` until that space is used again. This says nothing of the disk itself,
or of backups.

To delete the whole history at once, close your Claude Code sessions, run `loadline stop`, and delete
`loadline.db` and the files beside it whose names begin with `loadline.db-`.

**A session's name is not kept.** Claude Code makes one from your first prompt, unless you name the
session yourself, as with `claude --name <name>`. The dashboard, `loadline status` and desktop
notifications show it, and the server holds it in memory alone. After a restart of the server, a
session has no name until Claude Code reports it again.

## What Loadline starts

Loadline connects to nothing but its own server. It starts these programs:

- itself, as `loadline serve`, when no server is running;
- `claude`: the one you asked for with `loadline start`, and in the background
  `claude agents --json --all`, `claude auth status --json`, `claude --version`, and
  `claude mcp add-json` for `accounts add`;
- your browser. With `browser` set to `auto` that is the system's opener: `rundll32` on Windows,
  `open` on macOS, `xdg-open` on Linux;
- your own status-line command, in the case that [the table below](#status-line) shows.

The server, the `claude` it runs in the background and the browser don't get the variables of the
session whose hook started the server: every `ANTHROPIC_*`, `CLAUDE_*`, `CLAUDECODE*` and `OTEL_*`
is left out, except `CLAUDE_CODE_GIT_BASH_PATH`. So one account's API key doesn't reach another
account's `claude`. They keep the rest of your environment.

Your status-line command gets its session's whole environment, as it does without Loadline. So does
the `claude` that you start with `loadline start`;
[Accounts](accounts.md#what-it-changes-for-claude) lists the few variables that change.

## The server

When a session starts, its hook starts the server if none is running, in the background and without
a window. A status line that can't reach the server starts it too. Each user of the computer has one
server, on one port. A second user needs another [`port`](configuration.md#port).

The server ends `idleExitMinutes` after the last live session. A background session without a
process doesn't keep it running, not even one that waits for you: when the session goes on, its
hooks start the server again.

While no server runs, the hooks write their events to a folder in the data directory. The next
server reads its history first, then those events, and then asks Claude Code which sessions have
ended meanwhile.

### The token

Everything that reports to the server carries a secret, the token: 32 random bytes in the file
`token` in the data directory. `loadline stop` needs it too. Install also writes it into
`settings.json`, for Claude Code's telemetry, so treat that file and its backups as secret. On macOS
and Linux, install makes them readable by you alone. `loadline token rotate` changes the token.

### Signing in to the dashboard

`loadline open` asks the server for a code that works once, for 60 seconds, and opens your browser
with it. The browser gets a cookie that lasts 30 days, so nothing that stays valid is left in its
history. The page loads nothing from outside the program.

### The dashboard's browser profile

A Chromium browser that you name in `browser` opens the dashboard in a profile of its own, `browser`
in the data directory. It shares nothing with your browsing. Your extensions, extensions installed
for the whole computer and the browser's default apps don't run there. The browser's built-in
components do, and so does an extension that your organization installs by policy.

The window is a second instance of the browser, and takes about 150 MB of memory. Like any new
profile, it makes the browser's own requests in the background, for updates or Safe Browsing. Those
come from the browser, not from Loadline. Loadline never reads or changes the files in the profile.

[browserProfile](configuration.md#browserprofile) says when your normal profile is used instead.

## Session states

| Group | States |
| --- | --- |
| Needs you | **Needs you:** waits for a permission, an answer or a dialog. A background session that Claude Code lists as `blocked` stands here too, with or without a process. **Error:** the last turn failed. An hour after that it moves to Ended, if the session's process has gone. |
| Working | **Working:** runs a turn, or is a background session between two steps of its work. **Compacting:** compacts its context. |
| Other | **Unknown state:** the server is newer than the page. Reload the page. |
| Idle | **Idle:** finished, your turn. **Starting:** started, no turn yet. |
| Parked | A finished background session without a live process, which can be resumed. |
| Ended | **Ended:** has ended, or is missing from Claude Code's list with no status line for 30 seconds. **Error:** failed more than an hour ago, and its process has gone. |

A background session's subagents stay in its count when another process takes the session over, as
they go on there. One that this cut off counts too: no hook tells it from the others.

### Waiting for you

A session in **Needs you** says what it waits for: the tool it wants to use, such as `Edit`, or a
question. If Claude Code names no tool, it says the reason. The time counts from the latest prompt,
a subagent's included.

One prompt raises one alert, however many other tools finish while it is open. Claude Code doesn't
say whether a tool that finished is the one you were asked about, so the session stays in **Needs
you** until the next answer of `claude agents`, about a second later.

When a usage limit resets while the computer sleeps for more than about 30 minutes, Claude Code
doesn't go on by itself: it waits for Enter. The session then stands in **Needs you** and says so,
until it goes on or its process ends. Claude Code doesn't say when you give up that wait with Esc, so
it stands there until your next prompt.

For some waits Claude Code runs no hook, such as a command's request for the network. A tool that
finishes meanwhile starts the time again, so one such request can alert twice. So can a form that
you begin to fill in and leave.

### A session open on two accounts

A session can be open in two windows, each on an account of its own. Claude Code then runs it twice,
under one ID. The dashboard shows it once, for the window where you last started it, typed or were
asked something. While that one has nothing to do, the row stands for the other one as soon as that
goes on with its work or waits for you. An alert for it still counts from when the question came.
Once the window shown is closed, the row stands for the other one.

### Dismissed sessions

**Dismiss** hides a session whose process has gone, until its state changes or it runs again. A
session that waits for you or is at work has no such button. A line below the list says how many are
hidden, and **Show** lists them, each with **Restore**. Your browser remembers this, so it holds for
that browser and `port` only.

Claude Code keeps a background session in its own list, too. `claude rm <id>`, run on the same
account, takes it off, along with a worktree that Claude made for it if that is safe to delete.
`claude agents --json --all` prints the `id`.

### An account that gives no answer

While an account's config folder can't be reached, for example on a network drive that is away, its
sessions stay as they were. So do those of an account for which `claude agents` fails. After 24 hours
without a sign of it, a session moves to **Ended**, marked **lost**. Its next event brings it back. On
macOS and Linux, a drive that isn't mounted looks like a deleted folder, and the sessions of a deleted
folder end.

### Context

The share of the context is counted as `/context` counts it: from Claude Code 2.1.336 on, of the
window at which Claude Code compacts the conversation, which can be smaller than the model's. The
tokens left stand beside it, with "about" when Loadline has to work them out from that share. Below
6% they can't be told, and only the share is shown.

## What install changes

- **The program.** It copies itself to `bin` in the data directory, and Claude Code runs that copy.
- **The token.** It makes [one](#the-token), if there is none.
- **`settings.json`.** It edits only the entries below. Everything else stays as it was, formatting
  included.

Install shows the changes before it makes them, with the token hidden. It refuses a file that is not
valid JSON, and leaves the file alone if it changed after it showed you the changes.

**Backups.** Install keeps a copy of the file as it was beside it,
`settings.json.loadline-<date>-<time>.bak`. The newest three files with such a name stay, and older
ones are deleted. A backup holds everything the file held: the token, and an API key if there was one
in `env`. Backups stay after an uninstall. When you take a key out of `settings.json`, delete the
backups that still hold it.

`loadline uninstall` undoes the edits in `settings.json` in the same way, and leaves the data
directory and the config file in place.

### Hooks

Install adds this entry to each of the events below. Your own hooks stay. Loadline's print nothing,
and run in the background, so they don't hold up a session.

```json
{ "type": "command", "command": "<loadline>", "args": ["hook"], "async": true }
```

`SessionStart`, `SessionEnd`, `UserPromptSubmit`, `Stop`, `StopFailure`, `PermissionRequest`,
`PostToolUse`, `SubagentStart`, `SubagentStop`, `PreCompact`, `PostCompact`, `PreToolUse` (only
`AskUserQuestion`), and `Notification` (only `permission_prompt`, `elicitation_dialog`,
`elicitation_url_dialog`, `agent_needs_input`, `idle_prompt` and `quota_auto_resume_stale`).

For `SessionEnd` the entry has `"async": false`: Claude Code waits for that hook when you close a
session, and when `/clear` or `/resume` leaves one. In the background, the hook would be cut off as
Claude Code ends. When the server doesn't answer within 0.3 seconds, the hook keeps the event for
later and ends.

### Status line

Your command stays, with Loadline in front of it. `padding`, `refreshInterval` and the other fields
don't change.

| Your status line | Becomes |
| --- | --- |
| A simple command, on macOS, Linux, or Windows with Git Bash | `"<loadline>" tap \| <command>` |
| Another command there, such as one with pipes, variables or several lines | `"<loadline>" tap \| ( ( <command>` and `) )` on a line of its own |
| Any command, on Windows without Git Bash | `& "<loadline>" tap --run-b64 '<command as base64url>'` |
| None | `"<loadline>" tap --print`, refreshed every 10 seconds, with `&` in front on Windows without Git Bash |

In the third case Loadline runs your command itself, through PowerShell 7 if it is on `PATH`, and
through Windows PowerShell otherwise.

Install leaves a status line alone, and says so, when it can't put itself in front safely: one
without a command, one that begins with Loadline but was edited by hand, one that ends in a
backslash or holds a here-document, and one too long for a Windows command line.

bash reads the whole line before it runs any of it. So a command of several lines that turns on an
option such as `shopt -s extglob` for its own later lines stops working. Put such a command in a
script, and have the status line run the script.

**Git Bash or PowerShell?** On Windows, Claude Code runs the status line with Git Bash if it finds
it, and with PowerShell otherwise. Install looks in the same places. If the two could disagree, for
example because you start Claude Code from Git Bash and Git is not in `C:\Program Files\Git`, set
`CLAUDE_CODE_GIT_BASH_PATH` to the full path of Git's `bin\bash.exe`, under `env` in
`settings.json`, and run `loadline install` again.
[SECURITY.md](../SECURITY.md#out-of-scope-and-known-limits) lists the places and their order.

### OpenTelemetry

These keys go into `env`:

| Key | Value |
| --- | --- |
| `CLAUDE_CODE_ENABLE_TELEMETRY` | `1` |
| `OTEL_LOGS_EXPORTER` | `otlp` |
| `OTEL_EXPORTER_OTLP_LOGS_PROTOCOL` | `http/json` |
| `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` | `http://127.0.0.1:<port>/v1/logs` |
| `OTEL_EXPORTER_OTLP_LOGS_HEADERS` | `x-loadline-token=<token>` |
| `OTEL_LOGS_EXPORT_INTERVAL` | `5000` |
| `OTEL_METRICS_EXPORTER` | `none` |

If `env` has telemetry settings of your own, install leaves them all as they are. It warns that the
dashboard then can't show tokens and costs for each model, unless they send to Loadline.

They count as your own, too, once you put another header beside Loadline's. `loadline token rotate`
still changes the token in there. If the token, the port or another setting that Loadline needs is out
of date there, install and `loadline doctor` say which. Take your header out, run `loadline install`
and put it back. That writes the values of the table anew. Beside your header, the last two can be as
you like them.

## The data directory

| System | Data directory |
| --- | --- |
| Windows | `%LOCALAPPDATA%\loadline` |
| macOS | `~/Library/Application Support/loadline` |
| Linux | `$XDG_STATE_HOME/loadline`, by default `~/.local/state/loadline` |

It holds:

| Name | What it is |
| --- | --- |
| `bin` | the installed program |
| `token` | the token |
| `loadline.db`, with files beside it | the history |
| `loadline.log`, and older logs | the server's log; a new one begins at 5 MB |
| `spool` | events that wait for a server |
| `browser` | the dashboard's browser profile |
| `ensure.stamp`, `opened.stamp` | when a status line last started a server, and when the dashboard last opened by itself |
| `server.lock` | the running server's port and process ID, and whether `--port` chose the port |

Loadline keeps this folder private: on Windows only you, SYSTEM and Administrators can open it, and
on macOS and Linux only you. It refuses a data directory that others could replace, because Claude
Code runs the program in it.

### Move it

Set `LOADLINE_HOME` to an absolute path, for Claude Code and your terminals alike, and run
`loadline install`. The data directory and the config file are then both in that folder. Choose a
folder in your user profile that is for Loadline alone: it refuses one that holds anything else, one
below a folder that other users can change, and on Windows one that a service such as OneDrive keeps
in sync. [SECURITY.md](../SECURITY.md#the-data-directory) says what is checked.

## Check a download

Each archive carries a signed statement of which commit and workflow of this repository built it.
The [GitHub CLI](https://cli.github.com) checks it, here for version 0.2.0 on Windows:

```sh
gh attestation verify loadline_0.2.0_windows_amd64.zip --repo dsj7419/loadline
```

Each archive also has a list of what is inside it, an SBOM in the SPDX format. This checks the
SBOM's own statement:

```sh
gh attestation verify loadline_0.2.0_windows_amd64.zip --repo dsj7419/loadline --predicate-type https://spdx.dev/Document/v2.3
```

The SBOMs are on the release's page: the archive's name with `.sbom.json` after it lists the Go
modules, and `loadline_0.2.0_dashboard.sbom.json` the dashboard's npm packages. `checksums.txt`
carries a statement too. The two "Source code" files that GitHub adds to a release carry none;
`loadline_0.2.0_source.tar.gz` is the source archive that does.

The programs carry no code signature for Windows or macOS.

## Build it yourself

With Go 1.26 or later:

```sh
go install github.com/dsj7419/loadline/cmd/loadline@latest
loadline install
```

A program built like this says its version, as a release does. One that you build with `go build` in
a working copy calls itself `dev`, and `make build` names it by the last tag in git, such as
`v0.2.0-3-g1a2b3c4`.

## Upgrade, or go back

Run `./loadline install` from the new version's archive. It asks the running server to stop, puts
the new program in place, and starts it. Do this before you run anything else from that archive.
If you installed with `--config-dir`, give the same flags again: a `settings.json` that you leave
out keeps what the older version wrote.
While the installed version is another one that could not read the history afterwards,
`loadline open` and `loadline serve` start no server, and tell you to install first.

Then:

- **Reload an open dashboard.** It tells you when it needs that. One from 0.1.1 or earlier may say
  nothing.
- **A server from 0.1.0** can't be asked to stop. Install says how to end it, once.
- **From an administrator's terminal, or as root,** install starts no server, so that none runs with
  those rights. Run `loadline open` from a normal terminal.
- **On Windows,** the old program can stay behind as `bin\loadline.exe.old` while something runs it.
  A later install or server removes it.

**To go back to 0.1.1:**

1. Take `purpose` and `projects` out of `config.json`. 0.1.1 refuses a file with keys that it
   doesn't know.
2. If `config.json` is in the data directory, as on macOS and with `LOADLINE_HOME`, move its backups
   (`config.json.loadline-….bak`) out of there. 0.1.1 refuses a data directory that holds one.
3. Take the line with `loadline shell-init` out of your shell's profile. 0.1.1 has no such command,
   and no `loadline start`.
4. Extract 0.1.1's archive, and run `./loadline install` in that folder. In Command Prompt, leave
   out the `./`.

0.1.1 can't read the history that 0.2.0 wrote, so it runs without one and says so in its log. To
give it a new history, move `loadline.db`, `loadline.db-wal` and `loadline.db-shm` out of the data
directory, then run `loadline stop`.
