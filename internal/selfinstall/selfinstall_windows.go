package selfinstall

// movesRunningBinaryAside is whether replaceFile moves the installed binary
// aside when it cannot be replaced: Windows refuses to replace an executable
// that is running, but will rename it.
const movesRunningBinaryAside = true
