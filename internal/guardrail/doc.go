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
//   - The view. No JSON field of the dashboard's API, and no kind of alert,
//     has a name that speaks of choosing by capacity, and the accounts are
//     listed by config directory whatever they have used.
//   - The packages. Only those listed in the tests may reach the packages
//     that hold usage, or through which a program could ask the running server
//     for it. A new package is checked without being listed anywhere.
//   - The commands. From each command in cli.Run, the tests follow every name
//     through package cli, and fail when one leads to a file that imports a
//     package that reaches usage. A new command is checked as soon as Run has
//     it.
//   - The wording. No text a user reads, in the product or its documents,
//     matches a phrase in testdata/phrases.txt. testdata/skip.txt names the
//     files left out, and why.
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
//
// # When a test fails
//
//   - A command or package reaches usage: take the usage out of it. If it only
//     needs a helper that sits beside code that reads usage, move the helper to
//     a file that imports none of it, as cli.go, settings.go and text.go do.
//   - A failure says "matched by name": the tests read names and not types, so
//     a method, a field or a local variable can be taken for something else of
//     the same name. Rename it, or move the helper.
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
//   - A package-level variable declared in a file that imports no usage, but
//     assigned from one that does, such as a table of functions filled in by
//     init, is not seen.
//   - go list describes the system the tests run on, so an import in a file
//     for another system is seen only there. The files of package cli are read
//     for every system.
//   - In text, wrapped lines are read as one within a paragraph or a list item.
//     In TypeScript they are only where a line ends in a word or a comma and
//     the next begins with a word. A phrase that wraps beside other
//     punctuation there, or that markup or a value breaks up in any file, is
//     missed, and so is one split over two TypeScript strings.
//   - Pictures, release notes, pull requests and the repository's own
//     description are not read at all.
//
// A person reviewing a change must still ask: does anything rank, suggest,
// route or carry a session across accounts by remaining usage?
package guardrail
