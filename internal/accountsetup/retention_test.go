package accountsetup

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
)

// noSettings stands for a settings file that is not there.
const noSettings = "none"

// putSettings gives f the settings file path, unless there is none.
func putSettings(f *fakeFS, path, content string) {
	if delete(f.entries, path); content != noSettings {
		f.file(path, content)
	}
}

// Claude Code deletes old transcripts by the cleanupPeriodDays that a session
// sees, and through the links these are the main account's too. A session of the
// account can run without the shared settings, and then only its own count.
func TestPlan_KeepsTranscriptsAsLongAsTheMainAccountDoes(t *testing.T) {
	for _, tt := range []struct {
		shared, own string
		// days is what is set, "" for nothing, and was what is said to be there.
		days, was string
	}{
		{`{"cleanupPeriodDays": 365}`, noSettings, "365", ""},
		{`{"cleanupPeriodDays": 365}`, `{"model": "opus"}`, "365", ""},
		{`{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 20}`, "365", "20"},
		{`{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 364}`, "365", "364"},
		{`{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 365}`, "", ""},
		{`{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 3.65e2}`, "", ""},
		{`{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 400}`, "", ""},
		{`{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 1e300}`, "", ""},
		// The shorter time is the user's choice for these transcripts.
		{`{"cleanupPeriodDays": 7}`, noSettings, "7", ""},
		{`{"cleanupPeriodDays": 7}`, `{"cleanupPeriodDays": 20}`, "", ""},
		// Without a value it is 30 days.
		{`{}`, noSettings, "", ""},
		{`{}`, `{"model": "opus"}`, "", ""},
		{`{}`, `{"cleanupPeriodDays": 29}`, "30", "29"},
		{`{}`, `{"cleanupPeriodDays": 30}`, "", ""},
		{noSettings, noSettings, "", ""},
		{noSettings, `{"cleanupPeriodDays": 7}`, "30", "7"},
		{"\ufeff" + `{"cleanupPeriodDays": 365}`, "\ufeff" + `{"cleanupPeriodDays": 20}`, "365", "20"},
	} {
		for _, inUse := range []bool{true, false} {
			if !inUse && tt.own != noSettings {
				continue
			}
			t.Run(fmt.Sprintf("%s and %s, in use %v", tt.shared, tt.own, inUse), func(t *testing.T) {
				f, l := fakeHome(t)
				l.Bin = ""
				own := filepath.Join(l.Folder, settingsName)
				putSettings(f, filepath.Join(l.Main, settingsName), tt.shared)
				if inUse {
					f.share(l)
					putSettings(f, own, tt.own)
				}

				setup := planFake(t, f, l)

				var want []Step
				if tt.days != "" {
					want = []Step{{Op: KeepDays, Path: own, Content: []byte(tt.days), Was: tt.was}}
				}
				if got := about(setup.Steps, l.Folder, settingsName); !reflect.DeepEqual(got, want) {
					t.Errorf("the steps about the settings are %+v; want %+v", got, want)
				}
				if len(setup.Conflicts) > 0 {
					t.Errorf("Conflicts = %v; want none", setup.Conflicts)
				}
				const why = "deletes transcripts"
				said := slices.ContainsFunc(setup.Notes, func(note string) bool { return strings.Contains(note, why) })
				if said != (tt.days != "") {
					t.Errorf("Notes = %q; want one that says why the settings change: %v", setup.Notes, tt.days != "")
				}
			})
		}
	}
}

