//go:build !windows && !linux

package fsperm

import "io/fs"

// groupWriters always takes the group for somebody else here. macOS keeps its
// accounts in a directory service, not in /etc/passwd and /etc/group, gives them
// all the same first group, and doesn't let that group write to what an account
// makes.
func groupWriters(string, fs.FileInfo) (who string, onlyUser bool) { return "group", false }
