# Troubleshooting

Start with:

```sh
loadline doctor
```

It changes nothing, marks each line ✔ (fine), ! (a warning) or ✖ (a fault), and says what to do. If
that isn't enough, look your message up below, or [open an
issue](https://github.com/dsj7419/loadline/issues) with what `loadline version` prints.

## Common faults

### A session is missing, or shows only half

It started before the install. Restart it.

### "not wired"

Claude Code's settings don't have what install would write, for example after a change of `port`, or
when an older version wrote them.
Run the `loadline install` that `loadline doctor` names, which repairs that one settings file.

### "loadline" is not found

Its folder isn't on your `PATH`, or the terminal was open before you added it. See
[Install](../README.md#install), step 2. If the install failed, there is no such folder yet: see the
next point.

### Install stops with an error

The message says why. Until an install has worked, type `./loadline` in the folder you extracted, as
in `./loadline doctor`.

- **"config dir … does not exist":** run `claude` once, so that it makes its folder, and install
  again.
- **"it is not valid JSON":** correct the `settings.json` that the message names.
- **The data directory is refused:** the message names what is wrong with it and what to do.
  [SECURITY.md](../SECURITY.md#the-data-directory) lists the reasons.

### loadline start runs nothing

It says why, and ends with 125, 126 or 127. Two messages are common:

- **"names no account; the accounts with labels are …":** `projects` or `LOADLINE_ACCOUNT` has a
  name that no entry in `accounts` has. For your main account, add
  `{ "configDir": "~/.claude", "label": "Main" }` to `accounts`; `loadline accounts add` doesn't
  list it for you.
- **"cannot read the account map":** `config.json` has an error, which the message names. To work in
  the meantime, run `claude` itself: `command claude` in bash and zsh, `claude.exe` or `claude.cmd`
  in PowerShell. It then runs on the account that your shell is set to.

### claude runs on the wrong account

`claude` alone doesn't look at the folder. Type `loadline start`, or [set up the
function](accounts.md#type-claude-as-before) in bash or zsh. If you have, check that the line is in
the profile of the shell you use, and that no alias named `claude` goes past it.

### The models show no tokens or costs

Your settings send Claude Code's telemetry elsewhere, and install left them alone and said so. Or
the telemetry doesn't arrive: look at the doctor's line "OpenTelemetry feed".

### "no Loadline server answers"

Run `loadline open`, or start a session. If the server ends again, `loadline.log` in the [data
directory](how-it-works.md#the-data-directory) says why. If the data directory itself is the reason,
nothing is written there, and the doctor's line "data directory" says why.

### "port 8289 is in use by another program"

Stop that program, or set another `port` in `config.json` and run `loadline install`. If the doctor
speaks of "the default port 8289", it found no valid port in `config.json`, and you may mean another
one. Correct that file first.

### "not this loadline's"

The server that answers runs another version. The doctor says whether `loadline install` replaces
it.

Install leaves a server of another version alone when it can't tell whose it is: it may be an old
version's demo, or belong to another installation. Run `loadline stop` for a demo: it stops it, or
says how to end it. If the server belongs to another installation, set another `port` and run
`loadline install`.

Your own server can look like another installation's, if its token file was replaced while it ran.
Another port doesn't help then. Install names the server's process: end that, and run
`loadline install`.

### "holds the data directory"

One server at a time keeps the history, and a server on another port has it. If you changed `port`,
run `loadline install`. If you started a server with `serve --port N`, run `loadline stop --port N`.
If a server is there and doesn't answer, stop and install name its process: end it if it still runs
a moment later.

### "The history is off"

The server couldn't open or read `loadline.db` when it started, and left it as it is. So the totals
count only since then, and nothing of that goes into the history later. `loadline.log` in the [data
directory](how-it-works.md#the-data-directory) has a line with "history is off" and the reason:

- **"written by a newer loadline":** install that version again.
- **Anything that you can put right,** such as a full disk: do so, and run `loadline stop`. The next
  session starts a server that tries again.
- **The file is damaged:** move `loadline.db` and the files beside it whose names begin with
  `loadline.db-` out of the data directory, then run `loadline stop`. The next server begins a new
  history.

### "This sign-in link has expired or was already used"

Run `loadline open`.

### "This page is from another version than the Loadline server"

The server was upgraded while the page was open. Press **Reload**. Until then the page shows the
last data it could read, and no number of alerts. A page from 0.1.1 or earlier may stand still
without a word; reload it too.

### "A demo runs in the Loadline server's place"

`loadline serve --demo` has your server's port. End it with Ctrl+C or `loadline stop`. Once a Claude
Code session has started your server again, the page goes on by itself. **Reload** shows the demo.

### "The Loadline server sent something this page cannot read"

Press **Reload**. If the message comes back, it is likely a fault in Loadline: please open an issue.

### The dashboard opens with my extensions

It is in your normal profile. Set `browser` to an installed Chromium browser (`brave`, `chrome` or
`edge`), and leave `appWindow` and `browserProfile` at their defaults. It then has [a profile of its
own](how-it-works.md#the-dashboards-browser-profile).

### "opening the dashboard in the browser's default profile"

Loadline couldn't use the dashboard's own profile. The rest of the message says why. The dashboard
works, and its sign-in cookie is now in your normal profile, for 30 days or until you run
`loadline token rotate`.

A browser installed with Snap can use the dashboard's own profile if `LOADLINE_HOME` is a folder in
your home directory, such as `~/work/loadline`. `~/bin`, `~/snap` and hidden folders such as
`~/.loadline` don't work. A browser installed with Flatpak that may not use your home folder keeps
the profile only while it runs, and gives no warning.

## What the doctor checks

| Line | What it says |
| --- | --- |
| `config` | Appears only when something is wrong with `config.json`. After an error, the other checks go by the file's `port`, if it is valid, and by the defaults for the rest. A warning, when several accounts in it lead to one folder; not on macOS, where [each path can have its own sign-in](accounts.md#accounts-you-set-up-yourself). |
| `claude` | `claude` runs, and is 2.1.327 or later. |
| `data directory` | Only you can get at the data directory and Loadline's files in it, and nobody else can replace a folder above it. On Windows, no cloud service keeps it in sync. |
| `token` | The token is there and valid. |
| `settings …` | The settings file has what install would write, or what is missing. |
| `status line …` | A warning, on Windows. Either the status line runs through PowerShell, which starts anew each time; Git for Windows and another `loadline install` avoid that. Or your `PATH` has an entry that isn't a full path, so Claude Code may use another shell than install chose; `CLAUDE_CODE_GIT_BASH_PATH` [settles it](how-it-works.md#status-line). |
| `token in …` | A warning: the settings file holds the token, and it is reached through a link, for example into a repository of dotfiles. Or, on macOS and Linux, others on the computer can read it; on Windows this isn't checked. |
| `shared settings` | A warning: the settings that your accounts share hold a key or another sign-in, so [every account uses it](accounts.md#add-an-account). |
| `transcripts` | A warning: an account that shares the main one's transcripts would delete them earlier. |
| `binary` | The installed program is there. A warning, if it is another version than the `loadline` you typed: your sessions run the installed one. |
| `server` | A server answers on the port. A warning if it has another version, or is a demo. If none answers, what keeps one from starting. After an install, and when the server has ended by itself, ✖ is no fault: start a session, or run `loadline open`. |
| `feeds` | Stands in place of the next four while no server answers, or the doctor can't ask it. |
| `hook feed`, `status line feed`, `OpenTelemetry feed`, `poll feed` | Each of the [four feeds](how-it-works.md#what-loadline-reads) reached the server in the last 10 minutes. Checked while sessions are active. |

When the doctor says that others could read the token, make the file or folder private as it says,
and then run `loadline token rotate`.
