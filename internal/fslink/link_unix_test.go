//go:build !windows

package fslink

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
)

var hardLinkRefusals = []hardLinkRefusal{
	{syscall.EXDEV, true},
	{syscall.EPERM, true},
	{syscall.ENOTSUP, true},
	{syscall.EACCES, false},
	{syscall.ENOSPC, false},
}

func TestLinkDir_MakesASymlink(t *testing.T) {
	top := t.TempDir()
	target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
	folderAt(t, target)

	mustLinkDir(t, link, target)

	if got, err := os.Readlink(link); err != nil || got != target {
		t.Errorf("Readlink = %q, %v; want %q", got, err, target)
	}
}

// With a slash after it, a link's name stands for the folder it leads to.
func TestRemoveLink_RefusesALinkNamedWithATrailingSlash(t *testing.T) {
	top := t.TempDir()
	target, link := filepath.Join(top, "shared"), filepath.Join(top, "skills")
	emptyFolderAt(t, target)
	mustLinkDir(t, link, target)
	before := filetest.Tree(t, top)

	if err := RemoveLink(link + "/"); !errors.Is(err, ErrNotALink) {
		t.Errorf("RemoveLink = %v; want ErrNotALink", err)
	}
	filetest.WantTree(t, top, before)
}
