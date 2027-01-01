//go:build race

package skiptest

// UnderRace says that the race detector is on, which slows the code it
// instruments several times over, and unevenly.
const UnderRace = true
