package fsperm

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// The accounts and the groups of this computer. os/user reads the same files,
// but doesn't tell who is in a group. Tests replace them.
var accountsFile, groupsFile = "/etc/passwd", "/etc/group"

// getxattr is syscall.Getxattr. Tests replace it: they cannot count on a folder
// on a file system that keeps no access lists.
var getxattr = syscall.Getxattr

// groupWriters says who may write to folder when the mode in info lets its group
// write, and whether that is nobody but the user. When Loadline cannot tell, it is
// somebody else.
func groupWriters(folder string, info fs.FileInfo) (who string, onlyUser bool) {
	_, err := getxattr(folder, "system.posix_acl_access", nil)
	if err == nil {
		// The mode shows, in place of what the group may do, the most that
		// anyone on the access list may.
		return "group or someone on its access list", false
	}
	return "group", errors.Is(err, syscall.ENODATA) && onlyUserInGroup(info)
}

// onlyUserInGroup reports whether nobody but the user is in the group of the
// folder that info describes. Ubuntu gives each account such a group, and lets it
// write to every folder the account makes.
func onlyUserInGroup(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	var user string
	var members []string
	groupKnown := false
	allRead := eachEntry(accountsFile, func(name string, id int64, fourth string) bool {
		firstGroup, err := strconv.ParseInt(fourth, 10, 64)
		if id == int64(os.Getuid()) {
			user = name
		}
		if firstGroup == int64(stat.Gid) {
			members = append(members, name)
		}
		return err == nil
	}) && eachEntry(groupsFile, func(_ string, id int64, fourth string) bool {
		if id == int64(stat.Gid) {
			groupKnown = true
			members = append(members, strings.FieldsFunc(fourth, func(r rune) bool { return r == ',' })...)
		}
		return true
	})
	// A group with nobody in it is there for programs that run with its rights.
	return allRead && groupKnown && len(members) > 0 &&
		!slices.ContainsFunc(members, func(name string) bool { return name != user })
}

// eachEntry gives take the name, the ID and the fourth field of each line of
// file, accountsFile or groupsFile, but for empty lines and comments, which the C
// library passes over too. It reports whether it could read them all and take took
// each. A line that has more come from a directory service has no ID, and so
// cannot be read.
func eachEntry(file string, take func(name string, id int64, fourth string) bool) bool {
	text, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(text)) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) < 4 {
			return false
		}
		if id, err := strconv.ParseInt(fields[2], 10, 64); err != nil || !take(fields[0], id, fields[3]) {
			return false
		}
	}
	return true
}
