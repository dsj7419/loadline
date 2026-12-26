package protocol

import (
	"bufio"
	"bytes"
)

// HookReadBuffer is the size of the slices a hook input is read in.
const HookReadBuffer = hookReadBuffer

// ValidTarget exposes validTarget to the tests.
func ValidTarget(s string) bool { return validTarget(s) }

// ScanToolInput exposes the nested tool_input scan to the tests: it reads one
// tool_input value from data and returns the members the target is worked out
// from.
func ScanToolInput(data []byte) (ToolInput, error) {
	return parseToolInput(bufio.NewReaderSize(bytes.NewReader(data), hookReadBuffer))
}
