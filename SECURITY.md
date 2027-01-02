# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately, through
[GitHub security advisories](https://github.com/dsj7419/loadline/security/advisories/new), and not
in a public issue. Include the Loadline version (`loadline version`), your operating system, and the
steps that show the problem. You will get an acknowledgment, and updates until it is fixed.

Fixes go into the latest release only.

## Threat model

Loadline runs on one computer, for the user who installed it. It holds metadata about that user's
Claude Code sessions (account emails, organizations and plans, project paths, models, token counts,
costs and states), the ingest token, and the edits it made to Claude Code's settings. It never holds
prompts, responses, tool output or file contents, and credentials only in the two cases below. Two
things that can say something about a prompt or a tool's input it holds in memory only, never on
disk: a session's name, which Claude Code makes from your first prompt when you give none, and the
short form of a waiting permission prompt, which [How it
works](docs/how-it-works.md#what-a-hook-passes-on) describes. Claude Code hands each hook the whole
event, a prompt's text included; the hook process drops all but the listed fields before it sends or
stores anything.

**Credentials.** The backups of `settings.json` hold whatever that file held, an API key in `env`
included: see "Backups of the settings" below. And `loadline accounts add` takes the MCP servers,
which can hold keys and tokens, out of the main account's `.claude.json`. Before and after it copies
them, it also reads the new account's own `.claude.json`, to see which of them are there. It keeps
nothing else of the two files and writes neither. It gives each server to `claude` on its standard
input, and not as an argument or a variable, which other programs could see. It writes none of them
to a file or a log, and shows only their names. `claude` keeps them in the new account's own
`.claude.json`, and they stay there after `loadline accounts remove`: when you replace a key,
replace it there too. With `--no-mcp`, Loadline reads neither file.

What it defends against:

- **Web pages in your browser.** Any page can send requests to `127.0.0.1`. The server refuses a
  request whose `Host` is not `127.0.0.1:<port>` or `localhost:<port>`, and a state-changing
  request whose `Origin` is anything but the dashboard's own, `http://127.0.0.1:<port>` or
  `http://localhost:<port>`, port included. Reading the dashboard's data needs the token or the
  `loadline_ui` cookie, which is `HttpOnly` and `SameSite=Strict`, and sending events needs the
  token, which no page has. The server sends no CORS headers, so a page cannot read its answers,
  and the dashboard runs under a content security policy that allows only its own files.
- **DNS rebinding.** A page that points its own domain at `127.0.0.1` still sends its own name as the
  `Host`, which the server refuses.
- **Other users on the same computer.** The token, the program that every hook runs, the events that
  wait for a server and the history are in a folder that they cannot open. [The data
  directory](#the-data-directory) says how it is kept that way, and where that ends.
- **Other users and the folders above the data directory.** Whoever can delete or rename a folder
  above the data directory, or give themselves the right to, can put a folder of their own, and a
  binary of their own, at the path the hooks run. Install and the server judge each folder above
  the data directory that exists, up to the volume root, and refuse the data directory, naming the
  folder, when anyone else could move one aside. On Windows that is anyone but you, SYSTEM,
  Administrators and TrustedInstaller, the service that installs Windows updates: it runs as SYSTEM,
  and may do anything in the system's own folders, such as `C:\Program Files`. What counts is:
  - on Windows, a folder above it that grants them FILE_DELETE_CHILD, WRITE_DAC (change
    permissions) or WRITE_OWNER (take ownership), or one below the volume root that grants them
    DELETE, by an allow entry of any kind. One for OWNER RIGHTS or CREATOR OWNER names nobody besides
    an owner, who is judged as said below;
  - on macOS and Linux, a folder above it that group or others can write to without the sticky bit.
    On Linux, one that only its group can write to passes when nobody but you is in that group, as
    on Ubuntu, which gives each account a group of its own and lets it write to each folder the
    account makes. `/etc/passwd` and `/etc/group` say who is in it. Where they don't, or the folder
    has an access list (ACL) or may have one that Loadline cannot see, it is refused;
  - everywhere, a folder above it, or the data directory itself, that belongs to anyone else: on
    macOS and Linux anyone but you or root.

  They judge the folders that really hold the data directory as well as those its path names: when
  a junction, a symbolic link or, on Windows, a `subst` drive is on the way, the folders that hold
  where it leads are judged too. A data directory whose path cannot be followed that way is
  refused, since those folders would go unjudged. A folder above it that you may pass through but
  cannot look at, or whose owner or permissions you may not read, is refused for the same reason, and
  so is one that Windows takes for another, as it does when the name ends in a blank, whether or not
  it is made yet. Any other folder not made yet is passed over, since Loadline makes each folder it
  creates private. `loadline doctor` reports the same, for a data directory that does not exist yet
  too, saying that install would refuse to make it. The default location passes, and so does a
  `LOADLINE_HOME` directly in a drive root, such as `D:\loadline`, that you created; one deeper in a
  folder every user can modify, such as `D:\tools\loadline`, does not, so keep it in your user
  profile.
- **Another account's credentials.** A hook runs with its Claude Code session's environment, which
  holds that session's settings `env`: the ingest token in the OpenTelemetry headers, and any API
  key or token you keep there. The server a hook starts, the browser the server opens and the
  `claude` it runs for each account start without the variables of that session: every name that
  begins with `ANTHROPIC_`, `CLAUDE_`, `CLAUDECODE` or `OTEL_` is removed, so one account's key
  never signs in another account's `claude`. The one exception is `CLAUDE_CODE_GIT_BASH_PATH`, which
  holds no credential and without which Claude Code on Windows cannot find a Git Bash installed
  somewhere unusual. Each `claude` gets `CLAUDE_CONFIG_DIR` for its own account, and the main
  account's gets none. They keep the rest of your environment, cloud-provider credentials such as
  `AWS_*`, `GOOGLE_*` and `AZURE_*` included, which a Bedrock or Vertex account's own `claude` may
  need and which do nothing for an account that does not choose that provider. `loadline start` is
  not covered by this: see "The environment of `loadline start`" below.
- **Malformed input.** Ingest request bodies are size-capped and decoded strictly, and ingest is
  rate-limited. The hook handler drops every field outside a short allowlist before anything leaves
  its process.
- **Damage to your settings.** Install and uninstall refuse a settings file that is not valid JSON,
  back it up first, write it atomically, and leave it alone if it changed after you saw the diff, or
  if a link leads its path elsewhere by then. A change saved in the instant between their last check
  and the replacement is still overwritten, and an edit that had to wait for a program to let go of
  the file can overwrite, or be overwritten by, what that program saves.
- **Losing files through an account's links.** `loadline accounts add` puts a link only where
  nothing is, or an empty folder, and writes no file over another. It edits only the account's
  `settings.json` and `config.json`, in the way that install edits settings and with the same
  limits. It sets how long the account keeps transcripts before it links any. `loadline accounts
  remove` removes a link itself and never what it leads to, removes a launcher only if it runs the
  lines that Loadline writes, and deletes no folder. Before each step, both check that `~/.claude`,
  the account's folder and `~/.local/bin` still lead where they led when you saw the steps, and stop
  if one doesn't.

## The data directory

It holds the token, the installed program, the waiting events, the history, the logs, the dashboard's
browser profile and, on macOS or with `LOADLINE_HOME`, `config.json`. Install and the server check it
each time they run, and so does a hook that has to make a missing token. `loadline doctor` checks it
too, and changes nothing.

### Who can open it

- **Windows:** you, SYSTEM and Administrators. The folder has an access list of its own, takes
  nothing from the folder above, and passes its list on to what is in it.
- **macOS and Linux:** you, and root. The folder has mode 0700, which keeps everyone else from all
  that is in it, whatever mode a file there has.

Folders that Loadline has to make on the way to it are made the same way.

### What Loadline puts right by itself

- **A data directory that lets others in** is made private. On Windows, an empty folder that others
  could write to is made anew instead. So is the one with the waiting events if others could write to
  it, and those events are dropped, since a file's name doesn't show who wrote it; install, or the
  server's log, says how many.
- **A file or folder in it with permissions of its own,** on Windows, gets those of the data
  directory. On macOS and Linux, a folder of yours in it whose mode takes a right from you gets mode
  0700; the mode of a file stays. This also gives you back a token or a program that such a
  permission kept you out of.
- **A data directory that keeps you out** lets you in again, if you may change its permissions and
  nobody else gets in by it.
- **The settings files that install edits** hold the token too. On macOS and Linux, install takes
  the rights of group and others off them and off their backups.

Whoever was let in may have read the token. `loadline doctor` says so as long as they are: run
`loadline install`, and then `loadline token rotate`. Once the folder is private again, nothing says
so any more. If you know that others could open it, run `loadline token rotate` all the same.

### What it refuses

Install stops then, and a server doesn't start. The message names the file or folder.

| What | What you do |
| --- | --- |
| The data directory is a link | Set `LOADLINE_HOME` to the folder that it leads to. |
| It holds something that isn't Loadline's, other than what Windows Explorer and the macOS Finder leave in folders | Choose a folder for Loadline alone. |
| It keeps you out, or you may not change who can open it | What the message says; [more below](#known-limitations). |
| Something of Loadline's in it is a link, or has a second name (a hard link) | Remove it, or move it out of the folder if you need what it holds, and install again. |
| Something of Loadline's belongs to anyone but you, SYSTEM, Administrators or TrustedInstaller; on macOS and Linux, to anyone but you or root | The same. If the owner is an account that no longer exists, [see below](#known-limitations). |
| On Windows, you may not read or change the permissions of something of Loadline's; on macOS and Linux, a folder of Loadline's belongs to root and keeps you out | What the message says. It has you remove only what Loadline can make again, or a waiting event, which is lost then. If it has you rename the whole data directory, take nothing back from there unless you know that it is yours. |
| A folder above it could be moved by others, or can't be judged; on Windows, a cloud service keeps it in sync, or its volume has no drive letter | Set `LOADLINE_HOME` to a folder in your user profile that isn't kept in sync. See "Other users and the folders above the data directory" above, and [Known limitations](#known-limitations). |
| On Windows, a folder has to be made anew, and a program holds it open or it has files that aren't Loadline's | Close the program, or move the files out. |
| The browser profile, `browser`, isn't private or isn't a folder | Remove it. Loadline makes a new one, and never repairs an old one. |

### What this doesn't cover

- **A program that already had it open.** Putting the folder right takes nothing away from a program
  of another user that had opened it, or a file in it, before. After a restart of the computer there
  is none.
- **Names.** A file of yours that is named like one of Loadline's, or like a backup of
  `config.json`, counts as Loadline's.
- **Temporary files.** Some that were left behind stay as they are, and `loadline doctor` doesn't
  report them. Loadline never writes into one that it finds. One that is being deleted is
  passed over, and what has to wait for it is put right by the next run.
- **Two runs at once** can leave your own access on a data directory that they refuse. It lets in
  nobody but you.
- **The files in the browser profile,** the dashboard's cookie among them. Loadline checks who can
  open the folder, and neither changes nor reads what the browser keeps there.
- **Settings files that install has no reason to edit** keep their permissions. On macOS and Linux,
  `loadline doctor` reports one that others can read, and gives the `chmod` to run. On Windows
  nothing checks them: they are as open as their folder, which in your profile by default admits
  only you, SYSTEM and Administrators.
- **Access lists on macOS.** One can let others in beside the mode. Loadline goes by owner and mode
  there, and doesn't look at access lists.
- **Folders that a cloud service keeps in sync** are recognized on Windows only, [with
  limits](#known-limitations).

## Out of scope, and known limits

- **Processes running as you, or as an administrator.** They can read the token, the settings and
  the history, and can do anything Loadline can. Loadline does not try to defend against them.
- **What accounts share.** Accounts made with `loadline accounts add` have sign-ins of their own, and
  no wall between them. They reach one set of skills, agents, commands, rules, plugins, transcripts,
  prompt history and file history, through links, and run with one `settings.json`, hooks included.
  Whatever can write these for one account writes them for all: a skill or plugin that a session on
  one account adds or changes is there for the sessions of every other. A key or a cloud provider in
  the shared `settings.json` signs every account in, which `accounts add` and `loadline doctor` warn
  of. They don't warn of a credential in `ANTHROPIC_CUSTOM_HEADERS`, since its name doesn't tell
  whether there is one. An account that must not share these needs Claude Code 2.1.347 or later, a
  config folder that you set up yourself, and a [start with its own
  settings](docs/accounts.md#accounts-you-set-up-yourself). `loadline start` gives every account
  that it chooses, except the main one, the main account's `settings.json`.
- **The environment of `loadline start`.** It starts the `claude` you asked for, with your terminal's
  whole environment but for the few variables that choose the account. An API key or token that is set
  in your shell therefore reaches Claude Code on whichever account it starts, as it does without
  Loadline.
- **Which `claude` and which `loadline` run.** `loadline start` runs the `claude` that `claudePath`
  names, or the first on `PATH`, but none that it finds only through the current folder. Whoever can
  change your `PATH`, or a folder on it, chooses what runs, as for any command. The function that
  `loadline shell-init` prints names the `loadline` that printed it by its full path. Your shell runs
  that function because you put the line into its profile; Loadline edits no profile.
- **No code signature.** The release programs are not signed for Windows or macOS. What vouches for
  them is the attestation of each archive, which
  [How it works](docs/how-it-works.md#check-a-download) says how to check.
- **Arguments of the `claude-NAME.cmd` launchers.** On Windows, cmd.exe reads the arguments of a
  batch file a second time. So an `&` in an argument can start another command, and where another
  program starts the launcher, the name of a variable between percent signs in an argument is
  replaced by its value. npm's `claude.cmd` has the same limit. Give such a text to `claude` on its
  standard input, or type it in a session. The `claude-NAME` script for Git Bash, and the one on
  macOS and Linux, pass every argument on as it is.
- **A process that takes Loadline's port first.** A local process that binds `127.0.0.1:<port>`
  before Loadline starts, such as one run by another user on a shared computer, receives what the
  hooks, status lines and OpenTelemetry exporter send: the ingest token and session metadata, never
  content. Use Loadline on a single-user computer, or set a non-default `port` in the config file
  and run `loadline install` again.
- **The login code on the browser's command line.** To sign the dashboard in, Loadline starts the
  browser with a one-time code in its URL. The code is valid for 60 seconds and only once, but on
  Linux other local users can read a process's command line through `/proc/<pid>/cmdline` while
  the browser starts.
- **The dashboard cookie's scope.** Browsers do not separate cookies by port, so the `loadline_ui`
  cookie, set for `127.0.0.1`, goes to every port on `127.0.0.1` that the browser visits in the
  profile that holds it. In the dashboard's own profile, which a Chromium app window opens in by
  default, that is only Loadline's own pages, unless you browse elsewhere in that window. The
  browser starts there with `--disable-extensions` and `--disable-default-apps`, which keep your
  own extensions, extensions installed machine-wide and the browser's default apps out of that
  profile. The browser's built-in components still run there, and so does any extension that an
  organization installs by policy, which Chromium applies even with `--disable-extensions`. Such an
  extension may read the dashboard and its cookie, as it may any page it has access to. In your
  normal profile, with `browser: auto`, Firefox, a batch file, a tab, `browserProfile: default` or
  a browser from Snap when the data directory is where AppArmor would keep it out, as the default
  one is, it is every local page you open there. A cookie set in your normal profile earlier, by
  0.1.0 or by an open that fell back to it, stays valid there until it expires 30 days after it was
  set, or until the token changes. It does not rotate: it is derived from the token and changes only
  with it. To change both, run `loadline token rotate`: it stops the server if one runs, and changes
  the token in the data directory and the OpenTelemetry header of each settings file it was
  installed into, so every dashboard sign-in made with the old token ends. Give it the same
  `--config-dir` flags you gave `loadline install`, so that every installation's settings take the new
  token; a session still running keeps sending the old one until it restarts.
- **Opening once per login.** `openOnStart: once_per_login` opens the dashboard on the first server
  start after the computer boots, not after each sign-in.
- **A refused server.** A server that refuses its data directory writes no log there, since it
  writes nothing into a folder it refused. A server a hook starts therefore says why only through
  `loadline doctor`, which reports the same refusal, and `loadline serve` run by hand prints it on
  its standard error. The hooks go on running the binary that is there.
- **A linked settings file.** When `settings.json`, the config folder that holds it, or a folder
  above that such as a linked home folder, is a link, for example into a dotfiles repository (a
  symbolic link, or on Windows a junction), install writes the token into the file it ends up in,
  and committing that repository would publish it. `loadline doctor` warns about the link nearest
  the file. It leaves out the folders straight under the root, such as `/var` on macOS, whose links
  are the system's own layout.
- **Claude Code's own writes.** Claude Code rewrites `settings.json` when you change a setting, with
  permissions of its own choosing, which can let group or others read the token again. On macOS and
  Linux `loadline doctor` reports a settings file whose mode lets them in.
- **Stopping the server.** Whoever can read the token can also stop the server, with `loadline
  stop` or the request it sends, which takes the token and never the dashboard cookie. On macOS and
  Linux the token is in `settings.json`, which Claude Code may leave readable by others, as the
  item above says. The cost is availability alone: while no server runs, the hooks spool their
  events, and a session that starts, or that draws its status line, starts the server again. Install
  stops a running server the same way to hand it over to the binary it put in place. Run from an
  administrator's shell, or as root, it starts none in its place, so that neither the server nor
  the `claude` it runs keeps those rights.
- **Backups of the settings.** Each backup is a copy of the whole file, so it holds the token and
  whatever else was in it, such as an API key in `env`. Backups stay after an uninstall. When you take
  a key out of `settings.json`, delete the backups that still hold it. Of the files beside a
  settings file that have the name of a backup of it (`settings.json.loadline-20261121-093005.bak`),
  install and uninstall keep three: the one they just made, if they made one, and the newest others
  by the time in the name. They go by the name alone, so a file of your own with such a name is
  removed like a backup. An edit that fails removes no backup but its own, and keeps that one when the
  settings file has changed meanwhile or cannot be read, so there can be more than three until the
  next edit goes through. The error names every file that stays, also the new settings
  (`.settings.json.loadline-….tmp`) when another program kept them from being removed. On Windows,
  all these files have the permissions that their folder passes down, even where the settings file
  has stricter ones of its own.
- **The shell Claude Code uses on Windows.** Install quotes the status line for Git Bash when it
  finds Git Bash where Claude Code looks for it, in this order: the file `CLAUDE_CODE_GIT_BASH_PATH`
  names if it is a bash or sh that exists, `C:\Program Files\Git` or `C:\Program Files (x86)\Git`
  (those paths exactly, wherever `%ProgramFiles%` points), or the `bin` folder beside the folder
  that holds the first `git.exe` on `PATH`. Otherwise it quotes it for PowerShell. A per-user Git
  in `%LOCALAPPDATA%\Programs\Git` therefore counts only through its `git.exe` on `PATH`, as it
  does for Claude Code. Inside Git Bash or another MSYS shell (where `MSYSTEM` is set), install
  and `loadline doctor` leave out of `PATH` the folders that such shells put in front of it: every
  entry up to the last `usr\bin` that holds `msys-2.0.dll` and has `%SystemRoot%\System32` after
  it. Where there is none, they leave out `usr\bin`, `usr\local\bin` and the environment's `bin`,
  such as `mingw64\bin`, under the shell's root, the folder above the first `usr\bin` on `PATH` that
  holds `msys-2.0.dll`. Git's `mingw64\bin` holds a `git.exe` with no `bash.exe` beside it, and a
  Claude Code started from PowerShell, cmd or the Start menu sees it only when the Windows `PATH`
  holds it too, so install chooses the same shell whichever terminal it is typed in, with these
  exceptions. A Git with `bash.exe` beside it counts even when only the shell or its profile puts it
  on `PATH`. So does a `git.exe` without one in `~\bin`, which Git Bash adds behind its `usr\bin`.
  And when the Windows `PATH` itself holds a `usr\bin` with `msys-2.0.dll` and a `System32` anywhere
  after it, a `git.exe` without `bash.exe` beside it ahead of that `usr\bin` is left out. Running
  install from PowerShell or cmd avoids all of them. A folder whose `git.exe` has `bash.exe` beside
  it is never left out, as MSYS2's `usr\bin` with git from pacman: on a machine whose only Git is
  MSYS2's, with that folder on the Windows `PATH`, it is the bash Claude Code uses. MSYS2's default
  shell does not show the Windows `PATH`, so there that git counts even when the Windows `PATH`
  lacks it, as in 0.1.0, and a per-user Git on the Windows `PATH` is not found; running install from
  PowerShell or cmd, or setting `CLAUDE_CODE_GIT_BASH_PATH` in the settings file's `env`, settles
  that. A Claude Code started from Git Bash does see the folders in front, and with Git in neither
  `Program Files` folder it may then use PowerShell for a status line install quoted for Git Bash;
  setting `CLAUDE_CODE_GIT_BASH_PATH` in the settings file's `env` makes Claude Code and install use
  Git Bash whichever terminal starts them. Claude Code resolves a `PATH` entry that is not absolute,
  such as `cmd` or `\cmd`, against each session's own working directory, which install cannot know,
  so install skips such entries, and `loadline doctor` warns when one of them leads to a `git` from
  the folder it runs in ahead of the first absolute folder that holds `git.exe`, though inside an
  MSYS shell not of one ahead of such a `usr\bin` on the Windows `PATH`. Claude Code's own lookup can
  still differ in other ways install cannot know: it searches each session's working directory
  first, and through `PATHEXT` a `git.cmd` or `git.bat` earlier on `PATH` can win. In such a setup
  the status-line command can run under a shell it was not quoted for; setting
  `CLAUDE_CODE_GIT_BASH_PATH` settles the shell for every session. Which PowerShell Claude Code
  uses without Git Bash is not documented; when Loadline runs your status line for PowerShell, it
  uses PowerShell 7 (`pwsh`) if it is on `PATH`, and Windows PowerShell otherwise.
  `loadline doctor` warns when the status line uses the PowerShell form, but cannot tell which shell
  Claude Code will actually use.

## Known limitations

These limits of the data-directory checks each need a setup you chose, such as a `LOADLINE_HOME`
outside your profile, or an unusual profile. The default location (`%LOCALAPPDATA%\loadline` on
Windows) on a standard profile meets none of them. Each one either fails closed, refusing to run,
or is narrow.

- **A data directory that keeps you out.**
  - *What it takes:* a `LOADLINE_HOME` folder whose own permissions keep you out in a way Loadline
    cannot undo without letting anyone else in: they deny you the right to list it, or they do not
    let you change them, as on a folder that Administrators own and Loadline now runs without
    elevation for, one that belongs to another account, or one whose OWNER RIGHTS entry withholds
    that from its owner. Permissions that only leave out your right to list it, on a folder you may
    change, do not count, in whatever folder it is: install and the server let you back in.
  - *Impact:* install, the server and `loadline doctor` refuse it, and leave its permissions as they
    were, but for your own access, which two runs at once may leave there.
    - One that denies you the right to list it, on a folder you may change: "\<folder> keeps you out,
      and Loadline cannot let you back in without widening who else may use it; it belongs to
      \<owner>: you or an administrator can reset it with icacls "\<folder>" /reset, then run loadline
      install". You need no administrator for that. Where the folder above lets other users in, so that
      the reset would let them into the directory too, the message goes on: "then loadline token rotate
      with the same --config-dir flags as install, since whoever it let in may have read the token".
    - One that keeps you from listing it, or that you may list but not change, as on a folder that
      Administrators own or whose OWNER RIGHTS entry withholds the right to change it: "\<folder>
      keeps you out, and Loadline cannot let you back in without widening who else may use it", or
      "\<folder> cannot be made private, since you may not change who may use it", then "it belongs to
      \<owner>: set LOADLINE_HOME to a folder of your own; or rename this one and run loadline install,
      which makes a new, private one and leaves this one as it is; or, if this one is yours, have an
      administrator \<take it over>, then run loadline install". Renaming it needs no administrator and
      keeps everything in it.
    - The take-over is the two commands "run takeown /f "\<folder>" /a and then icacls "\<folder>"
      /reset" where the folder above is private, which is enough there and clears any denial on the
      list; elsewhere, where a reset would leave you less than Loadline needs, it is in words: "take
      it over for Administrators with takeown /a, take off whatever denies you access, and give you
      full control of it and all it holds with icacls". A `/grant` alone would leave a denial in
      force, and a reset can be refused to an administrator where the owner may not change the list.
    - When its owner cannot be read either, as on a folder that gives you nothing, the sentence says
      "its owner cannot be read" in its place.
    - A path that holds `"`, `%`, `$`, `!`, a backtick, a typographic double quote, a control
      character or a line or paragraph separator, which a shell would read as another path, or a
      format character, such as a bidirectional override or a zero-width space, which shows another
      path than the command acts on, gets no command to paste: the sentence names the tool and the
      folder instead, by the same rule as the take-back below. On macOS and Linux a backslash does
      too, which fish reads as an escape even in single quotes.
    - On macOS and Linux the command gives the folder alone to you, with
      `sudo chown <you> '<folder>'`. Install then judges the owner of each of Loadline's files in it.
  - *Mitigation:* use the default. Otherwise set `LOADLINE_HOME` to a folder of your own, or have an
    administrator do what the message says, then run `loadline install`. Do not take over a folder
    that belongs to another account: `takeown /a` gives it to Administrators, whom Loadline trusts,
    so install would not refuse it afterwards; set `LOADLINE_HOME` to a folder of your own instead.
- **Cloud and deduplicated files.**
  - *What it takes:* on Windows, a data directory in a folder that a cloud service keeps in sync,
    such as a OneDrive folder.
  - *Impact:* install, the server and `loadline doctor` ask Windows, through its Cloud Files API,
    whether the data directory is in such a folder, and refuse it when Windows says it is, naming
    the folder and the service: the token and the binary every hook runs would otherwise be copied
    to the cloud. This fails closed, and is tested against a folder registered with Windows as a
    sync root, as a cloud service registers the folder it keeps in sync. Only that answer refuses:
    where Windows cannot answer, as on a file system its cloud filter does not serve, the other
    checks judge the data directory alone, and a service that keeps a folder in sync without
    registering it with Windows goes unseen, as does any on macOS and Linux. A reparse point among
    Loadline's files is refused in words that say what it is: a link, a file kept in sync with the
    cloud, or a reparse point of a kind Loadline does not know. A volume with data deduplication
    works: they take a deduplicated file for the ordinary file it is.
  - *Mitigation:* use the default, which is outside OneDrive, or keep `LOADLINE_HOME` inside your
    profile and out of such folders.
- **Volumes without a drive letter.**
  - *What it takes:* a `LOADLINE_HOME` on a volume that Windows gives no drive letter to, whether
    its path names that volume or a link on the way leads there. Examples are some RAM disks,
    container mounts and network redirectors.
  - *Impact:* Windows names the folders that really hold the data directory there only by the
    volume's GUID name (`\\?\Volume{…}\`), which Loadline judges no folder by. Install, the server
    and `loadline doctor` refuse it, and say why: "\<folder> is on a volume Windows gives no drive
    letter to, as some RAM disks, container mounts and network redirectors are, so Loadline cannot
    check the folders that hold it: set LOADLINE_HOME to a folder on a disk with a drive letter,
    such as one in your user profile". A `LOADLINE_HOME` that is itself written with a GUID name is
    refused before that, as it must begin with a drive or a share. This fails closed.
  - *Mitigation:* use the default, or set `LOADLINE_HOME` to a folder on a disk with a drive
    letter, such as one in your user profile.
- **Members of your group that Loadline cannot see.**
  - *What it takes:* on Linux, a folder above the data directory that your own group can write to,
    and somebody else who has the group's rights, or can take them, without `/etc/passwd` and
    `/etc/group` showing it. Examples are an account from a directory service, such as LDAP, an
    administrator of the group (`gpasswd -A`), anyone who knows a password set for the group, and a
    program that still runs from when its account was in the group.
  - *Impact:* Loadline takes the folder for one that only you can write to, though the other account
    could move the data directory aside. It looks when the server starts and when you run a command
    such as `loadline install` or `loadline doctor`, so it sees an account that joins the group
    later only then. The other way round, when your own account or group comes from a directory
    service, Loadline refuses the folder, even if nobody but you is in the group. This fails closed.
  - *Mitigation:* take that right from the group, with `chmod g-w ~/.local ~/.local/state` for the
    default location. When Loadline refuses a folder of yours, its message gives the command.
- **Folders owned by an old account or a group.**
  - *What it takes:* the data directory, one of Loadline's files, or a folder above the data
    directory, that belongs to anyone but you, SYSTEM, Administrators or TrustedInstaller, or on
    macOS and Linux to anyone but you or root. One case is the SID of an account that no longer
    exists, after a profile was migrated or restored. Another is a domain group.
  - *Impact:* install, the server and `loadline doctor` refuse the data directory, naming the
    folder and its owner, since that owner can always change who may use it. On such a profile the
    default location can be refused too.
  - *The repair Loadline offers (Windows):* when the owner is an account this computer no longer
    has, and the folder is in your user profile, the message ends with the command that takes it
    back: "…; it belongs to an account this computer no longer has, as after a profile was moved
    or restored: if the folder is yours, run takeown /f "\<folder>" and then loadline install".
    - The command names the folder where it really is, every link followed and every short 8.3
      name in full: the folder Loadline checks is in your profile, and the one `takeown` takes.
    - For the data directory, or one of Loadline's files in it, the dashboard's browser profile
      and a file Loadline is still writing among them, the command names the data directory and
      adds `/r`, which takes all it holds too. It does so only while `takeown /r` would reach
      nothing else. The data directory must hold nothing at its top but Loadline's own entries and
      the files the system leaves there. Nothing anywhere below it, the files the browser keeps in
      its profile and those Loadline is still writing included, may be a reparse point of any
      kind, such as a junction or a symbolic link, or a file with a name outside the data
      directory, a hard link: `takeown /r` would follow either out of it. Nor may any folder below
      it be one you may not list, or anything in it be one Loadline cannot look at, since either
      could hide one. To tell, Loadline lists the tree and looks at each entry's attributes,
      reading no file's content and changing nothing.
      Otherwise the command names what the message reports alone, the data directory or the file
      or folder in it, without `/r`, and calls a file a file: "if the file is yours, run takeown /f
      "\<file>" and then loadline install". A folder above the data directory never gets `/r`.
    - A path that holds `"`, `%`, `$`, `!`, a backtick or a typographic double quote, which
      Command Prompt or PowerShell would not take as written, or a control or format character
      (such as a zero-width space or a right-to-left override) or a line or paragraph separator,
      which a terminal would not show as it is, gets the tool's name instead of a command to paste.
    - An account counts as gone only when Windows is sure: it reports the account deleted, or it
      names no account for a SID of this computer's own accounts. A SID of another domain that it
      cannot name, as when no domain controller answers, may be an account that still exists: the
      message names it as "an account this computer cannot name right now" and offers nothing.
      Nothing is offered for a group or any other account that exists, nor on macOS and Linux.
    - Nothing is offered for a folder outside your profile either. Loadline places each folder
      where it really is, every link followed and every short 8.3 name in full, and takes it for
      your profile, or a folder in it, only when the path Windows resolves it to is your profile's,
      letter for letter, and the folder there has your profile's file identity. So neither a link,
      a short name, a folder beside the profile whose name differs from it only in letters that
      Unicode folds together and Windows keeps apart, such as the micro sign and the Greek mu, nor
      the profile's copy on a cloned disk left attached can make a folder outside the profile pass
      for one in it.
  - *Mitigation:* use the default on a standard profile. Otherwise, if the folder or file is yours,
    run the command the message offers, or take ownership of the folder or file it names yourself
    (for example `takeown /f <folder>`), and run `loadline install`.
