// Package serverctl controls a Loadline server from outside its process, for
// the commands that stop one, start one or have to know which one runs: it asks
// a server to stop and waits until its process has exited, starts one and waits
// until it answers, tells which server holds the history, and decides which one
// has to stop for a server that was just installed.
//
// It says nothing to a person: it returns what came of each step, and the
// command puts that into words, with what to do next. How long to wait for a
// server is the command's to decide too. Nor does the package run a server,
// which is package cli's part, or keep the history to one, which is package
// serverlock's.
//
// No exported function returns the bytes of a server's answer, only what is
// taken from one: the server's version, whether it is a demo, and its process.
package serverctl
