// Package fspermtest builds and reads Windows access lists, plants reparse
// points and registers sync roots, for the tests of the code that keeps
// Loadline's files private, and gives folders drive letters, for the tests of
// the code that follows a path to the folder it leads to. It has nothing to
// offer on other systems, where a file's mode says who may use it.
package fspermtest
