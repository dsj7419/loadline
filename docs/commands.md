# Commands

These are the commands you type:

| Command | What it does |
| --- | --- |
| [`loadline start`](#start) | Runs `claude` on the account that the folder belongs to. |
| [`loadline open`](#open) | Opens the dashboard, and starts the server first if none is running. |
| [`loadline status`](#status) | Prints accounts and sessions as a table. |
| [`loadline doctor`](#doctor) | Checks the setup, and changes nothing. |
| [`loadline accounts`](#accounts) | Adds, lists or removes accounts. |
| [`loadline install`](#install) | Connects Loadline to Claude Code. |
| [`loadline uninstall`](#uninstall) | Takes it out again. |
| [`loadline stop`](#stop) | Stops the server. |
| [`loadline serve`](#serve) | Runs the server in your terminal, or the demo. |
| [`loadline token rotate`](#token-rotate) | Changes the secret that guards the server. |
| [`loadline shell-init`](#shell-init) | Prints the line that makes `claude` go through `loadline start`. |
| `loadline version` | Prints the version. |
| `loadline help` | Lists the commands. |

Every command says how it is used with `-h`, but for `start`, which hands `-h` on to `claude`.

**Exit codes:** 0 when it worked, 1 when it didn't, 2 when the command was typed wrong. `start`,
`hook` and `tap` have their own.

**Questions:** `install`, `uninstall`, `accounts add` and `accounts remove` show what they are about
to do and ask first. `--dry-run` shows it and stops there. `--yes` doesn't ask. If you say no or
press Ctrl+C, none of it is done, and the exit code is 1. What Loadline [puts right by
itself](../SECURITY.md#what-loadline-puts-right-by-itself) in its data directory comes before the
question, and stays.

## start

```text
loadline start [anything claude takes]
```

Runs `claude` on the account that the current folder belongs to, and says which one that is.
[Accounts](accounts.md#how-loadline-start-chooses) says how it chooses. It has no flags of its own:
everything after `start` goes to `claude`. What it says itself starts with `loadline:` and goes to
stderr, so it doesn't mix with claude's output.

It ends with claude's exit code. When `claude` did not run, the code is one of these:

| Code | Why |
| --- | --- |
| 125 | Loadline refused before it started `claude`: it could not be sure of the account, or can't hand on one of your arguments. The message says what to correct. |
| 126 | `claude` is there, but can't be run, or Loadline refuses it. |
| 127 | There is no `claude`. |

## open

```text
loadline open
```

Opens the dashboard in the [browser you chose](configuration.md#browser), signed in. If no server is
running, it starts one. It doesn't do that [while another version is
installed](how-it-works.md#upgrade-or-go-back) that could not read the history afterwards.

## status

```text
loadline status
```

Prints the accounts and the sessions that have not ended. It exits 1 when no server is running. When
a demo has the port, a note on stderr says that what it shows is made up.

## doctor

```text
loadline doctor [--config-dir DIR]...
```

Checks the setup, the server and what reaches it. It marks each line ✔, ! or ✖, and exits 1 when a
check fails. [Troubleshooting](troubleshooting.md#what-the-doctor-checks) explains the lines.

## accounts

```text
loadline accounts add NAME --purpose TEXT [--label TEXT] [--no-mcp] [--dry-run] [--yes]
loadline accounts list
loadline accounts remove NAME [--dry-run] [--yes]
```

- `add` sets up `~/.claude-NAME` as an account that shares the main account's files. Run again, it
  finishes or repairs the setup. NAME is 1 to 16 lower-case letters and digits, and starts with a
  letter. `--label` sets the name that the dashboard shows; without it, that is NAME with a capital.
  `--no-mcp` copies no MCP servers.
- `list` shows what each account is for, its folder, whether it shares the main account's files, and
  how many entries in `projects` belong to it.
- `remove` takes an account apart from the main one again. Its folder stays.

See [Accounts](accounts.md).

## install

```text
loadline install [--config-dir DIR]... [--port N] [--dry-run] [--yes]
```

Connects Loadline to Claude Code through `~/.claude/settings.json`. [What install
changes](how-it-works.md#what-install-changes) lists every edit. Running it again brings everything
up to date, and leaves alone what already is. If you can't type `loadline` yet, it ends with the
folder to add to your `PATH`, and the full path to run Loadline by until then.

- `--config-dir` names another Claude Code config folder. Give it once for each. Don't name an account
  made with `loadline accounts add`: [it has the hooks
  already](accounts.md#accounts-you-set-up-yourself).
- `--port` points Claude Code's telemetry at another port than the one in the config file.

## uninstall

```text
loadline uninstall [--config-dir DIR]... [--dry-run] [--yes]
```

Takes out what install put into the settings, and restores your status line. Give it the same
`--config-dir` flags as install. The data directory and the config file stay.

Two things stay in the settings once you changed them by hand: a status line that begins with
Loadline, and telemetry settings with a header of yours in them. The last lines name what of that
still leads to Loadline. Take it out yourself before you delete the program, and also any hook or
status line of your own that calls `loadline`: uninstall doesn't look for those.

## stop

```text
loadline stop [--port N]
```

Asks the server to stop, and waits until it has. It exits 0 when no server is running, too. `--port`
is for a server that you started with `serve --port`.

This doesn't keep the server down: it comes back when a Claude Code session starts, or when a running
one draws its status line.

## serve

```text
loadline serve [--port N] [--no-open] [--demo]
```

Runs the server in your terminal. You seldom need it, since Claude Code sessions start the server in
the background. It ends with Ctrl+C, with `loadline stop`, or by itself `idleExitMinutes` after the
last live session. If a server or a demo already has the port, it says so and ends at once. The exit
code is 0, but with `--demo` it is 1.

- `--demo` shows a made-up computer. It takes no events and never runs `claude`. What you dismiss or
  turn on in its page ends with the page, and changes nothing in your own dashboard.
- `--no-open` doesn't open the dashboard.
- `--port` listens on another port than the one in the config file. The demo needs it when your own
  server is running.

## token rotate

```text
loadline token rotate [--config-dir DIR]...
```

Changes the [token](how-it-works.md#the-token) and ends every dashboard sign-in. It writes the new
token to the data directory and into each `settings.json`. A server that runs is stopped first, and
started again afterwards. From an administrator's terminal, or as root, it stays stopped: run
`loadline open` from a normal one. Give it the same `--config-dir` flags as install.

A session that is running keeps sending the old token. Until you restart it, its token counts and
costs are not recorded.

## shell-init

```text
loadline shell-init bash|zsh
```

Prints a shell function named `claude` that calls `loadline start`. [Type claude as
before](accounts.md#type-claude-as-before) says where it goes.

## Commands that Claude Code runs

Install puts these two into Claude Code's settings. You don't type them.

- `loadline hook` reads a hook's event and passes the fields that Loadline uses to the server. It
  prints nothing, and always exits 0.
- `loadline tap [--print | --run CMD | --run-b64 CMD]` stands in front of your status line. It
  passes the input on to your command and sends the fields that Loadline uses to the server.
  `--print` prints a status line of its own. `--run` runs your command, and `--run-b64` takes it
  encoded as base64url. With these two it exits with your command's code. Given options or a command
  that it cannot read, it passes the input through and exits 0, so your status line never goes blank.
