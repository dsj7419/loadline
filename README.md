# Loadline

Loadline shows every Claude Code session on your computer in one live browser window: what each one
is doing, whether it waits for you, how full its context is, what it costs, and how close its
account is to its limits. If you use more than one account, you say what each is for and which
folders belong to it, and `loadline start` runs Claude Code on the right one.

It is one program that runs only on your computer, and it keeps no prompts, responses or code.

> This page describes version 0.2.0, which is not released yet. For 0.1.1, the latest release, see
> [its own README](https://github.com/dsj7419/loadline/blob/v0.1.1/README.md).

![Part of the Loadline dashboard, showing demo data: three accounts, one session that needs you and two at work. Main is at 100% of its weekly limit, reached at a pace of ×1.4, and works on usage credits](docs/img/dashboard.png)

## Look at it first

Loadline runs on Windows, macOS and Linux. Download the archive for your system from the [releases
page](https://github.com/dsj7419/loadline/releases). In its name, `darwin` is macOS, `arm64` is a
Mac with an Apple chip or another ARM computer, and `amd64` is one with an Intel or AMD processor.

The program is not signed, so your system may warn you or block it. [Check the
download](docs/how-it-works.md#check-a-download) before you run it, to be sure that this repository
built it. Then extract it, and run this in the extracted folder:

```sh
./loadline serve --demo
```

The dashboard opens in your browser with made-up accounts and sessions. Your Claude Code settings
stay as they are; Loadline only makes its own data folder, with a token and a log in it. Ctrl+C ends
the demo.

- **Command Prompt:** leave out the `./`.
- **macOS:** a program downloaded with a browser is blocked. Once you have checked it, run
  `xattr -d com.apple.quarantine ./loadline`.

## Install

You need Claude Code 2.1.327 or later.

1. In the same folder, run:

   ```sh
   ./loadline install
   ```

   It shows each change to Claude Code's `settings.json`, asks before it makes any, and keeps a
   backup.

2. Install copied the program into a folder of its own, so you can delete the download. To type
   `loadline` anywhere, add that folder to your `PATH`. Install names it if it isn't there yet:

   - **Windows:** open **Edit environment variables for your account** from the Start menu, choose
     **Path**, then **Edit** and **New**, and enter `%LOCALAPPDATA%\loadline\bin`. Then open a new
     terminal.
   - **macOS:** add this line to `~/.zshrc`, and open a new terminal:

     ```sh
     export PATH="$PATH:$HOME/Library/Application Support/loadline/bin"
     ```

   - **Linux:** add this line to `~/.bashrc`, or to your own shell's profile, and open a new
     terminal:

     ```sh
     export PATH="$PATH:${XDG_STATE_HOME:-$HOME/.local/state}/loadline/bin"
     ```

3. Start a new Claude Code session. It starts Loadline's server, which opens the dashboard. Sessions
   that were already running show up fully once you restart them.

`loadline open` opens the dashboard again, and `loadline doctor` checks the setup. To upgrade, run
`./loadline install` from the new version's archive before you run anything else from it;
[Upgrade](docs/how-it-works.md#upgrade-or-go-back) has the details.

## Accounts by purpose

With one account, you can skip this. Say that you have a second one for client work. This sets it
up:

```sh
loadline accounts add work --purpose "Client work"
```

The new account, **Work**, signs in for itself. It shares your main account's settings, skills,
agents, commands, rules, plugins, `CLAUDE.md`, prompt history, transcripts and file history. The
command shows every step first, and names the `config.json` that it adds the account to. It also
copies your MCP servers, with the keys and tokens in them, unless you add `--no-mcp`.

Open that file, list your main account too, and say which folders belong to which account:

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

Now type `loadline start` where you would type `claude`. In `~/clients`, or any folder below it, it
says which account it runs on, and starts Claude Code there:

```text
loadline: account Work (Client work)
```

Sign in with that account's email the first time. In a folder that belongs to no account, Claude
Code runs as it would without Loadline. Anything after `start` goes to `claude`, as in
`loadline start --model opus`.

In bash and zsh you can go on typing `claude`: [one line in your shell's
profile](docs/accounts.md#type-claude-as-before) does it. In PowerShell, type `loadline start`.

The folder decides. How much of its limits an account has used plays no part. When an account
reaches a limit, its projects wait for the reset, or go on with that account's own usage credits.
[Accounts](docs/accounts.md) has the rest.

## Privacy and security

- **It stays on your computer.** The server answers on `127.0.0.1` only, and Loadline connects to
  nothing else.
- **It keeps no content.** Claude Code hands each hook the whole event, your prompt included.
  Loadline's hook passes on a short list of fields and drops the rest. Prompts, responses, tool
  output and file contents are never sent on or stored.
- **It keeps 30 days of history** in a folder that other users cannot open: accounts with their
  email, organization and plan, sessions, project folders, models, token counts and costs.
- **Two things it shows and never writes to disk:** a session's name, which Claude Code can make
  from your first prompt, and what a permission prompt is about, such as `Edit …/src/main.go`.
- **It reads no transcripts and no sign-ins.** `loadline accounts add` reads your MCP servers from
  `.claude.json`, to copy them.

[How it works](docs/how-it-works.md) lists every field that Loadline reads, what it keeps, and every
program that it starts. [SECURITY.md](SECURITY.md) says what it defends against, what it doesn't,
and how to report a vulnerability.

## Remove it

If you made accounts with Loadline, [remove them](docs/accounts.md#remove-an-account) first. Close
your Claude Code sessions, and run:

```sh
loadline uninstall
loadline stop
```

`uninstall` takes Loadline's entries out of `settings.json` and gives you your own status line back.
It shows the changes and asks first. If you installed with `--config-dir`, give it the same flags.
If the last lines say that Loadline stays in a setting, take it out yourself. Look for `loadline` in
`settings.json` too: a hook or a status line that you wrote yourself isn't always found.
Then delete Loadline's [data folder](docs/how-it-works.md#the-data-directory), its [config
file](docs/configuration.md#where-the-file-is), and what you added to your `PATH` and your shell's
profile.

## Troubleshooting

Run `loadline doctor`. It checks the setup and says what to do about each fault. If the install
itself failed, run `./loadline doctor` in the folder you extracted. If that isn't enough, look the
message up under [Troubleshooting](docs/troubleshooting.md).

## Documentation

- [Commands](docs/commands.md)
- [Configuration](docs/configuration.md)
- [Accounts](docs/accounts.md): purposes, folders, what accounts share, API-key spend, usage credits
- [How it works](docs/how-it-works.md): what it reads, what it keeps, what install changes
- [Troubleshooting](docs/troubleshooting.md)
- [Changelog](CHANGELOG.md)

## Roadmap and contributing

Releases are planned as [milestones](https://github.com/dsj7419/loadline/milestones). Ideas that are
not scheduled yet carry the [`idea`](https://github.com/dsj7419/loadline/labels/idea) label;
comments on them are welcome. Issues labeled
[`good first issue`](https://github.com/dsj7419/loadline/labels/good%20first%20issue) are a good
place to start; see [CONTRIBUTING.md](CONTRIBUTING.md).

## Trademarks

Not affiliated with Anthropic. Claude and Claude Code are trademarks of Anthropic.

## License

[MIT](LICENSE). The release binaries include third-party software under its own licenses, listed in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
