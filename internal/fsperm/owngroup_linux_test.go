package fsperm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/dsj7419/loadline/internal/skiptest"
	"github.com/dsj7419/loadline/internal/vartest"
)

const (
	annsOwnGroup  = "ann:x:{gid}:\n"
	annInOwnGroup = "root:x:0:0:root:/root:/bin/bash\nann:x:{uid}:{gid}:Ann,,,:/home/ann:/bin/bash\n"
	annElsewhere  = "root:x:0:0:root:/root:/bin/bash\nann:x:{uid}:{other}:Ann,,,:/home/ann:/bin/bash\n"
)

// groupWritable makes a folder of mode 0775, as Ubuntu's umask has an account
// make them, and returns it with a data directory to look for in it.
func groupWritable(t *testing.T) (folder, dir, top string) {
	t.Helper()
	top = t.TempDir()
	folder = filepath.Join(top, "state")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(folder, 0o775); err != nil {
		t.Fatal(err)
	}
	return folder, filepath.Join(folder, "loadline"), top
}

// plantGroup has the files of accounts and groups hold accounts and groups for
// the rest of the test. In them, {uid} is the user's ID, {gid} that of the group
// that folder belongs to, and {stranger} and {other} are IDs of neither.
func plantGroup(t *testing.T, folder, accounts, groups string) {
	t.Helper()
	info, err := os.Stat(folder)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("the system gives no group for %s", folder)
	}
	ids := strings.NewReplacer(
		"{uid}", strconv.Itoa(os.Getuid()), "{stranger}", strconv.Itoa(os.Getuid()+1),
		"{gid}", strconv.FormatUint(uint64(stat.Gid), 10), "{other}", strconv.FormatUint(uint64(stat.Gid)+1, 10),
	)
	etc := t.TempDir()
	for name, text := range map[string]string{"passwd": accounts, "group": groups} {
		if err := os.WriteFile(filepath.Join(etc, name), []byte(ids.Replace(text)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	vartest.Set(t, &accountsFile, filepath.Join(etc, "passwd"))
	vartest.Set(t, &groupsFile, filepath.Join(etc, "group"))
}

// assertRefusesGroup checks that MovableAncestor refuses folder, of mode 0775,
// for its group.
func assertRefusesGroup(t *testing.T, folder, dir, top string) {
	t.Helper()
	got, err := MovableAncestor(dir, top)
	if want := folder + " lets group rename the folders in it (mode 0775, without the sticky bit)"; err != nil || got.Problem != want {
		t.Errorf("MovableAncestor = %+v, %v; want %q", got, err, want)
	}
}

func TestMovableAncestor_TakesAGroupThatHoldsNobodyButTheUser(t *testing.T) {
	for _, tt := range []struct{ name, accounts, groups string }{
		{"their first group", annInOwnGroup, annsOwnGroup},
		{"a group that lists them", annElsewhere, "tools:x:{gid}:ann\n"},
		{"their first group, which lists them too", annInOwnGroup, "ann:x:{gid}:ann\n"},
		{"comments and empty lines among the accounts", "# local accounts\n\n \t#bob:x:{stranger}:{gid}::/home/bob:/bin/sh\n" + annInOwnGroup, annsOwnGroup},
		{"comments and empty lines among the groups", annInOwnGroup, annsOwnGroup + "# local groups\n \t#tools:x:{gid}:bob\n\n"},
		{"others in other groups", annInOwnGroup + "bob:x:{stranger}:{other}::/home/bob:/bin/sh\n", annsOwnGroup + "bob:x:{other}:bob\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			folder, dir, top := groupWritable(t)
			plantGroup(t, folder, tt.accounts, tt.groups)

			if got, err := MovableAncestor(dir, top); err != nil || got != (Movable{}) {
				t.Errorf("MovableAncestor = %+v, %v; want none", got, err)
			}
		})
	}
}

func TestMovableAncestor_RefusesAGroupThatHoldsOrMayHoldAnyoneElse(t *testing.T) {
	for _, tt := range []struct{ name, accounts, groups string }{
		{"it lists another account", annInOwnGroup, "ann:x:{gid}:ann,bob\n"},
		{"it lists only another account", annInOwnGroup, "ann:x:{gid}:bob\n"},
		{"it lists root", annInOwnGroup, "ann:x:{gid}:root\n"},
		{"it is another account's first group", annInOwnGroup + "bob:x:{stranger}:{gid}::/home/bob:/bin/sh\n", annsOwnGroup},
		{"it is another account's first group, with a zero before its number", annInOwnGroup + "bob:x:{stranger}:0{gid}::/home/bob:/bin/sh\n", annsOwnGroup},
		{"another line for it lists another account", annInOwnGroup, annsOwnGroup + "tools:x:{gid}:bob\n"},
		{"it holds nobody, as a group for programs does", annElsewhere, "games:x:{gid}:\n"},
		{"no line is for it", annInOwnGroup, "bob:x:{other}:\n"},
		{"no line is for the user's account", "root:x:0:0:root:/root:/bin/bash\n", "ann:x:{gid}:ann\n"},
		{"an account's line is cut short", annInOwnGroup + "bob:x:{stranger}\n", annsOwnGroup},
		{"an account's first group is no number", annInOwnGroup + "bob:x:{stranger}:tools::/home/bob:/bin/sh\n", annsOwnGroup},
		{"an account's ID is no number", annInOwnGroup + "bob:x::{other}::/home/bob:/bin/sh\n", annsOwnGroup},
		{"the accounts go on in a directory service", annInOwnGroup + "+::::::\n", annsOwnGroup},
		{"a group's line is cut short", annInOwnGroup, annsOwnGroup + "tools:x\n"},
		{"the groups go on in a directory service", annInOwnGroup, annsOwnGroup + "+:::\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			folder, dir, top := groupWritable(t)
			plantGroup(t, folder, tt.accounts, tt.groups)

			assertRefusesGroup(t, folder, dir, top)
		})
	}
}

