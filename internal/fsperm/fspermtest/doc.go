// Package fspermtest builds and reads Windows access lists, plants reparse
// points and junctions, registers sync roots and holds files open, for the
// tests of the code that keeps Loadline's files private and of what meets
// such files. On other systems, where a file's mode says who may use it, it
// has only IsSharingViolation, for tests that run everywhere.
package fspermtest
