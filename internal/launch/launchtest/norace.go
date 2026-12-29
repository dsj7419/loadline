//go:build !race

package launchtest

// raceEnabled says the race detector is on, which slows the test binary's
// exit several times over (see ReapLimit).
const raceEnabled = false
