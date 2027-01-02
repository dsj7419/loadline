// Package cicheck holds the tests of one rule: no step of CI is green because
// the tests it is for did not run. It has no code of its own.
//
// A go test command that picks its tests by name, with -run, names tests that
// are there. Each alternative of the pattern matches a test in one of the
// command's packages, and each of those packages has a test that the pattern
// matches. The go command itself passes where no test matches, so a test that
// is renamed or moved would otherwise leave its step empty. The commands are
// those in .github/workflows and CONTRIBUTING.md, and the names those of the
// tests and fuzz tests in every test file of the packages, whatever system a
// file is for. One form of command is read, and any other with -run fails:
//
//	go test <flags> -run 'TestA|TestB' ./folder/ ./folder/
//
// A variable without which a test is skipped (skiptest.OnlyWith) is set in
// ci.yml.
//
// The tests do not see:
//
//   - a variable that is set in another step than the one that runs its test;
//   - a test that is there but not built for the system the step runs on;
//   - a test that was renamed, where the name in the pattern is a prefix that
//     other tests still match;
//   - a test that the command leaves out again with -skip;
//   - a -run that is not written in the command, but comes from a variable or
//     a script.
package cicheck
