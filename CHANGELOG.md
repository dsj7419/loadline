# Changelog

All notable changes to Loadline are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `loadline start` runs `claude` on the account that the current folder is assigned to, and says
  which one that is. What you type after it goes to `claude`. In a folder that is assigned to none,
  `claude` runs as it does without Loadline. `LOADLINE_ACCOUNT=LABEL` names the account for one
  start. When Loadline can't be sure of the account, it says why and runs nothing. (#28)
- `config.json` takes `purpose`, which says what an account is for, and `projects`, which assigns
  folders to accounts by pattern. Without either, Loadline works as before. (#27)
- `loadline shell-init bash` and `loadline shell-init zsh` print a shell function that makes `claude`
  go through `loadline start`. It is there only if you add a line to your shell's profile, which
  Loadline never edits. (#29)
- `loadline accounts add NAME --purpose TEXT` sets up another Claude Code account, `~/.claude-NAME`,
  that signs in for itself and shares the main one's skills, agents, commands, rules, plugins,
  `CLAUDE.md`, prompt history, transcripts and file history. Where Claude Code's own install is in
  `~/.local/bin`, it writes launchers, `claude-NAME`, that start `claude` on the account with the
  main account's settings. It has the account keep transcripts at least as long as the main one
  does, copies your MCP servers, and enters the account in `config.json`. It shows every step first,
  and overwrites nothing that it did not make: it stops, or leaves the file and says so. Run again,
  it finishes or repairs a setup. It asks you to run `loadline install` first when the installed
  Loadline is another version. `loadline accounts list` lists the accounts and what each is for.
  `loadline accounts remove NAME` takes the links, the launchers and the entry out again. A link
  that the main account itself goes through stays, and then the entry does too. The account's folder
  stays, with the keys of the MCP servers that `claude` keeps there, and no file of yours is
  deleted. (#30)
- `loadline doctor` warns when an account that shares the main account's transcripts can delete them
  earlier than the main account does, and when an API key or another credential in the shared
  `settings.json` signs every account in. (#30)
- `loadline doctor` warns when several accounts in `config.json` lead to one folder, by a link for
  instance, and names them. Two such entries stay two accounts on the dashboard, with the folder's
  sessions now on one and now on the other. There is no such warning on macOS, where each path can
  have a sign-in of its own. (#208)
- `loadline install` ends by saying how to run Loadline when no `loadline` is on your `PATH`: which
  folder to add, and the full path to run it by until then. It leaves `PATH` as it is.
- A session in **Needs you** shows what it is waiting on, beside how long it has waited: the tool it
  asks to use, a question, or the reason when Claude Code names no tool. For a permission request it
  adds a short form of what the request is for, such as `Edit …/src/main.go`: a file's name and the
  folder it is in, a command's program name, or a web address's host. The time counts from the
  latest prompt, so a new one starts the clock again and the row flashes briefly, in a tint that
  leaves its text readable in both themes. The detail panel has a new **Waiting on** field, and the
  session's alert says it too. The short form is worked out in the hook process; the rest of the
  tool's input never leaves it, and Loadline keeps the short form in memory only, never on disk. (#74)
- Each account card shows what the account is for, in your own words. A session that runs on a
  different account than the one its project is assigned to carries a quiet note saying so, and the
  detail panel names the assigned account and the pattern that set it. A subscription card also
  estimates what one percent of its weekly limit is worth, in list-price dollars — reckoned from
  this computer's calls alone, so use on claude.ai or on another computer makes it read low. (#31,
  #32)
- A session whose process has exited can be dismissed from the dashboard: **Dismiss** hides it until
  its state changes or the dashboard sees it run again. A line below the sessions says how many are
  dismissed, and shows them, each with a **Restore** button. The browser remembers a dismissal over
  a reload. Before, the session stayed in the list until it expired. (#77)
- `loadline token rotate` changes the ingest token and ends every dashboard sign-in. It writes a new
  token to the data directory and into the OpenTelemetry headers of each `settings.json` it was
  installed into, so a page must sign in again. A server that runs is stopped first, and started
  again afterwards unless the terminal is an administrator's or root's.
  Give it the same `--config-dir` flags you gave `loadline install`, so that every installation
  takes the new token. A session already running keeps sending the old token, so its token counts
  and cost are not recorded, until it restarts. If it cannot be sure that no server still takes the
  old token, it says why and how to finish, and exits 1. Ended with Ctrl+C, it says whether the token
  has changed and what to run. (#63, #347)

### Changed

- Loadline needs Claude Code 2.1.327 or later, where it took 2.1.300 before, and `loadline doctor`
  fails for an older one. That is the first version to which `loadline accounts add` can give your
  MCP servers without their keys on a command line. With an older one and servers to copy, it stops
  before it changes anything; `--no-mcp` leaves them out.
- With `-h` or `--help`, every command prints how it is used to standard output, so that it can be
  piped, and writes its flags as you type them, such as `--dry-run`. Most wrote it to standard error,
  with `-dry-run`, and `loadline hook -h` printed nothing. `loadline start` passes both on to `claude`.
- When the data directory or a settings file lets other users in, `loadline doctor` now adds that,
  once it is private again, you should run `loadline token rotate`, since whoever it let in may have
  read the token. (#63)
- On Windows, the advice for a data directory that keeps you out is to reset its permissions. Where
  that would let other users in, as on a second drive, it now adds that you should run
  `loadline token rotate` afterwards. (#63)
- When no server answers on the configured port, but one on another port holds the data directory,
  `loadline doctor` and `loadline stop` name that one and say how to stop it. For one that a change
  of `port` left on the old port, the doctor says to run `loadline install`, which moves it or says
  what to do instead. (#91)
- `loadline install` hands over a server that an earlier install left running on the configured
  port, even when it has nothing else to do. It knows such a server by its version. A server that
  may be a demo from 0.1.1 or earlier, or another installation's, is left running, and install says
  so, and what to do instead. `loadline doctor` warns about a server of another version, and says
  what install will do with it. (#33)
- 0.2.0 keeps the history in a format that 0.1.0 and 0.1.1 cannot read. So while another version is
  installed, `loadline serve` and `loadline open` do not start a server that would change the format:
  they leave the history as it is and tell you to run `loadline install` first, and which version
  that installs. `loadline doctor` warns when the installed Loadline is another version than the one
  you run.
- The README is shorter, and the details have pages of their own in `docs`. The release archives
  hold these pages too, and SECURITY.md, CONTRIBUTING.md and CODE_OF_CONDUCT.md.
- When a server does not take the installation's token, install says how to go on, and not only that
  it left the server running. If that server holds the data directory, as your own does when its token
  file was replaced while it ran, install names the process to end. (#33)
- `loadline doctor` warns when a demo answers on the configured port, where it keeps the server from
  starting, and says how to stop it. It used to report the demo as the running server. (#33)
- `loadline status` says so when what it shows is a demo's made-up accounts and sessions, and how to
  end the demo. It used to show them as if they were yours. The note is on standard error, so the
  table can still be piped.
- `loadline doctor` says so when another program has the configured port, and what to do. It used to
  say that the next session starts the server there. (#33)
- `loadline uninstall`, run with no `--config-dir`, now ends by noting that it reached only the
  default Claude Code config directory: if you installed Loadline into other config directories, run
  it again with the same `--config-dir` flags you gave `loadline install`, or sessions there keep
  using Loadline.
- An account's `label` in `config.json` can no longer hold a control character, such as a line break
  within it, or a hidden format character, such as a zero-width space or a right-to-left override:
  it could make the text around it read as something else. Loadline refuses such a config and names
  the character. An upgrade stops there: `loadline install` changes nothing and leaves the old
  server running until you correct the label. With `--port`, too, install now stops there, for any
  config that Loadline cannot load; before, it stopped the old server, and the new one could not
  start. The two joiners, U+200C and U+200D, are still taken, as joined emoji and words in Persian
  and several Indian scripts need them. The flags of England, Scotland and Wales are refused, though
  0.1.1 took them: they are spelled with hidden characters that can carry invisible text. (#134)
- When `config.json` holds `accounts` twice, the last list replaces the first one whole. An account
  in it used to take what it left out, such as its label, from the first list's account at the same
  place. (#133)
- The error for a value of the wrong type in `config.json` names its key and what it must be, as
  `accounts[1].label: must be a string, not a number`, instead of a type in Loadline's code. (#133)
- `loadline install`, the server and `loadline doctor` refuse a `LOADLINE_HOME` below a folder that
  you may pass through but not look at, and name that folder. Until now they passed over it, although
  someone else might have been able to move the data directory aside through it. The default location
  isn't affected. (#90)

### Fixed

- The dashboard colors the weekly limit and a session's context bar by `alerts.weeklyPct` and
  `alerts.contextPct`, so each turns red where its alert fires, and amber from five sixths of that.
  The percentages were fixed, whatever `config.json` said. (#137)
- With `retentionDays` below 30, the totals on the dashboard go back no further than the history, and a
  restart of the server no longer changes them. Until it restarted, they also counted older days.
  For a month after the clocks go back, a restart late in the evening no longer takes up to an hour
  from the 30-day total either.
- The server starts quickly with a long history. Its time to take the sessions back in grew with the
  square of their number: on one computer, 3,000 sessions took 2.6 seconds and 9,000 took 80, which is
  what many sessions a day and a high `retentionDays` come to. Until it was done, the dashboard had
  nothing to show, and what status lines reported was dropped. 9,000 now take 0.025 seconds.
- The tokens left in a session's context go by the same window as the percentage beside them. From
  Claude Code 2.1.336 on, that is the window at which it compacts the conversation, and a session at
  75% of a 400K window was shown with 700k left, counted from the model's 1M. It now reads `about
  100k left`, worked out from the percentage. Below 6%, which is too little to tell the window by,
  no number is shown.
- While it reconnects, the dashboard says `Reconnecting. Showing the last update.` It used to dim the
  page, with no more than a word in the header to say why. A page that is out of date is no longer
  dimmed, which made its text hard to read; the line that says so stays in sight as you scroll.
- The number of alerts in the dashboard's header is no longer orange, the color of a session that
  waits for you, whatever the alerts are about. The **On credits** badge is amber, as its alert is,
  and no longer red. **On** beside the notifications button is easier to read.
- On the dashboard, a long account label no longer hides a session's name, nor a long plan its
  account's label. In a narrow window, a label of 31 characters left three letters of the name, and a
  wider one could leave none. What stands first now keeps room for about ten letters, and a label or a
  plan that would take it is cut, with an ellipsis. A session's details show the whole label, and a
  card's tooltips the label and the plan.
- The tooltip of a window's pace reads `Using 1.4 times the rate that would reach 100% at reset.` It
  used to say `1.4× faster` than that rate, which would be more.
- Only zero reads `0%`, and nothing short of 100 reads `100%`, on the dashboard, in its alerts, in
  `loadline status` and in Loadline's own status line. What used to round to them reads `<1%` and
  `>99%`. In the same way, a limit's rise reads `<0.1%/h` for `+0.0%/h`, and its pace `<×0.1` for
  `×0.0`. Alerts and `loadline status` now round half a percent up, as the dashboard does.
- Turning the dashboard's desktop notifications on or off now applies to all its open tabs. The others
  used to keep their own setting until they were reloaded, so one could go on notifying.
- The dashboard no longer says `No alerts` before it has heard from the server.
- A dashboard left open from `loadline serve --demo` no longer shows your own sessions once your server
  runs in the demo's place, nor does your own dashboard show a demo's. Both went on with the other's
  sessions, under **Live**. A page now says what has happened, and **Reload** shows the other one. A
  demo says **Demo** where it said **Live**. Notifications turned on in it are no longer on in your own
  dashboard as well. A page that is still open from 0.1.1 or earlier has to be reloaded once.
- A session no longer goes back to an earlier state for a moment just after the dashboard connects.
  When it changed twice within a quarter of a second at that point, the dashboard could show the
  second state, then the first, then the second again.
- A background session that failed hours ago no longer looks as if it had just done something. **Last
  activity** in a session's details is when the session itself last did something, and no longer when
  Claude Code last listed it. Once a session's process has gone, **Process** says `exited` in place
  of its old process ID. A failed background session without a process raises no alerts, and leaves
  the dashboard a day after it failed, as parked and ended sessions do. It does not come back when
  the server starts again. After an hour it moves from **Needs you** to **Ended**, still marked as
  failed. It doesn't keep the server running any more. (#77)
- A background session that Claude Code lists as `blocked`, waiting for something from you, is shown
  under **Needs you** and raises the alert, with or without a process, for as long as it is listed.
  It used to be shown as parked, or as idle in a process that did nothing, and not at all when it had
  begun more than a day before. One that is between two steps of its work, such as the rounds of a
  `/loop`, is shown as working. It was shown as idle, your turn, or could stay at **Starting**.
- One permission prompt raises one alert and keeps its waiting time, however many other tools finish
  while it is open. Each of them used to start the time again, and the prompt could alert once more.
  A session now leaves **Needs you** with the next poll after a tool has finished, about a second
  later. (#184)
- A wait that Claude Code sends no hook for, such as a command's request for the network, raises its
  alert on time as well. It got none while other tools finished beside it less than 20 seconds apart.
  (#184)
- The next prompt raises an alert of its own once it has waited as long as the first had to. When you
  denied one and the next came within seconds, or a subagent asked while another prompt was open,
  there could be none. (#184)
- A subagent's prompt that is still open when the session itself goes on, ends its turn or compacts
  its context keeps its waiting time and does not alert again. (#184)
- A session that compacted its context right after you denied a prompt no longer shows as **Needs
  you**, without a reason, until the next poll. (#184)
- A session that you have reached with the keyboard stays in sight on the dashboard. When it began or
  stopped waiting for you, it kept the focus in its new place, but that could be several screens away.
  The page now goes along, unless you chose the session with the mouse or have scrolled away from it.
  (#450)
- An open dashboard no longer notifies you a second time of a permission request, a question or a form
  that already waited for you when Loadline's server restarted. (#184)
- Nor does it notify you a second time, when the server restarts, that an account has reached its
  limit or is on pace to, or when an account is on pace again within half an hour. When an account
  reaches the limit it was on pace to reach, you now get a notification of that as well: there was
  none, as both counted as one alert. (#342)
- You also get a notification when an account's 5-hour limit has reset and its weekly limit is on pace
  to be reached. There was none, as the alerts of the two limits counted as one.
- Alerts keep their times and their order, whoever else looks. A second window, or `loadline status`,
  could make an alert look new when it asked just as the alert was gone for a moment, as when a
  session's context fell below the threshold and rose again. That alert then moved behind the others
  of its kind. (#426)
- A screen reader now says each new request on the dashboard once, by the session's name and what it
  waits for, and the same for an account that is about to run out or goes on with credits. It used to
  say only the number of alerts, and nothing when that stayed the same, as when one session was
  answered and the next began to wait. While a session's details were open, it said nothing at all.
  (#427)
- After a reset, the rate of a 5-hour or weekly window, such as `+0.3%/h`, goes by the new window alone.
  When little of the old one had been used, its readings still counted, and an account could be said
  to be on pace to run out just after the reset.
- When a 5-hour or weekly window resets, an open dashboard drops its alert at once. When nothing came in
  at the time, as with no session at work and a `claude` that gave no answer, the alert stayed until
  something did.
- A 5-hour or weekly limit that was cleared before its reset time no longer comes back when the server
  restarts. A session that had been idle since before then could bring back its old, higher number,
  and the alert that the limit is reached, until the next response on that account. (#423)
- When Claude refuses a session's request because a limit is reached, the dashboard says that it is,
  also when another session on the account had the newest answer before that. It used to stay at the
  other one's lower number, without an alert, until that one was refused too.
- Once the limits of an account have reset, and until new ones come in, its card says `No current rate
  limits reported yet.` It said that none had been reported yet, also of an account that had been at
  its limit a moment before.
- You also get a notification when an account reaches its weekly limit. Only the 5-hour limit brought
  one. The alert now says when the weekly limit resets, as it does for the other.
- A subagent that Claude resumes counts as running again when Loadline had missed its first start or
  got it late. Such a one was taken to have stopped for good. A stop that arrives after the subagent
  was resumed no longer takes the resumed one off the count.
- The subagents of a background session stay in its count when another process takes the session over,
  as they run on there. The count used to begin again at none. (#294)
- A session is shown under **Needs you** when Claude Code notifies you that an MCP server asks you
  to open a web address. Run `loadline install` again: it adds that notification to the
  `Notification` hook in your settings. If you have put a hook of your own into that group, add
  `elicitation_url_dialog` to its `matcher` yourself.
- When a usage limit resets while the computer sleeps for more than about 30 minutes, Claude Code waits
  for Enter instead of going on. Such a session was shown as **Error**, without an alert. It now says
  what it waits for, and alerts, until it goes on. Run `loadline install` again for that too. If you
  have put a hook of your own into that group, add `quota_auto_resume_stale` to its `matcher`
  yourself. (#291)
- `loadline status` and `loadline doctor` print a name with a joined emoji, such as a family, or a
  Persian word as it is. They left out the joiners in it, U+200C and U+200D, which took the emoji
  apart and misspelled the word. (#133)
- The table of `loadline status` and the checks of `loadline doctor` show a space for a line
  separator, U+2028, or a paragraph separator, U+2029, in a name or a folder. They printed the
  character itself, at which some terminals break the line. (#149)
- The errors and warnings of every command print a name as `loadline doctor` does: a control
  character, such as a line break in a folder's name, becomes a space, and a hidden one, such as a
  right-to-left override, is left out. They used to print both as they were. (#340)
- `loadline tap --print` prints one line, whatever the model is called, and the list of changes of
  install and uninstall has one line for each. A line break or a terminal code in the model's name,
  or in that list in your own status-line command, used to be printed as it was. The diff below the
  list still shows your file as it is.
- When the server has to stop before all its history is written, its log says how many changes were
  lost. The number used to be too low, or missing, since it was read before all of them were counted.
  The log no longer says `history not all written at shutdown` after a slow shutdown that lost
  nothing.
- When a server that runs in a terminal, as `loadline serve`, stops because it can no longer take
  connections, it says so on stderr. Before, only its log said why; the exit code was 1, as it is now.
- When the server on the port belongs to another installation, `loadline status` and `loadline open`
  say so. They used to make a token, and the data directory for it, before they failed with
  `401 Unauthorized`.
- A session's name is no longer written to disk. When you give a session no name, Claude Code makes
  one from your first prompt, and earlier versions kept it in the history. The dashboard,
  `loadline status` and desktop notifications still show names, from memory alone: after the server
  restarts, a session has none until its next status line or poll. The names that an earlier version
  stored are removed when the server first starts, or at a later start if that can't finish.
- A program built with `go install github.com/dsj7419/loadline/cmd/loadline@latest` says which version
  it is, such as `0.2.0`. It called itself `dev`, as one built with `go build` in a working copy still
  does. (#341)
- On Windows, `loadline install`, `loadline uninstall` and `loadline doctor` show the path of the main
  account's `settings.json` as it is written. They showed it all in lower case.
- `loadline install` installs nothing when the `port` in `config.json` changes while it waits for your
  answer, and says to run it again. It used to move the server to the new port and point the settings
  at the old one. When the environment names no home directory, or one that is not there, it leaves
  the old server running, as the new one could not start, and says what to run. (#134)
- When `config.json` cannot be found because it, or a folder on the way to it, is a link whose target
  is gone, or because its drive is, Loadline says so. It used to run on the defaults without a word.
  The server now does not start until that is put right, and `loadline doctor` names the link or the
  drive. The hooks and the status line go on with the defaults, as with any config they cannot read.
  (#27)
- A mistake in `config.json`, such as a misspelled key, no longer sends the hooks and the status line
  to port 8289 when the file names another one: they go on with that `port`, and with the defaults
  for the rest. They used to pass by the server that was running, and `loadline doctor` looked for it
  on 8289 too. The doctor now also says what fails until the file is put right. A file that isn't
  valid JSON, or that names no valid port or two of them, still gives 8289.
- `--config-dir` reads a leading `~/` or `~\` as your home folder, as `config.json` does. Command
  Prompt passes the `~` on as it is, and the command then looked for a folder of that name.
- When a `settings.json` that Loadline would edit is a link whose target is gone, Loadline refuses
  and names the link and where it pointed, as `loadline doctor` does too, so you can bring that file
  back or remove the link. `loadline install` used to follow the broken link, find nothing, and
  leave a new plain file in the link's place, which dropped the link and cut off the account whose
  settings it reached.
- On Linux and macOS, the `chmod` command that `loadline doctor` gives for a `settings.json` that others
  can read works for a path with a blank in it too.
- When a config folder is a relative link, such as one to `../claude-config`, inside a folder that is a
  link too, `loadline doctor` names the folder that install really writes the ingest token into, the
  one to keep out of a repository you share. It used to count the `..` from where the outer link is,
  not from where it leads, and could name a wrong folder. On Windows, it no longer says that a
  `settings.json` linked to a volume without a drive letter cannot be followed.
- Ctrl+C while `loadline install` or `loadline uninstall` waits for your answer now ends it at once, and
  it says that none of this was done. On macOS and Linux it did nothing until you pressed Enter, and
  after a yes the command still made its changes.
- Ctrl+C while `loadline install` makes its changes stops it before the next settings file, or before it
  replaces a running server, and it ends with an error that says what is in place and what to run.
  Before, install went on, left the old server running and reported success. (#134)
- Ctrl+C while `loadline install` replaces a running server now ends it with what is in place and what
  to run. When the new server had been started already, install used to say that it did not start.
  (#347)
- Ctrl+C while `loadline open` waits for a server to answer now says whether it has started one, and to
  run it again. It used to say `context canceled` and to run `loadline serve` to see why.
- On Windows, `loadline install` and `loadline uninstall` no longer fail at once with "Access is
  denied" when another program, such as an editor or a virus scanner, has `settings.json` open. They
  try for up to two seconds, or until you press Ctrl+C, and check before each try that the file has
  not changed. If they still cannot replace it, or it is read-only, the error says what to do. (#182)
- When `loadline install` or `loadline uninstall` cannot edit a settings file, it removes the backup
  it has just made. If the settings have changed meanwhile or cannot be read, the backup may be the
  only copy of what they held, so it stays. The error names each file that stays. (#182)
- When a link leads a config folder or its `settings.json` to another file while `loadline install` or
  `loadline uninstall` waits for your answer, the command changes neither file and says to run it
  again. It used to edit the other one, without showing it to you, if that held the same settings or
  neither was there yet.
- The changes that `loadline install` and `loadline uninstall` show hide the ingest token also when
  `settings.json` writes a character of its header as an escape, such as `\u003d` for the equals sign.
  The token was printed then.
- `loadline install` and `loadline uninstall` keep a header that you put behind Loadline's own in
  `OTEL_EXPORTER_OTLP_LOGS_HEADERS`. Both used to remove it. They now leave such telemetry settings
  as they are. Uninstall says so, and install says when the token or the port there is out of date.
- `loadline uninstall` leaves a status line that begins with Loadline but that you changed by hand, and
  telemetry settings with a header of yours beside Loadline's. It now ends by naming them, and says to
  take them out before you delete the program. With nothing else to remove, it said only "Nothing to
  remove." at the end.
- On Windows, `loadline install` and `loadline uninstall` edit the `settings.json` they have read, also
  when the name of a folder above it ends in a blank. With a folder beside that one whose name is the
  same but for the blank, the edit could go into the `settings.json` below it, with no backup of that
  file, and was reported for the first.
- Two configuration folders that reach the same `settings.json`, through a junction, a `subst` drive
  or a symlinked parent, or because one folder's `settings.json` is a link to the other's, are
  edited once. They used to be edited twice, and the second edit failed because the first had
  already changed the file, which could leave an account out of `loadline install`.
- Ctrl+C now stops `loadline uninstall` before the next settings file. It says which files it has
  changed and which not. Before, it changed them all and reported success. (#182)
- On Windows, install and `loadline doctor` skip a `PATH` entry that names no folder, such as `\\`
  or `\\host`, when they look for Git Bash. They looked for a `git.exe` in it, and could wait for
  seconds while Windows searched the network for that host. (#92)
- Typed in Git Bash or another MSYS shell, install and `loadline doctor` choose the shell that a
  Claude Code started from PowerShell or cmd uses in more setups: with Git's `mingw64\bin` ahead of
  its `cmd` on the Windows `PATH`, in an MSYS2 shell started from Git Bash, from a git alias, and
  when `.bashrc` puts another git in front. Install could write a status line there that Claude Code
  could not run. SECURITY.md says which setups can still differ. (#92)
- With `--run` or `--run-b64`, `loadline tap` exits with your status-line command's code even when
  reading the status-line input fails. It used to exit with 1 then if the command had succeeded.
- `loadline stop` says what brings the server back: a Claude Code session that starts, or a running one
  that draws its status line. It said that any running session does so within 30 seconds. The
  messages of install and `loadline doctor` name the next session too, or the commands to run. Install
  used to promise it of a running session.
- When an install is killed while it copies the program, the unfinished copy no longer stays in the
  `bin` folder for good: a later install or server removes it once it is an hour old. (#338)
- On Linux and macOS, `loadline stop` and `loadline install` count a server that has exited as
  stopped even when its parent process never reaped it, as happens in a container whose first
  process reaps nothing. They used to wait out their full time and say that it still ran. (#93)
- On Linux and macOS, `loadline install` and the server make the `bin` and `spool` folders private
  again when their mode keeps you out, as after `chmod 000`, and install replaces a program there
  that you may not read. They used to end with "permission denied". When one of the two folders
  belongs to root, or a folder above the data directory keeps you out, the error names it and says
  what to do. (#348)
- On Linux and macOS, `loadline uninstall` with `sudo` could leave your `settings.json` to root, so
  that Claude Code could no longer read it. `loadline serve --demo` with `sudo` could leave your data
  directory to root, and then no server of yours started. Both now stop and say to run them without
  `sudo`, and so do `loadline install`, `accounts add`, `accounts remove` and `token rotate`. To get
  such a settings file back, run `sudo chown "$USER" ~/.claude/settings.json*`. (#412)
- A server that is asked to stop no longer waits until a folder on a network drive answers. While
  one did not, `loadline stop` and `loadline install` used to give up on the server, and no other
  server could start until it had ended.
- An account whose `claude` is slow, or whose folder doesn't answer, no longer delays what the
  dashboard shows of the other accounts. Loadline used to wait for its answer before it asked any
  account again which sessions it has.
- A config folder that sessions reach by two paths, by a link for instance, is one account on the
  dashboard, unless `config.json` lists both. Each path used to have a card of its own, with the
  folder's sessions now on one and now on the other. What was used under the other path until now is
  on no account's card. Nothing changes on macOS, where each path can have a sign-in of its own.
  (#208)
- What a session uses on two accounts within the same minute still counts for each of them after the
  server restarts. All of it used to count for the account that the session was on first.
- A session that is open in two windows, each on an account of its own, is shown for one of them:
  where you last started it, typed or were asked something. While that one has nothing to do, it is
  shown for the other as soon as that goes on with its work or waits for you. The row used to change
  accounts every few seconds, and no alert came when it waited for you in one window and not in the
  other.
- A model call counts for the account whose email it carries, also when its session is open on two
  accounts or has moved to another one since. It used to count for the one that the session was
  shown on at that moment.
- A session that you close moves to **Ended** at once. It used to stay where it was for up to half a
  minute, and was then marked **lost**. Run `loadline install` again for that, with the same
  `--config-dir` flags as before if you gave any: it has Claude Code wait for the `SessionEnd` hook,
  which ran in the background and was cut off when Claude Code ended. A session that you closed while
  the server was down or busy has ended too, at the time you closed it. One whose process was killed
  is still shown as lost.
- For a settings file outside `~/.claude`, `loadline doctor` names the `loadline install` that repairs
  it, with its `--config-dir`. It used to say "run loadline install", which left that file as it was.
- A session of an account whose folder can't be reached for a moment, such as on a network drive, is
  no longer shown as lost, and keeps its alert when it waits for you. After 24 hours without a sign of
  it, it is shown as lost. Its next event brings it back, with its alert. On Linux and macOS, the
  folder of a drive that isn't mounted can't be told from a deleted one. (#350)
- A session is shown as lost after 24 hours without a sign of it, too, when `claude agents` fails for
  its account each time, or when the account's folder never answers, as on a network drive whose
  server is gone. Its alert used to stay for good. (#351)
- A session that is shown as lost stays on the dashboard for its day when the server restarts, also
  when it was last seen more than `retentionDays` ago by then. It used to disappear at that restart.
- A session left open stays in the history until Loadline knows what became of it, and then shows as
  running or as lost. When no server had run for more than `retentionDays`, and the first one after
  that was stopped before it had asked Claude Code, the session used to be gone. (#431)
- On Linux and macOS, install reports a rename that the system refuses with the binary it could not
  replace and the reason, instead of trying to move the installed binary aside. (#93)
- On macOS and Linux, `loadline install` replaces the installed binary when it has lost its execute
  bit and can no longer be run, as it does when the binary's bytes differ, and `loadline doctor`
  fails its binary check for such a binary instead of passing it. Windows has no execute bit, so it
  is unaffected.
- `loadline install` sets a Loadline hook's `matcher` back to the value it installs when the hook
  has been changed by hand and sits in a group of its own. A group you have given another hook of
  your own keeps the matcher you set on it.
- A subscription account that goes on working on usage credits at a plan limit shows ON CREDITS on
  its card, and since when, even when no credits are recorded for it in `config.json`. Its spend is
  estimated only from recorded credits, as before, and the card says that none are recorded. (#95)
- A model call that was already under way when an account reached its plan limit no longer counts as
  made on usage credits. Before, such a call alone could mark the account as on credits until the
  window reset. The card, the alert and the estimated spend now count only the calls that began once
  the limit was reached, after a restart as well. (#95)
- The checks that Claude Code makes by itself as it starts, of the quota, a model or an API key, are
  no longer counted as requests. Neither they nor a reply that broke off mark an account at its limit
  as on usage credits any more. Claude Code reports both from 2.1.349 on; their tokens and cost count.
- A spend limit whose dollars the status line reports, as behind a Claude apps gateway, is shown
  however the account signs in, and is called a spend limit on the card and in its alert. It was
  shown for subscription accounts only, as their credits, though such a gateway takes the place of a
  subscription's sign-in. It goes when it resets, or an hour after the last report, and a restart of
  the server no longer takes it away before. The alert that either is running out is headed **Nearly
  spent**, where it said **Credits low**. (#424)
- An open dashboard says so when it cannot read what the server sends, as after an upgrade, instead
  of standing still under "Live": it keeps the last data it could read and offers a **Reload**
  button. When it can read the data but the server's version changed, it stays live and offers the
  same button. A state, alert, sign-in or credit source it does not know is shown as unknown and no
  longer stops the page. (#107)
- A server stopped while it reads its history at the start no longer replaces what it kept of the
  configured accounts, or of a session that reports to it at that moment, with empty entries. (#111)
- A server that cannot read its history at the start leaves it as it is and runs without one, as it
  does when the file cannot be opened. `loadline.log` says that history is off and why, and the next
  start tries again. Before, it went on writing, and replaced the email address, plan and sign-in
  it kept of each account, and what it kept of the sessions still at work. (#117)
- While the server runs without its history, the dashboard says so, and that its totals count only
  since the server started. Only the log said it before, and the page showed the lower totals as if
  they were whole.
- An account or session in the history that this version cannot read, because the file is damaged or
  a newer Loadline wrote it, is left as it is, and a version that can read it restores it. Until
  then the dashboard shows it from what the server learns in each run. Its usage and an account's
  limits go on being recorded; a session's changes of state do not. `loadline.log` says how many were
  left out. Before, the server recorded over them. A session is still deleted after `retentionDays`.
  (#121)
- An account is deleted from the history once nothing else of it is left there, with its email
  address, plan and organization, the next time the server starts. Its card used to come back at each
  start, even when `config.json` had never listed it or did so no longer. `~/.claude` and an account
  that `config.json` lists keep their cards, and any other has one again once it is used. (#371)
- What the server deletes from its history is now overwritten in the history's files once the server
  has stopped. It used to stay readable in `loadline.db` until the space was needed again. Until the
  server stops, or the next one does after it was ended hard, `loadline.db` and `loadline.db-wal` can
  still hold it. Now and then SQLite misses a copy from when it rearranged the file.
- On Windows, `loadline install` no longer refuses a data directory in a folder you can list when
  its permissions give you no access and deny you reading its attributes. It lets you back in and
  makes the directory private, as the server already did, and `loadline doctor` says that it will.
  (#90)
- On Windows, `loadline install` and the server let you back into a data directory whose permissions
  keep you out even when you cannot list the folder that holds it. `loadline install` now prepares
  such a directory before it reads what is already there, so one it cannot even look at no longer
  stops the install. (#90)
- On Windows, when permissions in the data directory keep you out of `config.json`, the token or the
  installed program, `loadline install --dry-run` says that `loadline install` puts that right first.
  All it said was "Access is denied". (#337)
- On Windows, when `loadline install`, the server or `loadline doctor` refuses a data directory, or
  a file of Loadline's in it, because its permissions keep you out, it names the folder or file and
  its owner, if the owner can be read, and says what to do without losing anything of yours. In some
  cases all it said was "Access is denied". SECURITY.md says more. (#90)
- On Windows, when `loadline install`, the server or `loadline doctor` may not read who owns a folder
  above the data directory, it says that it cannot tell who may move the data directory aside, and to
  set `LOADLINE_HOME` to a folder of your own. All it said was `read the owner of <folder>: Access is
  denied.` (#202)
- On Windows, `loadline install`, the server and `loadline doctor` no longer refuse a `LOADLINE_HOME`
  below a folder that lets its owner in through an OWNER RIGHTS entry, as one that Python's
  `tempfile.mkdtemp` made does, and doctor no longer reports a data directory with such an entry as
  not private. They judge who owns each folder as before. (#204)
- On Windows, `loadline install`, the server and `loadline doctor` take a `LOADLINE_HOME` below
  `C:\Program Files` or `C:\Windows`. They used to refuse it, since these folders let
  TrustedInstaller, the service that installs Windows updates, delete or rename what is in them. It
  runs as SYSTEM, which Loadline trusts already. (#329)
- On Ubuntu, `loadline install`, the server and `loadline doctor` take the default folder. They used
  to refuse it once `~/.local` was there, as Claude Code's installer makes it: Ubuntu lets the group
  of your account write to each folder you make. On Linux, such a folder now passes when nobody but
  you is in that group. (#400)
- On macOS and Linux, when a folder of yours is refused because others can write to it, the message
  gives the command that takes that right away, such as `chmod go-w '/srv/tools'`. On Linux, it also
  says when the folder has an access list (ACL), which can let others write. It used to name only the
  group. (#400)
- On Windows, a data directory that Loadline cannot let you back into keeps its permissions exactly
  as they were. Some that an older program wrote came back with entries marked as inherited, or cut
  off from the folder above. (#90)
- On Windows, an empty data directory or a spool that other users of the computer could write to is
  now made anew when Loadline secures it, and hook events waiting in such a spool are dropped. One
  that cannot be made anew is refused, with what to do. Two runs of Loadline that come to an empty
  data directory at the same moment, such as an install beside a server or a hook, both go on with
  the new one. The default location is not affected. (#355)
- When there is a file in the place of the data directory, or of a folder above it, `loadline doctor`,
  `loadline install` and the server say so, and what to do. On Windows, doctor used to find nothing
  wrong, or sent you to `loadline install`. With `--dry-run` that showed what it would put there, and
  without it failed with "The system cannot find the path specified".
- On Windows, a browser given as a batch file is refused when its path holds a character that
  `cmd.exe`, which runs it, can act on, as a folder named `R&D`, `Tools(x64)` or `100%` does.
  Before, from a folder such as the first two, the dashboard did not open and Loadline did not say
  so, or `cmd.exe` ran another program in its place. One in a folder with a `%` in its name could
  work, and is refused too. The refusal names the character and says to set `browser` to the
  browser's own program; moving the batch file to a folder with a plain name works too. (#92)
- On Linux, a Chromium-family browser from Snap opens the dashboard in your normal profile when the
  data directory is where Snap keeps it out, as the default one in `~/.local/state` is. Before,
  where Snap confines programs with AppArmor, as on Ubuntu, the browser ended at once and no window
  opened. Loadline goes by the same folders on systems without AppArmor. `loadline open` says why,
  and `"browserProfile": "default"` leaves the warning out. (#64)
- `claudePath` must be an absolute path, or a name to look up on `PATH`, such as `claude`. Any other
  path, such as `bin/claude`, or `C:claude` and `\tools\claude.exe` on Windows, led to another file
  from each folder Loadline ran in, and is now refused: set the absolute path. Nor does Loadline
  ever run a `claude` that it finds through the folder it runs in: in that folder itself, where
  Windows looks before `PATH`, or behind a `PATH` entry that is not absolute. `GODEBUG` set to
  `execerrdot=0` used to allow that. `loadline.log` and `loadline doctor` name what was refused and
  say what to set. (#135)
- A data directory or `config.json` below a relative `HOME`, `LOCALAPPDATA` or `APPDATA` was another
  one from each folder Loadline ran in, and is now refused, as a relative `LOADLINE_HOME` already was.
- On Windows, when `APPDATA` begins with `\\?\` and ends in a dot, `config.json` is read from the
  folder without the dot. One in the other folder stays there and is no longer used.
- On Windows, `LOADLINE_HOME` can begin with `\\?\` or `\\.\`. With `\\.\`, `loadline install` wrote a
  status line that Git Bash could not start, and with `\\?\` the server ran without its history.
  Loadline now takes the path without them, and the next `loadline install` puts right what it wrote
  into `settings.json`. A path that leads to another folder without them is refused, and so is one that
  begins with neither a drive nor a share, such as `\\?\Volume{…}\`. (#373)
- On Windows, a `claude.cmd`, such as npm's, runs with a bracket, a comma, a semicolon or an equals
  sign in its path, as in `C:\Tools(x64)`, however `claudePath` leads to it. Before, with
  `claudePath` empty or an absolute path, `claude` did not run from such a folder, or `cmd.exe` ran
  another program in its place. (#136)
- On Windows, a `claude.cmd` with an `&`, a `^` or a `%` in its path is refused, since `cmd.exe`, or
  npm's `claude.cmd` itself, still misreads these. That includes setups that ran before: a `%`, or
  any of the three with `claudePath` set to `claude`. Set `claudePath` to claude's own `claude.exe`,
  or have claude in a folder without that character. A `claude.cmd` behind a `PATH` entry that begins
  with `\\?\` is refused too, although it ran with `claudePath` set to `claude`: write the entry
  without the `\\?\`, and one on a share as `\\server\share`. `loadline.log` and `loadline doctor`
  name the character and say what to do. (#136)
- On Windows, what a `claude.cmd` calls by name, as npm's can call `node`, is no longer looked for
  in the folder Loadline runs in, or behind a `PATH` entry that is not absolute; claude and what it
  starts get `PATH` without those entries. The current folder is not searched at all, so a
  `claude.cmd` that goes to a folder of its own and calls a program there needs `.\` in front of the
  program's name. Nor does `cmd.exe` first run the commands in the registry's `AutoRun` value: a
  `claude.cmd` that needs what they set, such as `node` on `PATH`, has to set it itself. (#136)
- Between a change of `port` and the next `loadline install`, a server that a hook starts leaves
  quietly when the new port is taken and nothing answers there, instead of logging that another
  program has it: as a rule that is another server like it, waiting for the one on the old port. A
  program that does answer there is named as before. (#91)
- When install stops a `loadline serve --demo` on the configured port to start the server there, it
  says so, instead of saying that it restarted the server. A demo's `/healthz` answer now says
  `"demo": true`. (#91)
- After a change of `port`, install no longer stops the server on the old port when a demo, another
  Loadline server or another program answers on the new one. It used to leave no server running, and
  with a demo or another server there it said that it had moved it. It now leaves both running and
  says what to do. With another program there it still exits 1. A program that hangs up on install,
  or greets it before it asks, counts as one that answers. One that says nothing cannot be told from
  a server that is starting, so install still stops the old server then, but when the new one does
  not start, it now names the port and says what to do instead of `loadline open`. A new port that
  takes no server though nothing answers there, such as one that Windows reserves, leaves the old
  server running as well. (#33)
- When install is to stop the server that holds the data directory, after a change of `port` or an
  upgrade, and that server does not answer, install names its process, says what to do and exits 1.
  It used to leave the server running without a word. `loadline stop` names the process too, instead
  of saying that no server is running. (#33)
- When a demo takes the port while install stops the old server or starts the new one, install says
  so and exits 1. It used to report the demo as the server it had moved or restarted. (#33)
- In an elevated shell too, install looks at what has the port once the old server has stopped. When
  a session has already started the next server, install names that one instead of telling you to run
  `loadline open` from a normal shell. When a demo has the port, it says so and exits 1.
- Install leaves a demo on the configured port running while a server started with `serve --port`
  holds the data directory. It used to stop the demo, wait 13 seconds for a server that could not
  start, and fail. (#33)
- Ctrl+C stops `loadline serve` at once while it waits for another server to let go of the data
  directory. Before, it exited only once that wait, of up to ten seconds, was over. (#65)
- `loadline status` and `loadline open` give a server two seconds to answer, as the other commands
  do. On a busy computer, `status` could say "loadline is not running" while the server ran, and
  `open` could start a second one. When something has the port but does not answer in time, or is
  another program, both now say so, and `open` starts no server beside it. The same goes for when
  they cannot tell whether a server runs, as no connection to the port comes about in time. (#154)
- On Windows, a computer that stalls for a moment while one of Loadline's files is being deleted no
  longer makes the server or `loadline install` refuse the data directory with "Access is denied".
  A stall used to count as time spent waiting for the file. (#147)
- `loadline serve` says that Loadline is already running, and that `loadline open` opens the
  dashboard, when a server or a demo has the port. It used to end without a word. A session's hook
  starts the server the same way and reads nothing of what it says. (#372)
- `loadline install` says that a demo has the port, so no server can start there until the demo
  ends, and that `loadline stop` ends it. It used to leave it at "Already installed." (#372)
- `loadline install` in a home that Claude Code has never run in says to run `claude` once, which
  makes `~/.claude`, as `loadline accounts add` already did. So does `loadline doctor`. A missing
  `--config-dir` gets no such advice: a typo is more likely than an account. (#372)

### Security

- On Windows, when `LOADLINE_HOME` ended in a blank, Loadline checked one folder and put its files
  into another. When `--config-dir` ended in a blank and a separator, it checked one folder and
  looked for `settings.json` in another. Now both are the folder without the blank. A data directory
  in the other one stays there and is no longer used.
- On Windows, a data directory is refused when the name of a folder above it ends in a blank. The
  check of who else could move that folder aside looked at another folder instead.
- Loadline is built with Go 1.27.5, which fixes two faults in Go's `net/http`, GO-2026-7051 and
  GO-2026-7052. The hooks, the status line and the commands use that package to reach the server.
  (#105)
- Each release lists what its archives are built from, in an attested SBOM for each, as SPDX 2.3
  JSON: the Go modules in the binary, and, in a document of its own, the npm packages in the
  dashboard. The release also has a source archive, with an SBOM too. `gh attestation verify` checks
  them, as docs/how-it-works.md shows. (#66)

### Notes

- Reload a dashboard that was open during the upgrade: a page from 0.1.1 or earlier stops updating
  while an account is on usage credits that are not recorded in `config.json`. (#95)
- An ON CREDITS badge or alert that 0.1.1 raised for a call already under way at the limit can stay
  until that limit's window resets: the history from before the upgrade does not say when a call
  began. (#95)
- To go back to 0.1.1, first take `purpose` and `projects` out of `config.json`, which 0.1.1 refuses
  with them. It cannot read the history of 0.2.0 and runs without one. docs/how-it-works.md has the
  steps.

## [0.1.1] - 2026-11-24

### Added

- `loadline stop [--port N]`, which asks the running server to stop and waits until its process
  has exited. It uses a new route, `POST /api/stop`, which takes the ingest token and never the
  dashboard cookie.
- `loadline install` hands a running server over to the binary it puts in place: it asks the
  server to stop, waits until it has, and starts the new one, so an upgrade takes effect without
  stopping the server by hand. After a change of `port`, it moves the running server from the old
  port to the new one, and leaves running one that you started with `serve --port`, saying how to
  stop it. A server that starts while another is still stopping waits for it, through a lock on
  `server.lock` in the data directory. One that cannot start because another server holds the data
  directory names that server and the `loadline stop --port` that stops it. (#25)
- The `browserProfile` config key: `dedicated`, the default, or `default` to open the dashboard's
  app window in your normal browser profile, as 0.1.0 did. (#6)

### Changed

- A Chromium-family browser opens the dashboard's app window in a browser profile of its own,
  `browser` in the data directory, which keeps out your own extensions, extensions installed
  machine-wide and the browser's default apps, and keeps the dashboard's sign-in cookie apart from
  your browsing. The browser's built-in components still run there, and so does any extension
  that an organization installs by policy. When that profile cannot be used, the dashboard
  still opens, in your normal profile, and Loadline says why. A browser given as a batch file
  (`.cmd` or `.bat`) opens it in your normal profile, as before, since Windows runs a batch file
  through `cmd.exe`, which would cut a profile path at an `&` or `^`. (#6)
- The dashboard is built with Preact 11 and TypeScript 7.

### Fixed

- An account's `label` in `config.json` is read without the spaces around it, as its `plan` is:
  a blank label falls back to the derived name instead of giving the card a blank title, and a
  label longer than 32 characters is refused.
- `loadline doctor` warns of a link in any folder above the config folder, not only the nearest,
  naming where it leads and so where install writes the ingest token. A settings file that a
  cloud service keeps in sync is no longer taken for a link. (#9)
- Building the dashboard's views no longer copies the history each time, so the server uses far
  less memory: a month's view of an account that went on usage credits many times allocates about
  8 MB instead of 135 MB. (#14)
- When two processes run one session, as after `--resume` while the first still runs, each
  process's rate-limit readings are judged on their own: a reset that keeps the window's reset
  time shows at once, and the other process's older, higher reading no longer comes back. (#15)
- When several long model calls overlap as an account crosses 100%, its time on usage credits is
  no longer split into several spans: each response is dated from when its call began. (#16)
- On Windows, install looks for Git Bash where Claude Code looks for it: the file
  `CLAUDE_CODE_GIT_BASH_PATH` names, then `C:\Program Files\Git` and `C:\Program Files (x86)\Git`,
  then beside the first `git.exe` in a `PATH` folder given in full. It skips relative `PATH`
  entries such as `\cmd`, which Claude Code resolves against each session's working directory,
  and `loadline doctor` warns when one of them leads to a `git`. Typed in Git Bash or another MSYS
  shell, install and `loadline doctor` leave out the folders that shell puts in front of `PATH`
  for itself, and so choose as they would in PowerShell or cmd; an MSYS2 git with its bash beside
  it still counts. If you start Claude Code from Git Bash, set `CLAUDE_CODE_GIT_BASH_PATH` in your
  settings' `env`, and Claude Code and install use Git Bash whichever terminal starts them. (#20)
- Install recognizes its own status line however its path is quoted, such as a hand-edited
  PowerShell `&'C:/…/loadline.exe' tap`, and no longer wraps it a second time. (#21)
- An upgrade on Windows no longer leaves the old binary behind: install and the server remove
  `bin\loadline.exe.old` once nothing runs it. (#22)
- On Windows, install and uninstall work when the config folder or the home folder is reached
  through a junction, as after moving it to another drive, instead of failing with "The system
  cannot find the path specified". `loadline doctor` follows a linked settings file below such a
  folder too, instead of calling it a link that cannot be followed. (#54)
- A healthy data directory could be refused as holding a hard link when its check ran slowly just
  as another Loadline process put the token in place.

### Security

- A temporary file that another Loadline process began before the data directory was private, as
  one left by a refused install or server can be, is made private where it is, in every run. One
  that belongs to someone else, or whose permissions you may not change, is refused, and
  `loadline doctor` reports one that lets anyone else in. (#7)
- A data directory whose own permissions keep you from listing it is let back into, for you
  alone, when that widens nobody else's access, instead of failing. Otherwise it is refused,
  naming its owner and what an administrator can do, and `loadline doctor` says beforehand which
  it will be. (#8)
- On Windows, a data directory in a folder that a cloud service such as OneDrive keeps in sync is
  refused, naming the folder and the service, since the token and the binary every hook runs would
  be copied to the cloud. Other reparse points are refused in words that say what they are, and a
  deduplicated file is accepted as the ordinary file it is. (#10)
- A data directory on a volume that Windows gives no drive letter to is still refused, now with a
  message that says why and what to do. (#11)
- On Windows, when the data directory, one of Loadline's files in it, or a folder above it belongs
  to an account this computer no longer has, and is in your profile, the refusal ends with the
  `takeown` command that takes it back. Loadline names the command and never runs it. (#12)
- A hard link planted under one of Loadline's temporary file names is refused, as a hard link
  under any of its other names is. (#17)
- On ReFS volumes, such as a Dev Drive, files are told apart by their full 128-bit file ID, so
  another file there can no longer be taken for the token's leftover temporary file. (#18)
- Whatever answers on Loadline's port, `loadline open` takes only a sign-in code of the form
  Loadline issues, and install and `loadline stop` show a server's version and refusals without
  its control characters.

### Notes

- Upgrading from 0.1.0 still needs the old server ended by hand once, since a 0.1.0 server cannot
  be asked to stop: install prints the command that ends it. Later upgrades hand the server over
  by themselves.
- Going back to 0.1.0 means deleting `browser` and `server.lock` from the data directory first.
  End your Claude Code sessions, whose status lines would start the server again, run
  `loadline stop`, close the dashboard's window, then delete both and install 0.1.0. Until then
  0.1.0 refuses the data directory with "\<data dir> holds server.lock, which is not Loadline's:
  LOADLINE_HOME must be a folder of Loadline's own, since Loadline makes it, and all it holds,
  private; set LOADLINE_HOME to a new folder", or the same sentence naming `browser`. It mentions
  `LOADLINE_HOME` even when you never set it and use the default data directory.
- The dashboard's own profile was checked on Windows with Brave and Edge app windows that Loadline
  started against its demo server: no extension ran but the browser's built-in components, no
  first-run page opened (Brave shows its own analytics notice inside the window), each
  `loadline open` opened one window, and closing the last window ended the browser. Chrome is
  covered only by tests of the arguments Loadline starts it with.
- On Linux and macOS this release is verified in CI only.
- For a patch release, this one adds a command (`loadline stop`), a route (`POST /api/stop`) and a
  config key (`browserProfile`). Each is kept small, and the one change to what you see by
  default, the dashboard's own profile, is undone with `"browserProfile": "default"`.
- Thanks to [@O1sumitkumar](https://github.com/O1sumitkumar) for the account label fix (#23).

## [0.1.0] - 2026-11-22

The first release. It has been run day to day on Windows with two subscription accounts. The macOS
and Linux builds pass the full test suite in CI but have not yet been used with live sessions;
reports from those systems are welcome.

### Added

- A live dashboard of every Claude Code session on the computer, grouped by state (needs you,
  working, idle, parked, ended), with each session's account, model and effort, context use,
  tokens left, cost, estimated share of its account's last hour, running subagents and last
  activity.
- A detail panel for each session: usage by model, a timeline of its states, cache hit ratio,
  lines changed, project path and session ID.
- An account card for each Claude Code config directory: the 5-hour and weekly limits Claude Code
  reports, when they reset, the burn rate, and whether the account is on pace to run out first.
  Accounts that pay per token show their spend, estimated at list price, against an optional daily
  budget.
- A pace for each limit window, such as `×1.4`: how fast the window is being used, as a multiple
  of the rate that would reach 100% just as it resets, colored by how it compares with that rate.
- Usage credits for subscription accounts that keep working past a plan limit: an ON CREDITS badge
  while the account is on them, and a credits row with what it has spent since, estimated at list
  price, against the credits recorded in `config.json`. A spend limit that the status line reports
  replaces the estimate.
- Token and cost totals by model, for today and the last 7 days.
- Alerts for a session waiting on you, an account past its weekly threshold or on pace to reach a
  limit before it resets, an account that starts using usage credits or has spent 80% of them, a
  spent daily budget, and a nearly full context window, as a banner, a count in the page title and
  a favicon dot, with opt-in browser notifications.
- `loadline install` and `loadline uninstall`, which edit Claude Code's `settings.json` in place,
  show the diff first and keep a backup; uninstall restores what was there before.
- `loadline doctor`, which checks the setup, the server and each feed.
- `loadline open`, `loadline status`, `loadline serve` (with `--demo`), `loadline hook`,
  `loadline tap` and `loadline version`.
- History in a local SQLite database, kept for 30 days, so a restarted server picks up where it
  left off.
- Release builds for Windows, macOS and Linux on amd64 and arm64, with checksums and build
  provenance attestations.

[Unreleased]: https://github.com/dsj7419/loadline/compare/v0.1.1...HEAD
[0.1.1]: https://github.com/dsj7419/loadline/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/dsj7419/loadline/releases/tag/v0.1.0
