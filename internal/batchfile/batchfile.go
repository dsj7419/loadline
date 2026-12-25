// Package batchfile holds what Loadline has to know to start a batch file on
// Windows, which runs one through cmd.exe: which file a program's name runs,
// what cmd.exe acts on in the command line, which it reads by rules of its own,
// and a line that it reads as it is meant.
package batchfile

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/dsj7419/loadline/internal/termtext"
)

// WithExtension returns the name that exec.Command starts program by on
// Windows. An absolute path that ends in an extension PATHEXT names is that
// name, whether or not there is such a file. Any other program is the one
// exec.LookPath finds, which adds each extension of PATHEXT in turn, so that
// alone it would take chrome.exe.cmd for a missing chrome.exe. A program that
// is not found stays as it is named.
func WithExtension(program string) string {
	if filepath.IsAbs(program) && endsInPathExt(program) {
		return program
	}
	if found, err := exec.LookPath(program); err == nil {
		return found
	}
	return program
}

// FileRun returns the file that exec.Command runs for program on Windows: the
// one that WithExtension names, read as Windows reads a path (asWindowsReads).
//
// A batch file is started by this name, since cmd.exe does not find it under
// every name that Windows does, such as browser.cmd with a dot after it, and
// could then run another file.
func FileRun(program string) string {
	return asWindowsReads(WithExtension(program))
}

// endsInPathExt reports whether path ends in an extension that PATHEXT names,
// in any case and with or without its dot there, or in one of os/exec's own
// when PATHEXT is not set. It reads path and PATHEXT as os/exec does.
func endsInPathExt(path string) bool {
	pathext := os.Getenv("PATHEXT")
	if pathext == "" {
		pathext = ".com;.exe;.bat;.cmd"
	}
	return slices.ContainsFunc(strings.Split(pathext, ";"), func(ext string) bool {
		return ext != "" && strings.EqualFold("."+strings.TrimPrefix(ext, "."), filepath.Ext(path))
	})
}

// asWindowsReads returns path as Windows reads it before it opens a file:
// with its "." and ".." folders resolved and the dots and blanks at its end
// dropped. Dropping them can leave a separator at the end, as it does of
// browser.cmd\... and of browser.cmd\. with a blank after it, which only a
// second pass takes off, so it repeats both until nothing changes.
// Where Windows would stop sooner, the name it reads ends in a separator and
// is no file it can run; taking more there can only find a batch file where
// Windows runs none, and the caller then starts the one that was meant.
func asWindowsReads(path string) string {
	for {
		read := strings.TrimRight(filepath.Clean(path), ". ")
		if read == path {
			return read
		}
		path = read
	}
}

// Is reports whether path names a batch file, which Windows runs through
// cmd.exe: one whose name ends in .cmd or .bat, in any case.
func Is(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".cmd" || ext == ".bat"
}

// ActsOn reports whether cmd.exe can act on char anywhere in a batch file's
// command line, in quotes too: it is a quote, an operator or the caret, the %
// or ! that expands a variable, or a line end or NUL, which can end the line.
func ActsOn(char rune) bool {
	return strings.ContainsRune("\"%!&|<>^\r\n\x00", char)
}

// First returns the first character of text that match takes, and false when
// it takes none.
func First(text string, match func(rune) bool) (char rune, found bool) {
	for _, char := range text {
		if match(char) {
			return char, true
		}
	}
	return 0, false
}

// Refusal says, for the text of an error, that the batch file program is not
// started for char: in its path when arg is -1, and otherwise in the argument
// of that index, from 0. The text counts arguments from 1. It never repeats
// one, which can hold what is not for a terminal or a log.
func Refusal(program string, arg int, char rune) string {
	place := "its path"
	if arg >= 0 {
		place = fmt.Sprintf("argument %d", arg+1)
	}
	return fmt.Sprintf("%s is a batch file, and cmd.exe would act on the %s in %s", termtext.Escape(program), charName(char), place)
}

// charName names char in a sentence: in quotes, or in words when quotes
// would show nothing between them, or an escape.
func charName(char rune) string {
	switch {
	case char == ' ':
		return "blank"
	case unicode.IsPrint(char):
		return strconv.QuoteRune(char)
	default:
		return fmt.Sprintf("character %U", char)
	}
}