// The account's own number is the longer one, and it counts for nothing any more:
// the main account's sessions delete the transcripts of both.
func TestPlan_TellsOfTheMainAccountsShorterTime(t *testing.T) {
	for _, tt := range []struct{ shared, own, days, kept string }{
		{`{"cleanupPeriodDays": 60}`, `{"cleanupPeriodDays": 365}`, "60", "365"},
		{`{}`, `{"cleanupPeriodDays": 365}`, "30", "365"},
		{noSettings, `{"cleanupPeriodDays": 31}`, "30", "31"},
		{`{"cleanupPeriodDays": 7}`, `{"cleanupPeriodDays": 20}`, "7", "20"},
		{`{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 365}`, "", ""},
		{`{"cleanupPeriodDays": 7}`, `{}`, "", ""},
	} {
		f, l := fakeHome(t)
		main, own := filepath.Join(l.Main, settingsName), filepath.Join(l.Folder, settingsName)
		f.folder(l.Folder)
		putSettings(f, main, tt.shared)
		putSettings(f, own, tt.own)

		notes := planFake(t, f, l).Notes

		want := "This account shares its transcripts with the main one, whose sessions delete them after " + tt.days + " days, though " + own + " says " + tt.kept +
			". To keep them that long, set cleanupPeriodDays to " + tt.kept + " in " + main + "."
		told := slices.ContainsFunc(notes, func(note string) bool { return strings.Contains(note, "whose sessions delete them") })
		if told != (tt.days != "") || told && !slices.Contains(notes, want) {
			t.Errorf("with %s and %s, Notes = %q; want this one: %v\n%s", tt.shared, tt.own, notes, tt.days != "", want)
		}
	}
}

// Without the number there is no telling what a link would lay open to be
// deleted, so none is made.
func TestPlan_LinksNothingWhereItCannotTellHowLongTranscriptsAreKept(t *testing.T) {
	refuse := func(err error) func(*fakeEntry) { return func(e *fakeEntry) { e.readErr = err } }
	sets := func(value string) func(f *fakeFS, path string) {
		return func(f *fakeFS, path string) { f.file(path, `{"cleanupPeriodDays": `+value+`}`) }
	}
	const (
		ends = ", so Loadline cannot tell how long transcripts are kept. Nothing was changed. Put that right and re-run."
		keep = `{"cleanupPeriodDays": 365}`
	)
	for _, tt := range []struct {
		name string
		put  func(f *fakeFS, path string)
		says string
	}{
		{"broken", func(f *fakeFS, path string) { f.file(path, `{"cleanupPeriodDays": 365`) }, "cannot be read by Loadline (it is not valid JSON)"},
		{"empty", func(f *fakeFS, path string) { f.file(path, "") }, "cannot be read by Loadline (it is not valid JSON)"},
		{"no object", func(f *fakeFS, path string) { f.file(path, "365") }, "cannot be read by Loadline (it must hold a JSON object)"},
		{"unreadable", func(f *fakeFS, path string) {
			f.file(path, keep)
			f.change(path, refuse(errors.New("refused")))
		}, "cannot be read by Loadline (refused)"},
		{"a link that leads nowhere", func(f *fakeFS, path string) { f.link(path, path+".gone") }, "cannot be read by Loadline (it is a link that leads nowhere)"},
		// Nothing says that Claude Code reads these as a number of days.
		{"zero days", sets(`0`), "sets cleanupPeriodDays to 0, which is no number of days"},
		{"less than none", sets(`-1`), "sets cleanupPeriodDays to -1, which is no number of days"},
		{"a fraction", sets(`400.5`), "sets cleanupPeriodDays to 400.5, which is no number of days"},
		// Anything but a number can be something that nobody is to see.
		{"a text", sets(`"365"`), "sets cleanupPeriodDays to something that is no number"},
		{"null", sets(`null`), "sets cleanupPeriodDays to something that is no number"},
		{"an object", sets(`{"token": "s3cret"}`), "sets cleanupPeriodDays to something that is no number"},
	} {
		for _, own := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, the account's own %v", tt.name, own), func(t *testing.T) {
				f, l := fakeHome(t)
				f.share(l)
				delete(f.entries, filepath.Join(l.Folder, "projects"))
				f.file(filepath.Join(l.Main, settingsName), keep)
				f.file(filepath.Join(l.Folder, settingsName), keep)
				path := filepath.Join(l.Main, settingsName)
				if own {
					path = filepath.Join(l.Folder, settingsName)
				}
				tt.put(f, path)

				setup := planFake(t, f, l)

				if want := []Conflict{{Path: path, Problem: tt.says + ends}}; !reflect.DeepEqual(setup.Conflicts, want) {
					t.Errorf("Conflicts = %+v; want %+v", setup.Conflicts, want)
				}
				if setup.Steps != nil || slices.ContainsFunc(setup.Notes, func(note string) bool { return strings.Contains(note, "transcripts") }) {
					t.Errorf("Steps = %q, and Notes = %q; want no step, and nothing of transcripts", lines(setup.Steps), setup.Notes)
				}
			})
		}
	}

	f, l := fakeHome(t)
	refused := errors.New("refused")
	f.change(filepath.Join(l.Main, settingsName), func(e *fakeEntry) { e.inspectErr, e.readErr = refused, fs.ErrNotExist })
	if setup, err := Plan(l, f, testNow); !errors.Is(err, refused) || !reflect.DeepEqual(setup, Setup{}) {
		t.Errorf("settings that cannot be looked at: Plan = %+v, %v; want the error alone", setup, err)
	}
}

