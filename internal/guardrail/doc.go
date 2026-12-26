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
//     for it, on any system and processor Loadline is released for. A new
//     package is checked without being listed anywhere.
//   - The commands. From each command in cli.Run, and from the code that runs
//     before it, the tests follow every name through package cli, and fail
//     when one leads to a file that imports a package that reaches usage, or
//     that reads the token which has the running server answer. A new command
//     is checked as soon as Run has it. cmd/loadline may take usage from
//     nowhere but package cli's own commands.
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
//   - serve is the server, which collects usage and shows it.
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
// # When a test fails
//
//   - A command or package reaches usage: take the usage out of it. If it only
//     needs a helper that sits beside code that reads usage, move the helper to
//     a file that imports none of it, as cli.go, settings.go and text.go do.
//   - Code that runs before every command reaches usage: this is an init
//     function, or a variable set by a call, in a file that imports none. If
//     only a command that shows usage needs it, move the variable and what sets
//     it, together, to that command's file.
//   - A failure says "matched by name": the tests read names and not types, so
//     a method, a field or a local variable can be taken for something else of
//     the same name. Rename it, or move the helper.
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
//   - In a source archive, which has no .git, the packages, the commands and
//     the wording are not checked: those tests are skipped, though never in CI.
//   - A package-level variable declared in a file that imports no usage, but
//     assigned from one that does, such as a table of functions filled in by
//     init, is not seen.
//   - Usage that comes without an import is not seen: from a file, from the
//     output of another program, or over a connection made without net/http.
//   - Packages are read for each system and processor of a release, with cgo
//     and without it, so a file under a build tag of another kind is left out.
//     The files of package cli are all read.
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
