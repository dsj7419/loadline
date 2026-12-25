package fspermtest

// JunctionSetBy is Junction, with a function of the test's own to make the
// reparse point. Every volume at hand can hold a junction, so the function
// stands in for one that refuses.
var JunctionSetBy = junction

// SetReparsePoint is what Junction makes the reparse point with.
var SetReparsePoint = setReparsePoint