// keepsAYear matches settings that keep transcripts for a year, however spaced.
var keepsAYear = regexp.MustCompile(`"cleanupPeriodDays": ?365\b`)

// Every run can end anywhere. Whatever is on the disk then, no link leads to the
// main account's transcripts from an account that would delete them too early.
func TestApply_LinksNoTranscriptsBeforeTheAccountKeepsThemLongEnough(t *testing.T) {
	for name, tt := range map[string]struct {
		make  func(t *testing.T) Layout
		steps int
	}{
		"a new account":              {newHome, 10},
		"an account's folder in use": {usedByHand, 14},
		"an account whose links were made by hand": {func(t *testing.T) Layout {
			t.Helper()
			l := newHome(t)
			setUp(t, l)
			useAccount(t, l)
			filetest.Remove(t, filepath.Join(l.Folder, "projects"))
			return l
		}, 2},
	} {
		for done := range tt.steps + 1 {
			t.Run(fmt.Sprintf("%s, stopped after %d steps", name, done), func(t *testing.T) {
				l := tt.make(t)
				fileAt(t, filepath.Join(l.Main, settingsName), `{"cleanupPeriodDays": 365}`)
				before := filetest.Tree(t, l.Home)
				steps := mustPlanSteps(t, l)
				if len(steps) != tt.steps {
					t.Fatalf("the steps are %q; want %d", lines(steps), tt.steps)
				}

				mustApply(t, steps[:done])

				own := filepath.Join(l.Folder, settingsName)
				isKept := keepsAYear.MatchString(filetest.Tree(t, l.Home)[".claude-b/"+settingsName])
				for _, dir := range []string{"projects", "file-history"} {
					account := filepath.Join(l.Folder, dir)
					was := strings.HasPrefix(before[".claude-b/"+dir], "a link")
					if leadToOne(OSFS{}, account, filepath.Join(l.Main, dir)) && !was && !isKept {
						t.Errorf("%s is linked, and %s does not say 365 days", account, own)
					}
				}
				wantFilesKept(t, l.Home, before)

				mustApply(t, mustPlanSteps(t, l))
				wantFilesKept(t, l.Home, before)
				wantShared(t, l)
				if got := filetest.Tree(t, l.Folder)[settingsName]; !keepsAYear.MatchString(got) {
					t.Errorf("in the end %s is %q; want 365 days in it", own, got)
				}
				if setup := mustPlan(t, l); !reflect.DeepEqual(setup, Setup{}) {
					t.Errorf("planned a third time: %+v; want nothing", setup)
				}
			})
		}
	}
}

