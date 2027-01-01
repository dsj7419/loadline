# Loadline

Loadline shows every Claude Code session running on your computer in one live browser window: which
account each one uses, what it is doing, whether it is waiting on you, how full its context is, which
models it is spending on, and how close each account is to its usage limits. Without it, you check
`/usage` and the status line one terminal at a time. Loadline is a single static binary that runs
only on your machine, reads only the interfaces Claude Code documents, and keeps no record of your
prompts, responses or code.

![The Loadline dashboard, showing demo data: three accounts, six sessions and four alerts. Main is at 100% of its weekly limit, reached at a pace of ×1.4, and works on usage credits](docs/img/dashboard.png)

## Install

Loadline needs Claude Code 2.1.327 or later, on Windows, macOS or Linux.

1. Download the archive for your system from the
   [releases page](https://github.com/dsj7419/loadline/releases) and extract it. Each archive and
   `checksums.txt` carries a build provenance attestation, which says which commit and workflow
   built it, and each archive an attested SBOM, the list of what is inside it. You can check both
   with the GitHub CLI, here for 0.2.0 on Linux:

   ```sh
   gh attestation verify loadline_0.2.0_linux_amd64.tar.gz --repo dsj7419/loadline
   gh attestation verify loadline_0.2.0_linux_amd64.tar.gz --repo dsj7419/loadline --predicate-type https://spdx.dev/Document/v2.3
   ```

   The SBOMs, in SPDX 2.3 JSON, are on the release's page too: `.sbom.json` after an archive's name
   lists its Go modules, and `loadline_0.2.0_dashboard.sbom.json` the npm packages of the dashboard,
   which is in every binary. The two "Source code" files that GitHub adds to a release carry no
   attestation; `loadline_0.2.0_source.tar.gz` is the source archive that does.

   On macOS, a binary downloaded through a browser is quarantined; once you have verified it,
   clear that with `xattr -d com.apple.quarantine ./loadline`.

2. Run the installer from the extracted folder (`.\loadline.exe install` on Windows):

   ```sh
   ./loadline install
   ```

   It lists every change, shows the diff of your settings file with the ingest token masked, and
   asks before writing anything. `--dry-run` shows the changes and writes nothing; `--yes` applies
   them without asking. The installer copies the binary into the Loadline data directory, so you
   can delete the downloaded copy afterwards. Installing over a running server hands it over to
   the new binary: install asks the server to stop, waits until it has, and starts the new one. Run
   again, it does the same for a server of another version that an earlier install left running. A
   server from 0.1.0 cannot be asked, so install prints how to end it once. Reload an open
   dashboard afterwards: it says when it needs that and has a button for it, but one from 0.1.1 or
   earlier says nothing. Run from an administrator's shell, or as root, install stops the old
   server but starts none, so that no server keeps those rights; run `loadline open` from a normal
   shell then. An upgrade on Windows while Loadline runs leaves the old binary as
   `bin\loadline.exe.old`; install removes it once nothing runs it. On macOS and Linux the running
   binary is replaced in place, and nothing is left beside it.

   Install a new version before you run it. While another version is installed, `loadline serve` and
   `loadline open` do not start a server that would write the history in a format the installed one
   may not be able to read. They tell you to run `loadline install` first, and which version that
   installs.

3. Start a new Claude Code session. Its first hook starts the Loadline server, which opens the
   dashboard. Sessions that were already running show up fully once you restart them.

To see the dashboard before installing, run `./loadline serve --demo`: it serves a made-up machine
and leaves your Claude Code settings alone.

With Go 1.26 or later you can also build it yourself:
`go install github.com/dsj7419/loadline/cmd/loadline@latest`.

### Commands

| Command | What it does |
| --- | --- |
| `loadline install [--config-dir DIR]... [--port N] [--dry-run] [--yes]` | Wires Loadline into the `settings.json` of each Claude Code config directory (default `~/.claude`). Repeat `--config-dir` for several. `--port` points the telemetry settings at another port than the configured one. |
| `loadline uninstall [--config-dir DIR]... [--dry-run] [--yes]` | Takes Loadline's entries out again and restores your status line. |
| `loadline doctor [--config-dir DIR]...` | Checks the setup, the server and the feeds that reach it. Changes nothing. |
| `loadline open` | Opens the dashboard, starting the server first if none is running. |
| `loadline stop [--port N]` | Asks the server on the configured port, or on `--port` for one started with `serve --port`, to stop, and waits until its process has exited. Exits 0 once it has stopped or when none is running, 1 when it could not stop it, saying what to do, and 2 for a usage error. It does not keep the server down: a live session's status line starts it again within 30 seconds. |
| `loadline status` | Prints the accounts and the sessions that have not ended, as a table. |
| `loadline token rotate [--config-dir DIR]...` | Changes the ingest token and ends every dashboard sign-in. Stops the server, writes a new token to the data directory and into the telemetry headers of each installed `settings.json` (repeat `--config-dir` as for `install`), then starts the server again. A session already running keeps sending the old token, so its token counts and cost are not recorded, until it restarts. |
| `loadline accounts add NAME --purpose TEXT [--label TEXT] [--no-mcp] [--dry-run] [--yes]` | Sets up `~/.claude-NAME` as an account that shares the main one's files, or finishes or repairs one. See [Multiple accounts](#multiple-accounts). |
| `loadline accounts list` | Lists the accounts in `config.json`, what each is for, and whether it shares the main one's files. |
| `loadline accounts remove NAME [--dry-run] [--yes]` | Takes `~/.claude-NAME` apart from `~/.claude` again. Its folder stays, with everything in it that is its own. |
| `loadline serve [--port N] [--no-open] [--demo]` | Runs the server in the foreground, logging to `loadline.log` in the data directory. The hooks start it in the background for you. `--no-open` keeps it from opening the dashboard; `--demo` serves made-up data and takes no events. |
| `loadline hook` | Run by Claude Code's hooks. Forwards the hook event on stdin and prints nothing. |
| `loadline tap [--print \| --run CMD \| --run-b64 CMD]` | Run by the status line. Passes the status-line input through and forwards it. `--print` prints a one-line status of its own; `--run` and `--run-b64` run your status-line command (the latter base64url-encoded) with the input on its stdin. |
| `loadline version` | Prints the version. |

Commands exit 0 on success, 1 on failure and 2 for a usage error, with two exceptions that keep a
session's display intact. `hook` always exits 0. `tap` has no usage error: given options it cannot
read, it passes its input through unchanged, says on stderr what was wrong and exits 0, so the status
line never goes blank, and with `--run` or `--run-b64` it exits with your command's code. With `-h`,
every command says how it is used and exits 0, but for `loadline start`, which passes all its
arguments on to `claude`.

### Configuration

Loadline works without a config file. To change a default, create one with just the keys you want:

| System | Config file |
| --- | --- |
| Windows | `%APPDATA%\loadline\config.json` |
| macOS | `~/Library/Application Support/loadline/config.json` |
| Linux | `$XDG_CONFIG_HOME/loadline/config.json` (default `~/.config/loadline/config.json`) |

```json
{
  "browser": "brave",
  "accounts": [
    { "configDir": "~/.claude", "label": "Main" },
    { "configDir": "~/.claude-work", "label": "Work", "dailyBudgetUSD": 25 }
  ]
}
```

| Key | Default | Meaning |
| --- | --- | --- |
| `port` | `8289` | Loopback port of the dashboard and the ingest endpoint, 1024 to 65535. Run `loadline install` again after changing it: it points the settings at the new port, and moves a running server from the old port to the new one, unless a demo, another Loadline server or another program answers on that one: install then leaves both running and says what to do. Install leaves a server started with `loadline serve --port` where it is; stop that one with `loadline stop --port` and its port, which `loadline doctor` and `loadline stop` name when no server answers on the configured one. |
| `openOnStart` | `once_per_login` | When a starting server opens the dashboard: `once_per_login` (the first start after the computer boots), `always` or `never`. |
| `browser` | `auto` | `auto` for the system default, `brave`, `chrome`, `edge`, `firefox`, or the absolute path of a browser, or of a batch file (`.cmd` or `.bat`) that starts one. A batch file, named with its extension or without, opens the dashboard in your normal profile, with `--app=<url>` alone: Windows runs it through cmd.exe, which would cut a profile path at an `&` or `^`. On Windows, a batch file whose own path holds a character that cmd.exe can act on, such as `&` or `%`, is refused: move it to a folder with a plain name, or set `browser` to the browser's own program. |
| `appWindow` | `true` | Opens a Chromium-family browser as an app window, without tabs or an address bar. Firefox and the system default ignore it. |
| `browserProfile` | `dedicated` | `dedicated` opens a Chromium app window in a profile of its own, `browser` in the data directory, which shares nothing with your browsing and keeps out your own extensions, extensions installed machine-wide and the browser's default apps (see [Privacy and security](#privacy-and-security)). `default` opens it in your normal profile. A tab, Firefox, a batch file and the system default always use your normal profile. So does a browser from Snap where Snap keeps it out of the data directory, as it does by default, and `loadline open` says so. For Ubuntu's `/usr/bin/chromium-browser`, a script that starts one, set `browser` to `/snap/bin/chromium`. |
| `idleExitMinutes` | `30` | How long the server keeps running with no live session. `0` keeps it running. |
| `retentionDays` | `30` | How many days of history the server keeps. |
| `claudePath` | `""` | The `claude` executable to run: an absolute path, or a name to look up on `PATH`. Empty means `claude`. Any other path, such as `bin/claude`, is refused. So is a `claude` that Loadline finds through the folder it runs in: in that folder itself, where Windows looks before `PATH`, or behind a `PATH` entry that is not absolute. On Windows, so is a batch file, such as npm's `claude.cmd`, with `&`, `^` or `%` in its path, which `cmd.exe` can act on: set the absolute path of claude's own `claude.exe`, or have claude in a folder without that character. |
| `alerts.weeklyPct` | `90` | Alert when an account reaches this share of its weekly limit. |
| `alerts.contextPct` | `85` | Alert when a session's context window is this full. |
| `alerts.needsYouSeconds` | `20` | Alert when a session has waited on you this long. |
| `accounts` | `[]` | Claude Code config directories to watch from the start, each with `configDir` (absolute, or starting with `~/`), an optional `label` (up to 32 characters), an optional `purpose` (up to 40 characters), which says what the account is for and which `loadline accounts add` sets, an optional `plan` (up to 32 characters), an optional `dailyBudgetUSD` and optional `credits` (see [Usage credits](#usage-credits)). Claude Code may report a legacy tier name; set `plan` to show your own. |

Unknown keys and out-of-range values are errors, which `loadline doctor` reports. The server reads
the file when it starts.

## What install changes, and how to undo it

`loadline install` changes three things:

- **The binary.** It copies itself to `bin/loadline` (`bin\loadline.exe` on Windows) in the data
  directory, and the settings run that copy, by its absolute path written with forward slashes.
- **The ingest token.** It creates `token` in the data directory: 32 random bytes, hex-encoded,
  readable only by you.
- **Each `settings.json`.** It edits only the values below and leaves formatting, line endings and
  every other key as they were. It refuses a file that is not valid JSON, saves a backup beside it
  as `settings.json.loadline-<YYYYMMDD-HHMMSS>.bak`, and replaces the file atomically. It leaves the
  file alone if it changed after it showed you the diff, and keeps a backup it had made by then. Each
  backup holds the token, so once an edit goes through, only the newest three files with such a name
  stay beside that settings file. It goes by the name alone.

The settings edits:

- **Hooks.** An asynchronous handler, `{"type": "command", "command": "<loadline>", "args": ["hook"],
  "async": true}`, for `SessionStart`, `SessionEnd`, `UserPromptSubmit`, `Stop`, `StopFailure`,
  `PermissionRequest`, `PostToolUse`, `SubagentStart`, `SubagentStop`, `PreCompact`, `PostCompact`,
  `Notification` (matcher
  `permission_prompt|elicitation_dialog|elicitation_url_dialog|agent_needs_input|idle_prompt`) and
  `PreToolUse` (matcher `AskUserQuestion`). Your own hooks stay as they are. The handlers run in the
  background, print nothing and always exit 0, so they never delay or change a session.
- **Status line.** Your command stays in `statusLine.command`, behind a prefix that passes the
  status-line input through `loadline tap` first. `padding`, `refreshInterval` and the other fields
  are kept.

  | Your status line | Becomes |
  | --- | --- |
  | A simple command, on macOS, Linux, or Windows with Git Bash | `"<loadline>" tap \| <command>` |
  | Any other command on those systems, such as one with pipes, variables or several lines | `"<loadline>" tap \| ( ( <command>` and `) )` on a line of its own |
  | Any command, on Windows without Git Bash, where Claude Code uses PowerShell | `& "<loadline>" tap --run-b64 '<command as base64url>'` |
  | None | `"<loadline>" tap --print`, refreshing every 10 s (`&` in front for PowerShell) |

  On Windows, install looks for Git Bash where Claude Code does: the file
  `CLAUDE_CODE_GIT_BASH_PATH` names if it is a bash or sh that exists, then `C:\Program Files\Git`
  and `C:\Program Files (x86)\Git`, then the `bin` folder beside the folder that holds the first
  `git.exe` in a `PATH` folder given in full (`C:\Tools\Git\bin` for `C:\Tools\Git\cmd\git.exe`).
  Typed in Git Bash, or another MSYS shell, install and `loadline doctor` leave out the folders
  that such shells and their profiles put in front of `PATH`, except one whose `git.exe` has
  `bash.exe` beside it. So they choose what they choose in PowerShell or cmd: the shell of a Claude
  Code started from those. They can still differ when only the shell or its profile adds a Git with
  its bash, as MSYS2 does with git from pacman; when a `git.exe` with no `bash.exe` beside it is in
  `~\bin`, or on the Windows `PATH` ahead of Git's or MSYS2's `usr\bin` with a `System32` anywhere
  after that; and in MSYS2's default shell, which does not show the Windows `PATH`, so that install
  finds no per-user Git there. Then run install from PowerShell or cmd, or set
  `CLAUDE_CODE_GIT_BASH_PATH` as below.

  A Claude Code started from Git Bash sees the folders in front too, and with Git in neither
  `Program Files` folder it may use PowerShell. If you start Claude Code from Git Bash, set
  `CLAUDE_CODE_GIT_BASH_PATH` to Git's `bin\bash.exe` in your settings' `env`, and Claude Code and
  install then use Git Bash whichever terminal starts them. Claude Code's own lookup can still
  differ in ways install cannot know: it searches each session's working directory first, and
  through `PATHEXT` a `git.cmd` or `git.bat` earlier on `PATH` can win.

  bash reads the whole wrapped command before it runs any of it. A command of several lines that
  turns on a parse-time option for its own later lines, such as `shopt -s extglob` or
  `shopt -s expand_aliases`, therefore stops working once wrapped. Keep such a command in a script
  file and have the status line run the file.

  A status line Loadline cannot wrap safely is left alone, with a warning: one with no command, one
  that starts with Loadline but was edited by hand, one that ends in a backslash or holds a
  here-document, or one too long for a Windows command line once encoded.
- **OpenTelemetry.** These keys go into `env`, so that Claude Code reports each API request's model,
  tokens, cost and duration to Loadline:

  | Key | Value |
  | --- | --- |
  | `CLAUDE_CODE_ENABLE_TELEMETRY` | `1` |
  | `OTEL_LOGS_EXPORTER` | `otlp` |
  | `OTEL_EXPORTER_OTLP_LOGS_PROTOCOL` | `http/json` |
  | `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT` | `http://127.0.0.1:<port>/v1/logs` |
  | `OTEL_EXPORTER_OTLP_LOGS_HEADERS` | `x-loadline-token=<token>` |
  | `OTEL_LOGS_EXPORT_INTERVAL` | `5000` |
  | `OTEL_METRICS_EXPORTER` | `none` |

  If `env` already configures telemetry (any `OTEL_*` key, or `CLAUDE_CODE_ENABLE_TELEMETRY`),
  install leaves all of it alone and warns that the per-model view will be unavailable.

Running `loadline install` again brings everything up to date and changes nothing that already is.

**To undo it,** run `loadline uninstall` with the same `--config-dir` flags. It removes every
Loadline hook handler, restores your original status-line command (or removes the status line
Loadline added), and removes the OpenTelemetry keys when they are Loadline's. Like install, it
shows the diff, asks first and keeps a backup. It leaves the data directory and the config file in
place: once the server has stopped, which `loadline stop` does at once and the server does itself
`idleExitMinutes` after the last session ends, delete them to remove Loadline completely.

## Privacy and security

- **Loopback only.** The server listens on `127.0.0.1` and nowhere else. It refuses any request
  whose `Host` is not `127.0.0.1:<port>` or `localhost:<port>`, which stops DNS rebinding, and any
  state-changing request from a page of another origin.
- **No content.** Loadline never forwards or stores prompts, responses, tool output or file
  contents. The hook handler keeps only `session_id`, `hook_event_name`, `source`, `reason`,
  `notification_type`, `tool_name`, `agent_id`, `agent_type`, `permission_mode` and `cwd`, and drops
  everything else before the event leaves the hook process. The one exception is a permission
  request, for which it also sends a short form of what the request is for: a file's name and the
  folder it is in, a command's program name, or a web address's host. The server keeps that in memory
  while the prompt waits and shows it on the dashboard. It is never written to disk: not to the
  spool, the history or the log. Install never enables Claude Code's content logging
  (`OTEL_LOG_USER_PROMPTS`, `OTEL_LOG_TOOL_DETAILS`, `OTEL_LOG_TOOL_CONTENT`,
  `OTEL_LOG_RAW_API_BODIES`).
- **A session's name is shown, never stored.** Claude Code makes one from your first prompt, unless
  you name the session yourself, with `claude --name <name>` for example. The dashboard,
  `loadline status` and desktop notifications show it. The server keeps it in memory alone, so after a
  restart a session has no name until its next status line or poll.
- **Nothing leaves the machine.** Loadline connects to nothing but its own server on `127.0.0.1`.
  The programs it starts are:
  - itself, as `loadline serve`, when no server is running;
  - `claude`, for `claude agents --json --all`, `claude auth status --json` and
    `claude --version`, and for `claude mcp add-json` when `loadline accounts add` copies MCP
    servers;
  - your browser, or with `browser: auto` the system's opener: `rundll32` on Windows, `open` on
    macOS, `xdg-open` on Linux;
  - your own status-line command, when the status line runs it through `tap --run` or
    `--run-b64`: through `sh`, or on Windows through PowerShell 7 (`pwsh`) when it is on `PATH`
    and Windows PowerShell otherwise.

  It never reads transcripts or credentials. It reads `.claude.json` only for `loadline accounts
  add`: the main account's for its MCP servers, and before and after the copy the new account's own,
  `~/.claude-NAME/.claude.json`, for which of them are there. It keeps nothing else of the two and
  writes neither. A server's keys and tokens go to `claude` on its standard input, and `claude` keeps
  them in the new account's own `.claude.json`, where they stay after `loadline accounts remove`.
  `--no-mcp` leaves both files unread. The server, `claude` and the browser
  don't get the variables of the Claude Code session whose hook started the server: every
  `ANTHROPIC_*`, `CLAUDE_*` but `CLAUDE_CODE_GIT_BASH_PATH`, `CLAUDECODE` and `OTEL_*` is removed,
  so one account's API key or token never reaches another account's `claude`. They keep the rest of
  your environment. Your status-line command gets the whole environment of its own session, as it
  does when Claude Code runs it.
- **Token.** Every ingest request, and the request `loadline stop` sends, needs the
  `x-loadline-token` header, whose value is the token in the data directory. The token is also in
  the `env` of each settings file install edits, so on macOS and Linux install takes group and
  other permissions off those files and their backups.
- **Dashboard sign-in.** To open the dashboard, Loadline gets a one-time code from the server,
  valid once and for 60 seconds, and opens `/login?code=…`. That sets the `loadline_ui` cookie
  (`HttpOnly`, `SameSite=Strict`, derived from the token, kept for 30 days) and redirects to the
  dashboard, so no long-lived secret lands in your browser history. The page loads nothing from
  outside the binary and runs under a strict content security policy.
- **Stored history.** The server keeps accounts, sessions, state changes, rate-limit samples and
  per-minute token and cost totals in a SQLite database in the data directory, for `retentionDays`.
  For each account with a weekly limit it also keeps two readings of one week's usage, the first and
  the latest it counts, and the list-price cost of the calls since the first, until `retentionDays`
  after that week has reset. Once nothing else is kept of an account, the server deletes the account
  too, with its email address, plan and organization, the next time it starts.
- **The dashboard's browser profile.** A Chromium-family browser named in `browser`, by its name
  or by the path of its executable, opens the dashboard's app window in a profile of its own,
  `browser` in the data directory, unless `browserProfile` is `default` or Snap keeps the browser
  out of that folder. There the browser keeps the dashboard's sign-in cookie and whatever else it
  stores, apart from your own browsing. Loadline starts it there with `--disable-extensions` and
  `--disable-default-apps`, which keep your own extensions, extensions installed machine-wide and
  the browser's default apps out of that profile. The browser's built-in components still run there,
  and so does any extension that an organization installs by policy: Chromium applies that policy
  even with `--disable-extensions`. Loadline makes that folder private like the rest of the data
  directory before the browser first starts in it, never reads or changes the files in it, and
  refuses a `browser` folder that it did not make private. `loadline uninstall` leaves it in place,
  as it leaves the rest of the data directory.
  - The window is a second instance of the browser, beside any you have open, and takes about
    150 MB of memory of its own.
  - Like any new profile, it makes the browser's own background requests: component updates,
    Safe Browsing lists and settings, and for Edge, Microsoft's services. The browser makes them,
    not Loadline; the dashboard's own traffic stays on `127.0.0.1`.

[SECURITY.md](SECURITY.md) describes the threat model, its limits, and how to report a
vulnerability.

## How it works

Loadline reads four feeds, all of them interfaces that Claude Code documents:

1. **Status line.** Each session's status line runs `loadline tap`, which hands the JSON on to your
   own command and then forwards the fields Loadline uses: model and effort, context use, cost,
   lines changed, prompt cache and the account's rate limits. It is also the session's heartbeat.
   The share of the context used is counted as `/context` counts it: from Claude Code 2.1.336 on, of
   the window at which it compacts the conversation, which can be smaller than the model's.
2. **Hooks.** Session start and end, prompts, stops and failures, permission requests, questions,
   subagents and compaction, as they happen.
3. **OpenTelemetry.** Claude Code's `claude_code.api_request` log events, for the model, tokens,
   cost and duration of each API request.
4. **`claude agents --json --all`.** The server polls it for each config directory every 5 s while
   any session is live, every 30 s otherwise, and 500 ms after a hook. Its answer is the source of
   truth for each session's state; hooks change the state between polls. It also finds sessions
   started before the install, and background sessions.

The server also runs `claude auth status --json` for each config directory when it first sees it,
and every 6 hours after, for the account's email and plan.

The dashboard groups sessions by state:

| Group | States |
| --- | --- |
| Needs you | **Needs you:** waiting for a permission, an answer or a dialog, or a background session that Claude Code lists as `blocked`, also without a process. **Error:** the last turn failed. Once the session's process has gone, it moves to Ended an hour after the failure. |
| Working | **Working:** running a turn, or a background session between steps of its work. **Compacting:** compacting its context. |
| Other | **Unknown state:** a newer server sent a state this page doesn't know. Reload the page. |
| Idle | **Idle:** finished, your turn. **Starting:** started, with no turn yet. |
| Parked | A finished background session with no live process, which can be resumed. |
| Ended | **Ended:** ended, or missing from the poll with no status line for 30 s. **Error:** the last turn failed more than an hour ago, and the session's process has gone. |

A session in **Needs you** says what it waits on, beside how long it has waited: the tool it asks to
use, such as `Edit`, or a question. When Claude Code names no tool, it says the reason instead. The
time counts from the latest prompt, a subagent's as well, so a new one starts the clock again, and
the row flashes briefly. The detail panel repeats it as **Waiting on**.

A prompt that waits long enough raises one alert, however many other tools finish while it is open.
When a tool finishes, Claude Code does not say whether it is the one that you were asked about. So the
session stays in **Needs you** until the next poll tells, about a second later. If `claude agents`
fails just then, it stays there until the session's next event. For some waits Claude Code sends no
hook, such as a command's request for the network. There a tool that finishes may have been the one
you allowed, with the next request open already. So it starts the clock again, and one such request
can alert twice. So can a form that you begin to fill in and leave, as its hook comes only once
nobody types.

A session whose process has gone has a **Dismiss** button, unless it waits for you or is at work. The
button hides it until its state changes or the dashboard sees it run again. The line below the list
says how many are dismissed, and **Show** lists them, each with **Restore**. The dashboard keeps
their IDs and times in the browser's local storage, so a dismissal holds for that browser and `port`
only, and `loadline status` takes no notice of it.

Claude Code keeps a background session in its own list, too. `claude rm <id>`, run for the same
account, takes it off, along with a worktree that Claude made for it when that is safe to delete.
`<id>` is the short ID, which `claude agents --json --all` prints as `id`.

A session's `SessionStart` hook starts the server when none is running, in the background and
without a console window, and a status line that cannot reach the server starts it too. Binding the
port keeps it to one server per machine. It exits after `idleExitMinutes` with no live session. A
background session without a process, such as one that waits for you, doesn't keep it running: once
the session goes on, Claude Code starts a process for it, whose hooks start the server again. When
it restarts, it restores the recent sessions from its history, then applies the hook events that
were spooled while it was down, then polls to find the sessions that ended meanwhile. Until the
restore is done it refuses new events, and the hooks spool those too.

The data directory holds the installed binary, the token, the history (`loadline.db`, and the files
SQLite keeps beside it), the server's log (`loadline.log`, rotated at 5 MB, and the older logs that
leaves), the spool, two small files that keep a status line from starting a server too often
(`ensure.stamp`) and the dashboard from opening twice in one login (`opened.stamp`), the dashboard's
browser profile (`browser`), and `server.lock`, which a server holds locked while it has the history
open, so that one starting while another stops waits for it. The server that holds it records there
its port, its process ID and whether it was started with `serve --port`, so that a server that
cannot start, install, `loadline doctor` and `loadline stop` can name it:

| System | Data directory |
| --- | --- |
| Windows | `%LOCALAPPDATA%\loadline` |
| macOS | `~/Library/Application Support/loadline` |
| Linux | `$XDG_STATE_HOME/loadline` (default `~/.local/state/loadline`) |

Setting `LOADLINE_HOME` to an absolute path moves the data directory and the config file there.
It must be a folder of Loadline's own, new or holding only what Loadline put there: Loadline makes
it, and all it holds, private, so install and the server refuse a folder that holds anything else.
Wherever it is, Loadline keeps the data directory private: on Windows it gives the directory an
access list of its own that admits only you, SYSTEM and Administrators, and on macOS and Linux mode
0700. It refuses one below a folder that other users can delete or rename, or take over, or that
belongs to someone else, which would let them put a binary of their own where the hooks look. It
judges the folders a link in the path leads to as well. On Windows it also refuses one in a folder
that a cloud service, such as OneDrive, keeps in sync, which would copy the token and the binary
to the cloud. `D:\loadline` you created is fine, `D:\tools\loadline` on a drive every user can
modify is not. Keep `LOADLINE_HOME` in your user profile. [SECURITY.md](SECURITY.md) lists exactly
what is checked.

## Multiple accounts

Loadline keys an account by its Claude Code config directory: `CLAUDE_CONFIG_DIR` when a session
sets it, and `~/.claude` otherwise. Each config directory has its own `settings.json`, so install
into each one:

```sh
loadline install --config-dir ~/.claude --config-dir ~/.claude-work
```

A directory that several paths lead to, by a link for instance, is one account. Loadline keys it by
the path that `accounts` lists in the config file, else by `~/.claude`, else by the one it met first.
On macOS each path is an account of its own, as Claude Code can have a sign-in for each there.

A launcher that starts another account with `--settings ~/.claude/settings.json` already gives it the
main account's wiring, and needs no install of its own.

`loadline accounts add` sets up a second account that shares the main one's skills, agents,
commands, rules, plugins, `CLAUDE.md`, settings, prompt history, transcripts and file history, and
signs in for itself:

```sh
loadline accounts add work --purpose "Client work"
```

The history is shared because it belongs to your projects and not to an account: when you assign a
project to another account, or have started a session on the wrong one, the project keeps its
transcripts, its prompt history and the file history that `/rewind` uses.

It makes `~/.claude-work`, whose folders are links to those in `~/.claude`, and beside Claude Code's
native install in `~/.local/bin` the launcher `claude-work`, which starts `claude` on that account. It
copies the MCP servers that you added for every project, and enters the account in `config.json`. It
shows every step and asks first; `--dry-run` only shows them.

- **What is there stays.** Anything in the way that Loadline did not make is named and left alone. A
  prompt history that the account already has gets another name beside the shared one. Running the
  command again finishes a run that stopped, or puts back what is missing.
- **Transcripts are kept at least as long as the main account keeps them.** Claude Code deletes
  transcripts that are older than `cleanupPeriodDays`, through the links the main account's too. So
  an account with a shorter time gets the main account's value in its own `settings.json` before
  anything is linked, and `loadline doctor` warns when its own value is the shorter one later. A
  longer value there keeps nothing longer: the main account's sessions delete the shared transcripts
  after their own time. To keep them longer, raise `cleanupPeriodDays` in `~/.claude/settings.json`.
  The same goes for an account whose links you made by hand.
- **Your own instructions need their links.** From Claude Code 2.1.347 on, an account with a folder of
  its own no longer reads `~/.claude/CLAUDE.md` and `~/.claude/rules` by itself. If you made such an
  account by hand, `loadline accounts add` with its name shows what is missing, and adds it.
- **MCP servers come without their sign-ins.** If a server asks for one, run `/mcp` in the account.
  The keys and tokens that a server's definition holds do come along: `claude` keeps them in
  `~/.claude-work/.claude.json`.
- **An API key in the shared `settings.json` is shared too,** and then every account uses it instead
  of its own sign-in. `accounts add` and `loadline doctor` warn of that.

`loadline accounts remove work` takes out the links and the launchers, and then the entry in
`config.json`. No file of yours is deleted: `~/.claude-work` stays, with all that is the account's own and
the keys of its MCP servers. The command says whether `~/.claude` or another account in
`config.json` still needs it, and which links lead out of it: some programs that delete a folder also
delete what the links in it lead to. A launcher that you have changed or put a comment in stays too.
Close the account's sessions before you add or remove it.

A session reports its config directory with its first event. To watch a directory, and label it,
before any session has run there, list it under `accounts` in the config file. Labels default to
the local part of the account's email.

## API-key spend

For accounts that pay per token (an API key, or a cloud provider such as Amazon Bedrock or Google
Cloud), the account card shows the spend for today, the last 7 days and the last 30 days. It is
the sum of the `cost_usd` that Claude Code reports with each request, which is an estimate at list
price, not your bill. Set `dailyBudgetUSD` on the account in the config file to see the day's spend
against a budget and get an alert when it is reached.

A session's share of its account's last hour is an estimate too: Anthropic does not publish how plan
usage is counted.

## Usage credits

A subscription account that reaches a plan limit can keep working on usage credits. Claude Code
does not report a credit balance, so Loadline estimates the spend: the list-price cost of every call
the account begins while its 5-hour or weekly window is at 100%, counted from the earliest credits
you record for it in `config.json`:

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

Add an entry each time you buy credits; `addedAt` is an RFC 3339 time with its offset. The account
card shows the estimate, marked with ≈ (`Credits ≈ $6.40 of $20 used · $13.60 left`). Its ON CREDITS
badge shows whenever a subscription account at a limit goes on making calls, even with no credits
recorded; the estimate needs recorded credits. Loadline alerts when an account starts using credits
and when it has spent 80% of them. The checks that Claude Code makes by itself as it starts, and
replies that broke off, are no sign that an account is on credits, though their cost counts. Fast
mode draws on usage credits even while the plan has room, and Loadline does not count that.

The estimate counts the spend of the last 30 days, or of the last `retentionDays` when that is
shorter, so a restart leaves it as it was, but for calls that began on either side of the moment a
limit was reached or reset and ended in the same minute: the history keeps those as one. The credits
row's tooltip says how many days it covers.

Only subscription accounts have usage credits. A spend limit, which the status line reports behind a
Claude apps gateway, is shown once its dollars are reported, however the account signs in, with an
alert at 80% and its own figures: `Spend limit $12.50 of $50 used · $37.50 left`. It takes the place
of an estimate, until the limit resets or an hour passes without a report.

## Troubleshooting

Run `loadline doctor`. It checks, and marks each line ✔, ! or ✖:

- **config:** the config file can be read, with a warning when several of its accounts lead to one
  folder, by a link for instance. On macOS there is no such warning, as Claude Code may keep a
  sign-in for each path there.
- **claude:** `claude` runs and is 2.1.327 or later.
- **data directory:** the data directory and Loadline's files in it admit only you, none of those
  files is a link, no folder above the directory can be deleted or renamed by anyone else, and on
  Windows no cloud service keeps it in sync.
  `loadline install` fixes files that let others in; a link is yours to remove, and a folder above
  the directory yours to fix, or `LOADLINE_HOME` to move.
- **token:** the token file exists and holds a valid token.
- **settings:** each settings file is wired as install would wire it, and if not, what install
  would change.
- **status line:** a warning when the status line runs through the PowerShell wrapper, which starts
  PowerShell on every refresh. Installing Git for Windows and running `loadline install` again
  avoids it. On Windows, also a warning for each `PATH` entry that is not given in full, such as
  `\cmd` or `tools`, and leads to a `git` from the folder you run the doctor in, unless it comes
  after a folder given in full that holds `git.exe`. Claude Code resolves such an entry against
  each session's working directory, so its shell may differ from the one install chose. Setting
  `CLAUDE_CODE_GIT_BASH_PATH` settles it. There is no such warning when that variable names a bash
  or sh that exists, or when Git is in `C:\Program Files\Git` or `C:\Program Files (x86)\Git`,
  where Claude Code looks before `PATH`.
- **token in:** a warning when a settings file, the config folder that holds it, or a folder above
  that (short of the folders straight under the root) is a link, so that the token goes into the
  file it ends up in, and on macOS and Linux when its mode lets group or others read the token, as a
  rewrite by Claude Code can leave it.
- **binary:** the installed binary exists, with a warning when it is another version than the
  `loadline` you typed. Your sessions run the installed one.
- **server:** a Loadline server answers on the configured port, with a warning when it runs another
  version than the `loadline` you typed, which says whether `loadline install` hands it over, or
  when it is a demo, which keeps the server from starting there. When none answers, it names what
  keeps one from starting there, if it finds it, and says what to do: another program that has the
  port, or a server on another port that holds the data directory.
- **feeds:** each of the four feeds has reached the server in the last 10 minutes while sessions
  are active.

It exits 1 when any check fails. Common fixes:

- **A session is missing or incomplete.** It started before the install; restart it.
- **"not wired".** Run `loadline install` again. This happens after changing `port`, or when the
  settings point at another binary.
- **The per-model view stays empty.** Something else already configures telemetry (see install's
  warning), or the OpenTelemetry feed is not arriving.
- **"no Loadline server answers".** Start a session, or run `loadline open`. The server's log,
  `loadline.log` in the data directory, says why it stopped or could not start. A server kept from
  starting by the data directory itself writes nothing there; the **data directory** line says why.
- **"not this loadline's".** The server that answers runs another version, as one that an earlier
  install left running does. The doctor says whether `loadline install` hands it over. Install
  leaves it running when it may be a demo or another installation's; `loadline stop` then stops it,
  or says how to end it. If it belongs to another installation, stop leaves it running too: set
  another `port` in the config file, and run `loadline install` again. Your own server is taken for
  another installation's when its token file was replaced while it ran. Another `port` does not help
  then, as that server holds the data directory: end its process, which install names, and run
  `loadline install` again.
- **"port 8289 is in use by another program", or "another program has the configured port 8289".**
  Stop that program, or set another `port` in the config file, and run `loadline install` again.
  When the doctor says "the default port 8289", it could not load the config file, nor find a valid
  port in it, and the file may mean another: fix that file first.
- **"the Loadline server on port N … holds the data directory".** One server at a time keeps the
  history, and this one serves another port: the one `port` named before you changed it, or one
  you gave `serve --port`. Run `loadline install` again after changing `port`, or stop that server
  with `loadline stop --port N`. `loadline doctor` says which of the two it is, and `loadline stop`
  names it too. If `loadline stop --port N` then finds no server there, that one has ended, and the
  next one can start. When one is there but does not answer, as while it starts or stops, or when it
  hangs, stop and install name its process: end that if it still runs a moment later.
- **"This sign-in link has expired or was already used".** Run `loadline open` for a new one.
- **"This page is from another version than the Loadline server".** The server was replaced while
  the dashboard was open, as an upgrade does, and the page cannot read what the new one sends.
  Press **Reload**. Until then the page shows the last data it could read and leaves out the number
  of alerts. A page from 0.1.1 or earlier stands still without saying so; reload it too.
- **"The Loadline server sent something this page cannot read".** The page is not known to be from
  another version, so this is likely a fault in Loadline. Press **Reload**; if the line comes back,
  [open an issue](https://github.com/dsj7419/loadline/issues) with what `loadline version` prints.
- **A browser extension acts on the dashboard window, or opens more windows like it.** The
  dashboard is in your normal profile, with your extensions: `browser` is `auto` or `firefox`,
  names a batch file, names a browser from Snap that Snap keeps out of the data directory, or names
  a browser that is not installed, which gives way to the system default; `appWindow` is `false`; or
  `browserProfile` is `default`. Name another Chromium-family browser that is installed (`brave`,
  `chrome` or `edge`, or the path of its executable) and leave the other two at their defaults, and
  its window opens in the dashboard's own profile. That keeps out your own extensions, extensions
  installed machine-wide and the browser's default apps; only the browser's built-in components and
  any extension that an organization installs by policy still run there.
- **"opening the dashboard in the browser's default profile".** Loadline could not use the
  dashboard's own profile; the rest of the warning says why and what to do. The dashboard still
  opens, in your normal profile. The sign-in cookie set there, like one 0.1.0 set, stays valid in
  that profile until it expires 30 days after it was set, or until the token changes
  ([SECURITY.md](SECURITY.md) says how to change it). A browser from Snap can use the dashboard's
  own profile when `LOADLINE_HOME` names a folder in your home directory, such as `~/work/loadline`,
  but not `~/bin`, `~/snap`, a hidden folder at its top, such as `~/.loadline`, or anything inside
  them. Where Snap confines programs with AppArmor, as on Ubuntu, it keeps its browsers out of those
  and of everything outside your home directory, and Loadline goes by that on every Linux. A Flatpak
  browser that may not use your home folder keeps the dashboard's profile only while it runs, and
  gives no warning.

## Roadmap

Releases are tracked as milestones:

- **0.1.1** is released: see its
  [release page](https://github.com/dsj7419/loadline/releases/tag/v0.1.1) and the
  [CHANGELOG](CHANGELOG.md).
- [**0.2.0**](https://github.com/dsj7419/loadline/milestone/2): accounts by purpose. Each account gets
  a purpose, and project folders are assigned to accounts in the config. `loadline start`, or an
  opt-in `claude` wrapper, launches the account a folder is assigned to; `loadline accounts` adds,
  lists and removes accounts; and the dashboard shows each account's purpose and the API value of
  1% of its weekly limit. Beside that: `loadline token rotate`, an attested SBOM with each release,
  what a session that needs you is waiting on, a warning when a server from an earlier install is
  still running, and fixes for browsers from Snap, Ctrl+C while a server waits to start, and
  failed background sessions.

Ideas that are not scheduled yet carry the
[`idea`](https://github.com/dsj7419/loadline/labels/idea) label; comments on them are welcome.
Issues labelled [`good first issue`](https://github.com/dsj7419/loadline/labels/good%20first%20issue)
are a good place to start contributing; see [CONTRIBUTING.md](CONTRIBUTING.md).

## Trademarks

Not affiliated with Anthropic. Claude and Claude Code are trademarks of Anthropic.

## License

[MIT](LICENSE). The release binaries include third-party software under its own licenses, listed in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
