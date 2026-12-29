//go:build !windows

package selfinstall

// movesRunningBinaryAside is whether replaceFile moves the installed binary
// aside when it cannot be replaced. A running executable can be replaced
// here: what runs it keeps the file it started from.
const movesRunningBinaryAside = false
