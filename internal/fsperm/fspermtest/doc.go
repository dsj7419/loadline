// Package fspermtest builds and reads Windows access lists, plants reparse
// points and junctions, gives folders drive letters, registers sync roots and
// holds files open. It is for the tests of the code that keeps Loadline's
// files private, of what meets such files, and of the code that follows a path
// to the folder it leads to. On other systems, where a file's mode says who may
// use it, it has only IsSharingViolation, for tests that run everywhere.
package fspermtest
