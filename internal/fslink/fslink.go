// Package fslink makes, reads and removes the links through which one folder
// shares what another holds.
package fslink

import (
	"errors"
	"os"

	"github.com/dsj7419/loadline/internal/fsperm"
)

// ErrNotALink is the answer for a path that is no link to another path.
var ErrNotALink = errors.New("not a link to another path")

// ErrNetworkTarget is the answer on Windows for a target on a network share.
var ErrNetworkTarget = errors.New("a junction cannot lead to a network path")

// ErrHardLinkUnsupported is the answer where the file system can make no hard
// link.
var ErrHardLinkUnsupported = errors.New("the file system cannot hard-link the file")

var (
	errRelative        = errors.New("the path is not absolute")
	errNotAFolder      = errors.New("the target is not a folder")
	errTargetIsAFolder = errors.New("the target is a folder")
	errTargetIsALink   = errors.New("the target is itself a link")
)

// Tests replace these.
var (
	inspect        = fsperm.Inspect
	createHardLink = os.Link
)

// Target returns the absolute path that the link at path leads to.
func Target(string) (string, error) { return "", errors.ErrUnsupported }

// LinkDir makes link lead to the folder target.
func LinkDir(string, string) error { return errors.ErrUnsupported }

// HardLink gives the file target a second name, link.
func HardLink(string, string) error { return errors.ErrUnsupported }

// SameFile reports whether a and b are names of one file.
func SameFile(string, string) (bool, error) { return false, errors.ErrUnsupported }

// RemoveLink removes the link at path, and never what it leads to.
func RemoveLink(string) error { return errors.ErrUnsupported }
