// Package guardrail holds the tests of one rule: Loadline treats accounts by
// purpose, never by capacity. It does not order, choose or suggest an account
// by how much of its limits is left, and it does not lead a session from one
// account to another.
//
// The reason is Anthropic's terms. Keeping several accounts for distinct
// purposes is fine; using them to get around usage limits is not. A project
// whose account is at its limit waits for the reset, or uses that account's
// own usage credits.
//
// The package has no code of its own. Its tests check:
//
//   - The view. No field of the dashboard's view, no other JSON name in
//     package server and no kind of alert speaks of choosing by capacity, and
//     the accounts are listed by config directory whatever they have used.
//   - The packages. Only those listed in the tests may reach the packages
//     that hold usage, or through which a program could ask the running server
//     for it, on any system and processor Loadline is released for. The token,
//     which has that server answer, counts as such a way. A new package is
//     checked without being listed anywhere.
//   - The commands. Those that start or set up an account are in package
//     accountcmd, which is checked as any other package. The tests check that
//     cli.Run sends exactly those commands there and hands them nothing of
//     package cli or of a package that reaches usage, and that nothing else in
//     package cli calls them. Only package cli may lead to accountcmd, and
//     cmd/loadline through it: another package that may reach usage could
//     choose an account by it and start claude there. A new command has to be
//     put in one of two lists. cmd/loadline may use only Run of package cli.
//   - The wording. No text a user reads, in the product or its documents,
//     matches a phrase in testdata/phrases.txt. That is every string in Go and
//     in a stylesheet, everything but comments and class attributes in
//     TypeScript, and the whole of any other file. A file that git does not
//     track yet is read too, up to 1 MiB, and any larger one once git tracks
//     it. testdata/skip.txt names the files left out, and why.
//
// # The commands that may reach usage
//
// These commands show usage, take it in, or start and stop the server that
// does. None of them chooses an account.
//
//   - serve runs the server, package daemon, which collects usage and shows it.
//   - status prints the running server's view.
//   - open starts the server if need be, and opens the dashboard.
//   - hook forwards a Claude Code hook event to the server.
//   - tap forwards the status line's input, usage included, to the server.
//   - doctor checks the setup, the server and the feeds that reach it.
//   - stop asks the running server to stop.
//   - install hands a running server over to the binary it has just installed.
//   - token changes the ingest token, stopping the server and starting it again
//     so it serves the new one.
//
// The other commands of package cli are uninstall, version and help. They have
// no need of usage, but the tests do not hold them to that: none of them starts
// or sets up an account.
//
// # When a test fails
//
//   - A package reaches usage: take the usage out of it. If it only needs a
//     helper that sits beside code that reads usage, move the helper to a
//     package that imports none of it.
//   - A package leads to accountcmd: leave it to the user to run the command.
//     If the package only needs a helper that sits beside the commands, move
//     the helper to a package of its own.
//   - Run could read usage for every command, or in the case of one that starts
//     or sets up an account: do that in the case of the command that shows
//     usage, or in its function in another file. What every command needs can be
//     a constant, or in a package that reaches no usage. The tests read names,
//     so something of another kind that has the name of a function, variable or
//     type of package cli needs a new name.
//   - A command is new: if it starts or sets up an account, it belongs in
//     package accountcmd and in accountCommands. Any other goes in
//     otherCommands.
//   - A failure says "in a file git does not track": the file is not in the
//     repository yet. Delete it or have git ignore it, unless you mean to add
//     it.
//   - A phrase matches: say what the product does in other words. If the
//     sentence cannot be put another way, the phrase may be too broad; change
//     the list only where no text that breaks the rule gets through.
//
// Adding a package or a command to a list of those that may reach usage
// changes what the rule covers, and needs a reason of its own.
//
// # What the tests miss
//
// They are a tripwire, not a proof.
//
//   - A sentence or a JSON name that breaks the rule in words of its own. The
//     lists hold the wording thought of so far. They leave out what honest text
//     needs as well, such as "side by side" in a sentence, and "left", "next" or
//     "available" in a name.
//   - In a source archive, which has no .git, the packages, the commands and
//     the wording are not checked: those tests are skipped, though never in CI.
//   - A package that may reach usage can store some in a variable of a third
//     package or in the environment, where a command that starts or sets up an
//     account could read it. Package cli could do so before Run. That is not
//     seen.
//   - What a command that may reach usage does itself is not checked. It could
//     choose an account by it and run loadline start as a program or, in
//     package cli, through Run. Only a plain call of Run is seen there, not one
//     by another name or as (Run)(args), nor one by a package Run is handed to.
//   - Usage that comes without an import is not seen: from a file, from the
//     output of another program, or over a connection made without net/http.
//   - Packages are read for each system and processor of a release, with cgo
//     and without it, so a file under a build tag of another kind is left out,
//     in package accountcmd too.
//   - A JSON name is read from a struct's tag or a map's key. One that a type
//     writes in its own MarshalJSON is not, nor is one of an answer whose type
//     is declared outside package server, other than the view.
//   - Lines are read as one within a paragraph, a list item, a quote or a
//     comment, and in TypeScript only where a line ends in a word or a comma
//     and the next begins with a word. A phrase that wraps beside other
//     punctuation there is missed.
//   - A phrase is missed where a value breaks it up, as in "switch to %s
//     account", or an element with attributes, unless it is a JSX one with only
//     a class, or where the program puts it together from separate strings.
//     Strings added with + are read as one.
//   - In JSX text, what follows two slashes and a space, or stands between a
//     slash and a star after a space and the next star and slash, is taken for
//     a comment.
//   - Pictures, release notes, pull requests and the repository's own
//     description are not read at all.
//
// A person reviewing a change must still ask: does anything rank, suggest,
// route or carry a session across accounts by remaining usage?
package guardrail
