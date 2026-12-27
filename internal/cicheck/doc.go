// Package cicheck holds the test of one rule: a go test command that picks its
// tests by name, with -run, names tests that are there. Each alternative of
// the pattern matches a test in one of the command's packages, and each of
// those packages has a test that the pattern matches. The go command itself
// passes where no test matches, so a test that is renamed or moved would
// otherwise leave its step in CI green and empty.
//
// The package has no code of its own. Its test reads the commands in
// .github/workflows and CONTRIBUTING.md, and the names of tests and fuzz tests
// from every test file of the packages, whatever system a file is for. It reads
// one form of command, and any other with -run fails it:
//
//	go test <flags> -run 'TestA|TestB' ./folder/ ./folder/
//
// It does not see:
//
//   - a test that runs and skips itself;
//   - a test that is there but not built for the system the step runs on;
//   - a test that the command leaves out again with -skip;
//   - a -run that is not written in the command, but comes from a variable or
//     a script.
package cicheck
