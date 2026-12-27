// Package fspermtest builds and reads Windows access lists, plants reparse
// points and junctions, gives folders drive letters, finds their short names,
// registers sync roots and holds files open. It is for the tests of the code
// that keeps Loadline's files private, of what meets such files, and of the
// code that follows a path to the folder it leads to. On other systems, where a
// file's mode says who may use it, it has only IsSharingViolation, for tests
// that run everywhere.
//
// It must not import fsperm: fsperm's own tests import this package, so that
// import would form a cycle. Code that needs fsperm belongs in pathtest.
package fspermtest
