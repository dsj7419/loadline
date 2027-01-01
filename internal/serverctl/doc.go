// Package serverctl controls a Loadline server from outside its process, for
// the commands that stop one, start one or have to know which one runs.
//
// It says nothing to a person: it returns what came of each step, and the
// command puts that into words. Nor does it run a server, which is package
// daemon's part, or keep the history to one, which is package serverlock's.
//
// No exported function returns the bytes of a server's answer, only what is
// taken from one: the server's version, whether it is a demo, and its process.
package serverctl
