//go:build !windows

package fspath

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// notDir reports a failure to look at a path that comes from a file lying where
// a folder was expected. Go maps only ENOENT to fs.ErrNotExist.
func notDir(err error) bool { return errors.Is(err, syscall.ENOTDIR) }

// finalPath returns path with every symbolic link in it followed. Tests
// replace it: no file system at hand fails to say.
var finalPath = func(path string) (string, error) {
	final, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", path, err)
	}
	return final, nil
}

// Inspect tells what path itself is, a link not followed.
func Inspect(path string) (Entry, error) { return look(path, os.Lstat) }

func follow(path string) (Entry, error) { return look(path, os.Stat) }

// look tells what stat, os.Lstat or os.Stat, finds at path.
func look(path string, stat func(string) (fs.FileInfo, error)) (Entry, error) {
	info, err := stat(path)
	if err != nil {
		return Entry{}, fmt.Errorf("read %s: %w", path, err)
	}
	sys, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return Entry{}, fmt.Errorf("read %s: the system gives no count of its names", path)
	}
	link, reparse := info.Mode()&fs.ModeSymlink != 0, NotReparse
	if link {
		reparse = NameSurrogate
	}
	return Entry{
		Link:    link,
		Reparse: reparse,
		Folder:  info.IsDir(),
		Names:   uint64(sys.Nlink),                     //nolint:unconvert,nolintlint // Nlink is uint16 on macOS and uint64 on Linux
		ID:      indexFileID(uint64(sys.Dev), sys.Ino), //nolint:gosec,unconvert,nolintlint // Dev is int32 on macOS and uint64 on Linux; a device number is never negative
	}, nil
}

// InspectAsOwner is Inspect here: a path's own mode keeps nobody from looking
// at it.
func InspectAsOwner(path string) (Entry, error) { return Inspect(path) }

// IsNameSurrogate reports whether path itself is a symbolic link, the only
// link here, which stands for another path.
func IsNameSurrogate(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	return info.Mode()&fs.ModeSymlink != 0, nil
}

// SyncRoot never says path is in a folder that a cloud service keeps in
// sync: only Windows tells which folders those are.
func SyncRoot(string) (root, provider string, under bool, err error) { return "", "", false, nil }

func removeFolder(path string, id FileID) error {
	now, err := Inspect(path)
	switch {
	case err != nil:
		return err
	case now.ID != id:
		return fmt.Errorf("another has its place: %w", fs.ErrNotExist)
	}
	return os.Remove(path)
}