func TestMovableAncestor_RefusesAGroupItCannotReadAbout(t *testing.T) {
	for name, file := range map[string]*string{"the accounts": &accountsFile, "the groups": &groupsFile} {
		t.Run(name, func(t *testing.T) {
			folder, dir, top := groupWritable(t)
			plantGroup(t, folder, annInOwnGroup, annsOwnGroup)
			vartest.Set(t, file, filepath.Join(top, "missing"))

			assertRefusesGroup(t, folder, dir, top)
		})
	}
}

// Only the group's own right to write is the user's when nobody else is in it.
func TestMovableAncestor_RefusesWhatOthersCanWriteWhoeverIsInTheGroup(t *testing.T) {
	folder, dir, top := groupWritable(t)
	plantGroup(t, folder, annInOwnGroup, annsOwnGroup)
	for mode, who := range map[fs.FileMode]string{0o777: "group and others", 0o757: "others"} {
		if err := os.Chmod(folder, mode); err != nil {
			t.Fatal(err)
		}

		got, err := MovableAncestor(dir, top)

		if want := fmt.Sprintf("%s lets %s rename the folders in it (mode %#o, without the sticky bit)", folder, who, mode); err != nil || got.Problem != want {
			t.Errorf("MovableAncestor = %+v, %v; want %q", got, err, want)
		}
	}
}

// A folder's access list can let in accounts that are not in its group. The mode
// shows the most that the list gives them where it shows the group's rights.
func TestMovableAncestor_RefusesAFolderWhoseAccessListLetsAnotherAccountWrite(t *testing.T) {
	folder, dir, top := groupWritable(t)
	plantGroup(t, folder, annInOwnGroup, annsOwnGroup)
	if got, err := MovableAncestor(dir, top); err != nil || got != (Movable{}) {
		t.Fatalf("MovableAncestor without the list = %+v, %v; want none, or the test proves nothing", got, err)
	}
	if err := syscall.Setxattr(folder, "system.posix_acl_access", listThatLetsWrite(4242), 0); errors.Is(err, syscall.EOPNOTSUPP) {
		skiptest.OutsideCI(t, "the file system of %s keeps no access lists", folder)
	} else if err != nil {
		t.Fatal(err)
	}

	got, err := MovableAncestor(dir, top)
	if want := folder + " lets group or someone on its access list rename the folders in it (mode 0775, without the sticky bit)"; err != nil || got.Problem != want {
		t.Errorf("MovableAncestor = %+v, %v; want %q", got, err, want)
	}

	// What the command of CloseAdvice does.
	if err := os.Chmod(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := MovableAncestor(dir, top); err != nil || got != (Movable{}) {
		t.Errorf("MovableAncestor once only the owner can write = %+v, %v; want none", got, err)
	}
}

// listThatLetsWrite is the access list that setfacl gives a folder of mode 0755
// with u:<uid>:rwx, as the kernel takes it: its version, then the tag, the
// rights and the ID of each entry.
func listThatLetsWrite(uid uint32) []byte {
	const noID = ^uint32(0)
	list := binary.LittleEndian.AppendUint32(nil, 2)
	for _, entry := range []struct {
		tag, rights uint16
		id          uint32
	}{
		{tag: 0x01, rights: 7, id: noID}, // The owner.
		{tag: 0x02, rights: 7, id: uid},
		{tag: 0x04, rights: 5, id: noID}, // The group.
		{tag: 0x10, rights: 7, id: noID}, // The most that the two before get.
		{tag: 0x20, rights: 5, id: noID}, // Others.
	} {
		list = binary.LittleEndian.AppendUint16(list, entry.tag)
		list = binary.LittleEndian.AppendUint16(list, entry.rights)
		list = binary.LittleEndian.AppendUint32(list, entry.id)
	}
	return list
}

// A file system can keep access lists of a kind that the kernel does not show
// here, as NFS does, or refuse to say.
func TestMovableAncestor_RefusesAGroupWhenItCannotReadTheAccessList(t *testing.T) {
	for _, cause := range []error{syscall.EOPNOTSUPP, syscall.EACCES} {
		t.Run(cause.Error(), func(t *testing.T) {
			folder, dir, top := groupWritable(t)
			plantGroup(t, folder, annInOwnGroup, annsOwnGroup)
			vartest.Set(t, &getxattr, func(string, string, []byte) (int, error) { return 0, cause })

			assertRefusesGroup(t, folder, dir, top)
		})
	}
}