func TestApply_SetsTheDaysAndNothingElseOfTheSettings(t *testing.T) {
	const wanted = "365"
	for _, tt := range []struct {
		name, was, want string
		// written tells whether the file changes, so that there is a backup.
		written bool
	}{
		{"no file", noSettings, "{\n  \"cleanupPeriodDays\": 365\n}\n", false},
		{"no value", "{\r\n    \"model\": \"opus\"\r\n}\r\n", "{\r\n    \"model\": \"opus\",\r\n    \"cleanupPeriodDays\": 365\r\n}\r\n", true},
		{"a shorter one", `{"cleanupPeriodDays": 20, "model": "opus"}`, `{"cleanupPeriodDays": 365, "model": "opus"}`, true},
		// The file has changed since Plan looked, and nothing is left to do.
		{"a longer one by now", `{"cleanupPeriodDays": 400}`, `{"cleanupPeriodDays": 400}`, false},
		{"the same by now", `{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 365}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			top := t.TempDir()
			path := filepath.Join(top, settingsName)
			if tt.was != noSettings {
				fileAt(t, path, tt.was)
			}

			applied := mustApply(t, []Step{{Op: KeepDays, Path: path, Content: []byte(wanted)}})

			got := filetest.Tree(t, top)
			if got[settingsName] != filetest.FileOf(tt.want) {
				t.Errorf("the settings are %q; want %q", got[settingsName], filetest.FileOf(tt.want))
			}
			backup := applied.Steps[0].Target
			if (backup != "") != tt.written || tt.written && got[filepath.Base(backup)] != filetest.FileOf(tt.was) {
				t.Errorf("the backup is %q, in\n%v\nwant one of the first file: %v", backup, got, tt.written)
			}
			if want := map[bool]int{true: 3, false: 2}[tt.written]; len(got) != want {
				t.Errorf("the folder holds\n%v\nwant %d entries with itself", got, want)
			}
		})
	}
}

func TestApply_LeavesSettingsThatAreBrokenByNow(t *testing.T) {
	for _, settings := range []string{`{"model": `, `{"cleanupPeriodDays": 0}`, `{"cleanupPeriodDays": "s3cret"}`} {
		top := t.TempDir()
		path := filepath.Join(top, settingsName)
		fileAt(t, path, settings)
		before := filetest.Tree(t, top)

		applied, err := Apply(t.Context(), []Step{{Op: KeepDays, Path: path, Content: []byte("365")}})

		if err == nil || !strings.Contains(err.Error(), path) || strings.Contains(err.Error(), "s3cret") || len(applied.Steps) != 0 {
			t.Errorf("with %s, Apply = %+v, %v; want no step, and an error that names %s", settings, applied, err, path)
		}
		filetest.WantTree(t, top, before)
	}
}

// The settings can change between the plan and the links. A link to another
// folder has nothing to do with them.
func TestApply_LinksNoTranscriptsThatTheAccountWouldDeleteTooEarly(t *testing.T) {
	const year = `{"cleanupPeriodDays": 365}`
	for _, tt := range []struct {
		name, shared, own string
		linked            bool
		// changed tells whether another plan puts it right.
		changed bool
	}{
		{"as long", year, year, true, false},
		{"longer", year, `{"cleanupPeriodDays": 400}`, true, false},
		{"the usual time and a shorter shared one", `{"cleanupPeriodDays": 7}`, noSettings, true, false},
		{"shorter", year, `{"cleanupPeriodDays": 364}`, false, true},
		{"no value", year, `{}`, false, true},
		{"shorter than the usual time", noSettings, `{"cleanupPeriodDays": 29}`, false, true},
		{"broken", year, `{`, false, false},
		{"broken shared settings", `{`, year, false, false},
		{"no number", year, `{"cleanupPeriodDays": "s3cret"}`, false, false},
	} {
		for _, name := range SharedDirs {
			t.Run(tt.name+", "+name, func(t *testing.T) {
				l := newHome(t)
				folderAt(t, l.Folder)
				folderAt(t, filepath.Join(l.Main, name))
				for path, settings := range map[string]string{filepath.Join(l.Main, settingsName): tt.shared, filepath.Join(l.Folder, settingsName): tt.own} {
					if settings == noSettings {
						filetest.Remove(t, filepath.Join(l.Main, settingsName))
						continue
					}
					fileAt(t, path, settings)
				}
				link := Step{Op: LinkDir, Path: filepath.Join(l.Folder, name), Target: filepath.Join(l.Main, name)}

				applied, err := Apply(t.Context(), []Step{link})

				if tt.linked || name != "projects" && name != "file-history" {
					if err != nil || len(applied.Steps) != 1 {
						t.Errorf("Apply = %+v, %v; want the link", applied, err)
					}
					return
				}
				if err == nil || !strings.HasPrefix(err.Error(), link.Path+" is not linked: ") || errors.Is(err, ErrSettingsChanged) != tt.changed ||
					strings.Contains(err.Error(), "s3cret") || len(applied.Steps) != 0 {
					t.Errorf("Apply = %+v, %v; want no link, and why", applied, err)
				}
			})
		}
	}
}

// Folders can have been linked by hand, and the shared value raised later.
func TestRetentionProblem(t *testing.T) {
	const (
		because = ". The two share their transcripts, so a session of this account that runs without the shared settings " +
			"deletes the main account's as well once they are older than its own settings say. "
		unknown = ", so Loadline cannot tell how long transcripts are kept, and this account shares them with the main one"
	)
	shareAll := func(f *fakeFS, l Layout) { f.share(l) }
	unlink := func(names ...string) func(*fakeFS, Layout) {
		return func(f *fakeFS, l Layout) {
			f.share(l)
			for _, name := range names {
				delete(f.entries, filepath.Join(l.Folder, name))
			}
		}
	}
	for _, tt := range []struct {
		name        string
		share       func(f *fakeFS, l Layout)
		shared, own string
		// want has MAIN and OWN for the two settings files.
		want string
	}{
		{
			"a shorter value", shareAll, `{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 20}`,
			"OWN sets cleanupPeriodDays to 20, and MAIN sets it to 365" + because + "Set it to 365 in OWN.",
		},
		{
			"only file-history is shared", unlink("projects"), `{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 20}`,
			"OWN sets cleanupPeriodDays to 20, and MAIN sets it to 365" + because + "Set it to 365 in OWN.",
		},
		{
			"only projects is shared", unlink("file-history"), `{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 20}`,
			"OWN sets cleanupPeriodDays to 20, and MAIN sets it to 365" + because + "Set it to 365 in OWN.",
		},
		{"neither is shared", unlink("projects", "file-history"), `{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 20}`, ""},
		{
			"no value", shareAll, `{"cleanupPeriodDays": 365}`, `{}`,
			"OWN has no cleanupPeriodDays, which means 30 days, and MAIN sets it to 365" + because + "Set it to 365 in OWN.",
		},
		{
			"no file", shareAll, `{"cleanupPeriodDays": 365}`, noSettings,
			"OWN has no cleanupPeriodDays, which means 30 days, and MAIN sets it to 365" + because + "Set it to 365 in OWN.",
		},
		{
			"no shared value", shareAll, `{}`, `{"cleanupPeriodDays": 7}`,
			"OWN sets cleanupPeriodDays to 7, and MAIN has none, which means 30 days" + because + "Set it to 30 in OWN.",
		},
		{"none anywhere", shareAll, noSettings, noSettings, ""},
		{"no value, and a shared one of 30 days", shareAll, `{"cleanupPeriodDays": 30}`, `{}`, ""},
		{"no value, and a shorter shared one", shareAll, `{"cleanupPeriodDays": 7}`, `{}`, ""},
		{"a longer value", shareAll, `{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": 400}`, ""},
		{"broken shared settings", shareAll, `{`, `{}`, "MAIN cannot be read by Loadline (it is not valid JSON)" + unknown + "."},
		{"broken settings", shareAll, `{}`, `{`, "OWN cannot be read by Loadline (it is not valid JSON)" + unknown + "."},
		{
			"a value that is none", shareAll, `{"cleanupPeriodDays": 365}`, `{"cleanupPeriodDays": {"token": "s3cret"}}`,
			"OWN sets cleanupPeriodDays to something that is no number" + unknown + ".",
		},
		{
			"a shared value that is none", shareAll, `{"cleanupPeriodDays": 0}`, `{}`,
			"MAIN sets cleanupPeriodDays to 0, which is no number of days" + unknown + ".",
		},
		{"broken settings that nothing hangs on", unlink("projects", "file-history"), `{`, `{`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, l := fakeHome(t)
			tt.share(f, l)
			main, own := filepath.Join(l.Main, settingsName), filepath.Join(l.Folder, settingsName)
			putSettings(f, main, tt.shared)
			putSettings(f, own, tt.own)

			want := strings.NewReplacer("MAIN", main, "OWN", own).Replace(tt.want)
			if got := RetentionProblem(l.Home, l.Folder, f); got != want {
				t.Errorf("RetentionProblem =\n%s\nwant\n%s", got, want)
			}
		})
	}

	f, l := fakeHome(t)
	putSettings(f, filepath.Join(l.Main, settingsName), "{")
	if got := RetentionProblem(l.Home, l.Main, f); got != "" {
		t.Errorf("RetentionProblem of the main account itself = %q; want none", got)
	}
}
