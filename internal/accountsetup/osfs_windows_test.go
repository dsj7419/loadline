package accountsetup

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
)

// exactly is path as Windows takes it letter for letter, with a blank at its end.
func exactly(path string) string { return `\\?\` + path }

// moveExactly gives the folder path the name to, which can end in a blank or lie
// below a folder whose name does, and removes top, which is to or above it, when
// the test ends.
func moveExactly(t *testing.T, path, to, top string) {
	t.Helper()
	t.Cleanup(func() {
		if err := os.RemoveAll(exactly(top)); err != nil {
			t.Error(err)
		}
	})
	if err := os.MkdirAll(exactly(filepath.Dir(to)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, exactly(to)); err != nil {
		t.Fatal(err)
	}
}

// twoFolders makes the folders "acct " and "acct" in top.
func twoFolders(t *testing.T, top string) (blank, beside string) {
	t.Helper()
	blank, beside = filepath.Join(top, "acct "), filepath.Join(top, "acct")
	folderAt(t, beside)
	moveExactly(t, beside, blank, blank)
	folderAt(t, beside)
	return blank, beside
}

// takenFor is how a path is refused that Windows takes for another one.
func takenFor(path, other string) string {
	return fmt.Sprintf(`Windows drops the blanks and dots at the end of a name and takes "%s" for "%s"`, path, other)
}

// An answer about "acct" would pass for one about "acct ".
func TestOSFS_RefusesAPathThatWindowsTakesForAnother(t *testing.T) {
	blank, beside := twoFolders(t, t.TempDir())
	for name, ask := range map[string]func(path string) (any, error){
		"Inspect": func(path string) (any, error) { return OSFS{}.Inspect(path) },
		"Follow":  func(path string) (any, error) { return OSFS{}.Follow(path) },
		"Target":  func(path string) (any, error) { return OSFS{}.Target(path) },
		"Names":   func(path string) (any, error) { return OSFS{}.Names(path) },
		"List": func(path string) (any, error) {
			folders, _, err := OSFS{}.List(path)
			return folders, err
		},
		"ReadFile":                  func(path string) (any, error) { return OSFS{}.ReadFile(path) },
		"SameFile, the first path":  func(path string) (any, error) { return OSFS{}.SameFile(path, beside) },
		"SameFile, the second path": func(path string) (any, error) { return OSFS{}.SameFile(beside, path) },
	} {
		got, err := ask(blank)
		if err == nil || err.Error() != takenFor(blank, beside) || !reflect.ValueOf(got).IsZero() {
			t.Errorf("%s = %+v, %v; want only the error %q", name, got, err, takenFor(blank, beside))
		}
	}
}

// What a path leads to can have such a name.
func TestOSFS_FollowsALinkToAFolderWhoseNameEndsInABlank(t *testing.T) {
	top := t.TempDir()
	blank, beside := twoFolders(t, top)
	link := filepath.Join(top, "link")
	fspermtest.Junction(t, link, exactly(blank))
	// With a separator after it, the blank is not at the end of the path.
	want := pathtest.FolderID(t, blank+`\`)
	if want == pathtest.FolderID(t, beside) {
		t.Fatal("the two folders are one, so the test proves nothing")
	}

	got, err := OSFS{}.Follow(link)

	if err != nil || got.ID != want || !got.Folder {
		t.Errorf("Follow = %+v, %v; want the folder %+v", got, err, want)
	}
}

func TestPlan_TakesNoLinkToTheWrongFolderForTheRightOne(t *testing.T) {
	for _, mainEndsInABlank := range []bool{false, true} {
		l := newHome(t)
		setUp(t, l)
		blank, beside := twoFolders(t, l.Home)
		mains, accounts := beside, exactly(blank)
		if mainEndsInABlank {
			mains, accounts = accounts, mains
		}
		main, account := filepath.Join(l.Main, "skills"), filepath.Join(l.Folder, "skills")
		for path, target := range map[string]string{main: mains, account: accounts} {
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
			fspermtest.Junction(t, path, target)
		}

		got := mustPlan(t, l)

		want := Setup{Conflicts: []Conflict{{Path: account, Problem: "already exists and is not a link to " + main + ". " + movedByHand}}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("with the main account's skills in %q, Plan = %+v; want %+v", mains, got, want)
		}
	}
}

// Each path in the account's folder goes on from the link, so nothing asks for the
// name that Windows would take for another.
func TestPlan_SharesWhatIsBehindANameThatEndsInABlank(t *testing.T) {
	for name, move := range map[string]func(t *testing.T, l Layout, blank string){
		"the main account's folder": func(t *testing.T, l Layout, blank string) {
			t.Helper()
			moveExactly(t, l.Main, blank, blank)
			fspermtest.Junction(t, l.Main, exactly(blank))
		},
		"its skills": func(t *testing.T, l Layout, blank string) {
			t.Helper()
			moveExactly(t, filepath.Join(l.Main, "skills"), blank, blank)
			fspermtest.Junction(t, filepath.Join(l.Main, "skills"), exactly(blank))
		},
		"its skills, further below": func(t *testing.T, l Layout, blank string) {
			t.Helper()
			moveExactly(t, filepath.Join(l.Main, "skills"), filepath.Join(blank, "skills"), blank)
			fspermtest.Junction(t, filepath.Join(l.Main, "skills"), exactly(filepath.Join(blank, "skills")))
		},
	} {
		for _, neighbor := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, with a folder beside it: %t", name, neighbor), func(t *testing.T) {
				l := newHome(t)
				move(t, l, filepath.Join(l.Home, "acct "))
				if neighbor {
					folderAt(t, filepath.Join(l.Home, "acct"))
				}

				mustApply(t, mustPlanSteps(t, l))

				wantShared(t, l)
				if skill, err := os.ReadFile(filepath.Join(l.Folder, "skills", "moor", "SKILL.md")); err != nil || len(skill) == 0 {
					t.Errorf("the skill in the account's folder is %q, %v; want the main account's", skill, err)
				}
				if again := mustPlan(t, l); !reflect.DeepEqual(again, Setup{}) {
					t.Errorf("Plan again = %+v; want nothing", again)
				}
			})
		}
	}
}

// Only where nothing leads into the account's folder may a text say that it can be
// deleted, and what is behind such a name is not known.
func TestTies_CannotTellWhatLeadsThroughANameThatEndsInABlank(t *testing.T) {
	for _, tt := range []struct {
		name string
		// make has something lead into the account's folder, and returns the
		// accounts beside it. blank is a path to use for that.
		make func(t *testing.T, l *Layout, blank string) (others []string)
	}{
		{"the home directory", func(t *testing.T, l *Layout, blank string) []string {
			t.Helper()
			moveExactly(t, l.Home, filepath.Join(blank, "home"), blank)
			*l = layoutIn(filepath.Join(blank, "home"))
			folderAt(t, filepath.Join(l.Folder, "todos"))
			linkAt(t, filepath.Join(l.Main, "mine"), filepath.Join(l.Folder, "todos"))
			return nil
		}},
		{"the main account's folder", func(t *testing.T, l *Layout, blank string) []string {
			t.Helper()
			moveExactly(t, l.Main, blank, blank)
			fspermtest.Junction(t, l.Main, exactly(blank))
			folderAt(t, l.Folder)
			linkAt(t, filepath.Join(l.Folder, "mine"), filepath.Join(l.Main, "todos"))
			return nil
		}},
		{"another account's folder", func(t *testing.T, l *Layout, blank string) []string {
			t.Helper()
			other := filepath.Join(l.Home, "c")
			folderAt(t, other)
			moveExactly(t, other, filepath.Join(blank, "c"), blank)
			folderAt(t, filepath.Join(l.Folder, "todos"))
			fspermtest.Junction(t, filepath.Join(blank, "c", "mine"), filepath.Join(l.Folder, "todos"))
			return []string{filepath.Join(blank, "c")}
		}},
	} {
		for _, neighbor := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, with a folder beside it: %t", tt.name, neighbor), func(t *testing.T) {
				l := newHome(t)
				blank := filepath.Join(filepath.Dir(l.Home), "acct ")
				beside := strings.TrimSuffix(blank, " ")
				others := tt.make(t, &l, blank)
				if neighbor {
					folderAt(t, beside)
				}

				got, err := Ties(l, others, OSFS{})

				if want := takenFor(blank, beside); err == nil || err.Error() != want || !reflect.DeepEqual(got, Connections{}) {
					t.Errorf("Ties = %+v, %v; want only the error %q", got, err, want)
				}
				for _, other := range others {
					ties, err := Through(other, l.Folder, OSFS{})
					if want := takenFor(blank, beside); err == nil || err.Error() != want || len(ties) > 0 {
						t.Errorf("Through = %q, %v; want only the error %q", ties, err, want)
					}
				}
			})
		}
	}
}

// The way there could be through one of the account's links, which the main account
// would lose.
func TestPlanRemoval_StopsAtALinkOfTheMainAccountThroughANameThatEndsInABlank(t *testing.T) {
	for _, below := range []string{"", "skills"} {
		l := sharingHome(t)
		blank := filepath.Join(l.Home, "acct ")
		link, to := filepath.Join(l.Main, "skills"), filepath.Join(blank, below)
		moveExactly(t, link, to, blank)
		fspermtest.Junction(t, link, exactly(to))

		got, err := PlanRemoval(l, OSFS{})

		want := "cannot tell where " + link + " leads: " + takenFor(blank, filepath.Join(l.Home, "acct")) + ". Nothing was changed"
		if err == nil || err.Error() != want || !reflect.DeepEqual(got, Removal{}) {
			t.Errorf("PlanRemoval = %+v, %v; want only the error %q", got, err, want)
		}
	}
}

// The link to the root of a drive has another ID than the root, and the folder
// goes by that of the root.
func TestTies_FindsTheMainAccountsFolderAtTheRootOfADrive(t *testing.T) {
	l := sharingHome(t)
	mustApply(t, mustPlanRemoval(t, l).Steps)
	moved, big := filepath.Join(l.Home, "moved"), filepath.Join(l.Home, "big")
	moveTo(t, l.Main, moved)
	drive := fspermtest.Subst(t, moved)
	fspermtest.Junction(t, l.Main, drive)
	folderAt(t, big)
	linkAt(t, filepath.Join(l.Main, "store"), big)
	for name, target := range map[string]string{
		"notes": filepath.Join(l.Main, "todos"),
		"all":   l.Main,
		"drive": drive,
		"far":   filepath.Join(l.Main, "store"),
	} {
		linkAt(t, filepath.Join(l.Folder, name), target)
	}

	got, err := Ties(l, nil, OSFS{})

	at := func(name string) string { return filepath.Join(l.Folder, name) + " leads to " }
	want := Connections{
		Ties: []string{
			at("all") + l.Main,
			at("drive") + l.Main,
			at("far") + filepath.Join(l.Main, "store") + ", and from there to " + big,
			at("notes") + filepath.Join(l.Main, "todos"),
		},
		Elsewhere: []string{filepath.Join(l.Main, "store") + " leads to " + big},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Ties = %+v, %v; want %+v", got, err, want)
	}
}

// A folder that a volume is mounted in is a link to the volume's GUID name. To
// mount one takes an administrator.
func TestTies_FindsTheMainAccountsFolderOnAMountedVolume(t *testing.T) {
	const volume = `\\?\Volume{0f0f0f0f-0f0f-0f0f-0f0f-0f0f0f0f0f0f}\`
	f, l := fakeHome(t)
	f.folder(l.Folder)
	f.folder(volume)
	f.folder(volume + "todos")
	f.link(l.Main, volume)
	notes := filepath.Join(l.Folder, "notes")
	f.link(notes, filepath.Join(l.Main, "todos"))

	got, err := Ties(l, nil, f)

	want := Connections{Ties: []string{notes + " leads to " + filepath.Join(l.Main, "todos")}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Ties = %+v, %v; want %+v", got, err, want)
	}
}

// The system can follow such a link, and it could go through one of the account's.
func TestPlanRemoval_StopsAtALinkOfTheMainAccountWhoseOwnNameEndsInABlank(t *testing.T) {
	l := sharingHome(t)
	link := filepath.Join(l.Main, "mine ")
	fspermtest.Junction(t, exactly(link), filepath.Join(l.Folder, "skills"))

	got, err := PlanRemoval(l, OSFS{})

	want := "cannot tell where " + link + " leads: " + takenFor(link, filepath.Join(l.Main, "mine")) + ". Nothing was changed"
	if err == nil || err.Error() != want || !reflect.DeepEqual(got, Removal{}) {
		t.Errorf("PlanRemoval = %+v, %v; want only the error %q", got, err, want)
	}
}

// The drive can be away behind a link too. What is gone from one that is there
// needs nothing any more.
func TestTies_CannotTellWhatAnAccountOnADriveThatIsAwayNeeds(t *testing.T) {
	const away, present = `Y:\`, `X:\`
	for _, tt := range []struct {
		name string
		// make returns the account's folder.
		make func(f *fakeFS, home string) string
		want string
	}{
		{"on the drive", func(*fakeFS, string) string { return away + "c" }, away + "c cannot be searched, as " + away + " is not there now"},
		{"below a link to the drive", func(f *fakeFS, home string) string {
			f.link(filepath.Join(home, "hub"), away)
			return filepath.Join(home, "hub", "c")
		}, "HOME" + `\hub\c cannot be searched, as ` + away + " is not there now"},
		{"a link to a folder on the drive", func(f *fakeFS, home string) string {
			f.link(filepath.Join(home, "c"), away+"c")
			return filepath.Join(home, "c")
		}, "HOME" + `\c cannot be searched, as ` + away + " is not there now"},
		{"gone from a drive that is there", func(*fakeFS, string) string { return present + "c" }, ""},
		{"gone from below a link to one that is there", func(f *fakeFS, home string) string {
			f.link(filepath.Join(home, "hub"), present)
			return filepath.Join(home, "hub", "c")
		}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, l := fakeHome(t)
			f.folder(l.Folder)
			f.folder(present)
			other := tt.make(f, l.Home)

			found, err := Ties(l, []string{other}, f)
			through, throughErr := Through(other, l.Folder, f)

			want := strings.Replace(tt.want, "HOME", l.Home, 1)
			for _, err := range []error{err, throughErr} {
				if (err == nil) != (want == "") || err != nil && err.Error() != want {
					t.Errorf("the error is %v; want %q", err, want)
				}
			}
			if !reflect.DeepEqual(found, Connections{}) || len(through) > 0 {
				t.Errorf("Ties = %+v, Through = %q; want none", found, through)
			}
		})
	}
}
