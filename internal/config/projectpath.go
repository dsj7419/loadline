package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/dsj7419/loadline/internal/projectmap"
)

// pattern returns Path with a leading ~ replaced by home. The rest is left as
// it is, a .. in it too, which projectmap.New refuses. pattern refuses only
// what New does not: a path that is not absolute, one with a character that was
// lost as the file was read, and on Windows one that no folder there can match.
func (p ProjectSetting) pattern(home string) (string, error) {
	fromHome := len(p.Path) > 1 && p.Path[0] == '~' && os.IsPathSeparator(p.Path[1])
	switch {
	case strings.TrimSpace(p.Path) == "":
		return "", errors.New("must not be empty")
	case strings.ContainsRune(p.Path, utf8.RuneError):
		// The decoder puts it where the file is not UTF-8.
		return "", fmt.Errorf("%q holds U+FFFD, which stands for a character that could not be read: "+
			"the file is probably not saved as UTF-8; save it as UTF-8 and write the path again", p.Path)
	case !fromHome && !filepath.IsAbs(p.Path):
		return "", fmt.Errorf("%q must be an absolute path or start with ~/", p.Path)
	case fromHome && !filepath.IsAbs(home):
		return "", fmt.Errorf("%q starts from the home directory, whose absolute path is not known", p.Path)
	}
	if runtime.GOOS == "windows" {
		if err := checkWindowsPattern(filepath.ToSlash(p.Path)); err != nil {
			return "", fmt.Errorf("%q matches no folder: %w", p.Path, err)
		}
	}
	if fromHome {
		// The home directory is cleaned, so that a . in it is not taken for
		// one in the pattern.
		return filepath.Clean(home) + p.Path[1:], nil
	}
	return p.Path, nil
}

// checkWindowsPattern returns an error when no folder on Windows matches
// pattern, which is absolute or starts with ~/ and is written with forward
// slashes, because the system never names one so.
func checkWindowsPattern(pattern string) error {
	if err := checkWindowsRoot(pattern); err != nil {
		return err
	}
	if len(pattern) > 1 && pattern[1] == ':' {
		pattern = pattern[2:] // the drive
	}
	for name := range strings.SplitSeq(pattern, "/") {
		if i := strings.IndexAny(name, `<>:"|`); i >= 0 {
			return fmt.Errorf("the name %q holds %q, which Windows does not allow", name, name[i:i+1])
		}
		// projectmap.New has an error of its own for these two.
		if name == "." || name == ".." {
			continue
		}
		if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
			return fmt.Errorf("the name %q ends in a dot or a blank, which Windows drops", name)
		}
	}
	return nil
}

// checkWindowsRoot returns an error when pattern begins as no working folder
// does: with \\?\, \??\ or \\.\, which Windows puts before the path of a file
// it is to take as it is or the name of a device, or with more than two slashes.
func checkWindowsRoot(pattern string) error {
	for _, prefix := range []string{"//?/", "/??/", "//./"} {
		path, prefixed := strings.CutPrefix(pattern, prefix)
		if !prefixed {
			continue
		}
		if len(path) > 4 && strings.EqualFold(path[:4], "UNC/") {
			return writeAs("//" + path[4:])
		}
		if len(path) > 2 && path[1:3] == ":/" {
			return writeAs(path)
		}
		return errors.New("it must begin with a drive or a share, as D:/work and //files/shared do")
	}
	if strings.HasPrefix(pattern, "///") {
		return writeAs("//" + strings.TrimLeft(pattern, "/"))
	}
	return nil
}

// writeAs returns the error that says to write a pattern as path. If path
// would be refused in its turn, it returns the reason for that instead.
func writeAs(path string) error {
	if err := checkWindowsPattern(path); err != nil {
		return err
	}
	var refused *projectmap.EntryError
	if _, err := projectmap.New([]projectmap.Entry{{Path: path, Pattern: path}}); errors.As(err, &refused) {
		return refused.Err
	}
	return fmt.Errorf("write it as %q", path)
}
