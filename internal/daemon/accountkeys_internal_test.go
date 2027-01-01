package daemon

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fspath"
)

// drives are made-up ones. A test changes them with no look under way.
type drives struct {
	// folders tells which folder each path leads to, by a number, and 0 for a
	// path that leads nowhere.
	folders map[domain.ConfigDir]uint64
	// takes is how long a look at a path takes.
	takes map[domain.ConfigDir]time.Duration
}

func newDrives() drives {
	return drives{folders: make(map[domain.ConfigDir]uint64), takes: make(map[domain.ConfigDir]time.Duration)}
}

func (d drives) look(dir domain.ConfigDir) (id fspath.FileID, known bool) {
	folder := d.folders[dir]
	time.Sleep(d.takes[dir])
	return fspath.FullFileID(folder, [16]byte{}), folder != 0
}

// noLimit has a look take its time, however busy the machine is.
func noLimit(time.Duration, func()) func() bool { return func() bool { return true } }

// lead has a path lead to a folder, and then wants a key for it.
type lead struct {
	path   domain.ConfigDir
	folder uint64
	want   domain.ConfigDir
}

func (d drives) assertKeys(t *testing.T, keys *accountKeys, leads ...lead) {
	t.Helper()
	for i, l := range leads {
		d.folders[l.path] = l.folder
		if got := keys.of(l.path); got != l.want {
			t.Errorf("step %d: the key of %s is %s, want %s", i, l.path, got, l.want)
		}
	}
}

func TestAccountKeys(t *testing.T) {
	for name, tt := range map[string]struct {
		listed, then []lead
	}{
		"a listed path comes first": {
			listed: []lead{{"work", 1, "work"}},
			then:   []lead{{"link", 1, "work"}},
		},
		"each of two listed paths to a folder is a key, and the first one that of any other path": {
			listed: []lead{{"work", 1, "work"}, {"twin", 1, "twin"}},
			then:   []lead{{"link", 1, "work"}},
		},
		"the first of two paths that are not listed": {
			then: []lead{{"link", 1, "link"}, {"folder", 1, "link"}, {"link", 1, "link"}},
		},
		"a link that changes": {
			listed: []lead{{"work", 1, "work"}, {"other", 2, "other"}},
			then:   []lead{{"link", 1, "work"}, {"link", 2, "other"}, {"link", 0, "other"}, {"link", 1, "work"}},
		},
		"a link that becomes a folder is an account from then on": {
			listed: []lead{{"work", 1, "work"}},
			then:   []lead{{"link", 1, "work"}, {"link", 3, "link"}, {"link", 1, "link"}},
		},
		"a path that leads nowhere is an account until it leads to one": {
			listed: []lead{{"work", 1, "work"}},
			then:   []lead{{"gone", 0, "gone"}, {"gone too", 0, "gone too"}, {"gone", 1, "work"}},
		},
		"a folder that gets the identity of a deleted one": {
			then: []lead{{"old", 1, "old"}, {"old", 0, "old"}, {"new", 1, "new"}, {"link", 1, "new"}},
		},
		"a folder whose first path leads to another by now": {
			then: []lead{{"old", 1, "old"}, {"old", 2, "old"}, {"new", 1, "new"}, {"link", 1, "new"}, {"other", 2, "old"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDrives()
			var listed []domain.ConfigDir
			for _, l := range tt.listed {
				d.folders[l.path] = l.folder
				listed = append(listed, l.path)
			}
			keys := newAccountKeys(listed, d.look, noLimit)
			d.assertKeys(t, keys, slices.Concat(tt.listed, tt.then)...)
		})
	}
}

func TestAccountKeys_ASlowLookDecidesNothingForLater(t *testing.T) {
	for name, tt := range map[string]struct {
		slow                  domain.ConfigDir
		before, during, after []lead
	}{
		"at a path that has a key": {
			slow:   "link",
			before: []lead{{"link", 1, "work"}},
			during: []lead{{"link", 1, "work"}},
			after:  []lead{{"link", 2, "other"}},
		},
		"at a path that is new": {
			slow:   "link",
			during: []lead{{"link", 1, "link"}},
			after:  []lead{{"link", 1, "work"}},
		},
		"at the key's own path": {
			slow:   "work",
			before: []lead{{"link", 1, "work"}},
			during: []lead{{"link", 1, "work"}, {"new", 1, "work"}, {"link", 1, "work"}},
			after:  []lead{{"link", 1, "work"}, {"new", 1, "work"}, {"newer", 1, "work"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newDrives()
				d.folders["work"], d.folders["other"] = 1, 2
				keys := newAccountKeys([]domain.ConfigDir{"work", "other"}, d.look, nil)
				d.assertKeys(t, keys, tt.before...)

				d.takes[tt.slow] = folderLookTimeout + time.Millisecond
				for _, l := range tt.during {
					d.assertKeys(t, keys, l)
					time.Sleep(time.Second)
					synctest.Wait()
				}
				d.takes[tt.slow] = 0
				d.assertKeys(t, keys, tt.after...)
			})
		})
	}
}

// The disk is at its busiest when the server starts, with the computer.
func TestAccountKeys_AFolderThatIsSlowAtTheStartKeepsItsPlace(t *testing.T) {
	for name, listed := range map[string][]domain.ConfigDir{"a listed one": {"main"}, "one that nobody lists": nil} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newDrives()
				d.folders["main"] = 1
				d.takes["main"] = folderLookTimeout + time.Millisecond
				keys := newAccountKeys(listed, d.look, nil)
				keys.of("main")
				time.Sleep(time.Second)
				synctest.Wait()

				d.takes["main"] = 0
				d.assertKeys(t, keys, lead{"link", 1, "main"}, lead{"main", 1, "main"})
			})
		})
	}
}

func TestAccountKeys_WaitForAHangingLookOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDrives()
		d.folders = map[domain.ConfigDir]uint64{"work": 1, "link": 1, "away": 2, "first": 3, "second": 3, "third": 3, "new": 4}
		d.takes["away"] = time.Minute
		begun := time.Now()
		keys := newAccountKeys([]domain.ConfigDir{"away", "work"}, d.look, nil)
		if waited := time.Since(begun); waited != folderLookTimeout {
			t.Errorf("the start waited %v, want %v", waited, folderLookTimeout)
		}
		keys.of("link")
		keys.of("first")
		synctest.Wait()

		var mu sync.Mutex
		looks := make(map[domain.ConfigDir]int)
		keys.look = func(dir domain.ConfigDir) (fspath.FileID, bool) {
			mu.Lock()
			looks[dir]++
			mu.Unlock()
			return d.look(dir)
		}
		for _, path := range []domain.ConfigDir{"work", "link", "first", "new"} {
			d.takes[path] = time.Minute
		}
		for _, tt := range []struct {
			name  string
			wants map[domain.ConfigDir]domain.ConfigDir
			waits time.Duration
			hangs domain.ConfigDir
		}{
			{"an account's own path", map[domain.ConfigDir]domain.ConfigDir{"work": "work"}, 0, ""},
			{"a listed one that was away from the start", map[domain.ConfigDir]domain.ConfigDir{"away": "away"}, 0, ""},
			{"another path", map[domain.ConfigDir]domain.ConfigDir{"link": "work"}, folderLookTimeout, "link"},
			{"a path that is new", map[domain.ConfigDir]domain.ConfigDir{"new": "new"}, folderLookTimeout, "new"},
			{"others to a folder whose first one is away", map[domain.ConfigDir]domain.ConfigDir{"second": "first", "third": "first"}, folderLookTimeout, "first"},
		} {
			// The first events come within the wait of one another, and the
			// others after it.
			for _, waits := range []time.Duration{tt.waits, 0} {
				begun := time.Now()
				var events sync.WaitGroup
				for path, want := range tt.wants {
					for range 10 {
						events.Go(func() {
							if got := keys.of(path); got != want {
								t.Errorf("%s: the key of %s is %s, want %s", tt.name, path, got, want)
							}
						})
					}
				}
				events.Wait()
				if waited := time.Since(begun); waited != waits {
					t.Errorf("%s: the events waited %v, want %v", tt.name, waited, waits)
				}
			}
			mu.Lock()
			if tt.hangs != "" && looks[tt.hangs] != 1 {
				t.Errorf("%s: %d looks at %s are under way, want one", tt.name, looks[tt.hangs], tt.hangs)
			}
			mu.Unlock()
		}
		time.Sleep(time.Minute) // The looks that were given up end.
	})
}

func TestAccountKeys_AnOlderAnswerDoesNotReplaceANewerOne(t *testing.T) {
	for name, newer := range map[string]lead{
		"a folder of its own": {"link", 3, "link"},
		"another account":     {"link", 2, "other"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newDrives()
				d.folders = map[domain.ConfigDir]uint64{"work": 1, "other": 2, "link": 1}
				keys := newAccountKeys([]domain.ConfigDir{"work", "other"}, d.look, nil)
				synctest.Wait()

				d.takes["work"] = folderLookTimeout / 2
				var older sync.WaitGroup
				older.Go(func() {
					if got := keys.of("link"); got != newer.want {
						t.Errorf("the older event is put under %s, want %s", got, newer.want)
					}
				})
				synctest.Wait()
				d.assertKeys(t, keys, newer)
				older.Wait()

				if got := keys.keys["link"]; got != newer.want {
					t.Errorf("the key of link is %s once the older event is through, want %s", got, newer.want)
				}
			})
		})
	}
}

// A hundred looks, as either can come first each time.
func TestAccountKeys_ALookCanEndAsItsLimitStrikes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDrives()
		for i := range 100 {
			path := domain.ConfigDir(fmt.Sprint(i))
			d.folders[path], d.takes[path] = uint64(i+1), folderLookTimeout
		}
		keys := newAccountKeys(nil, d.look, nil)
		for path := range d.folders {
			if got := keys.of(path); got != path {
				t.Errorf("the key of %s is %s, want the path itself", path, got)
			}
		}
	})
}

func TestAccountKeys_NoAccountWaitsForTheFolderOfAnother(t *testing.T) {
	d := newDrives()
	d.folders = map[domain.ConfigDir]uint64{"work": 1, "link": 1}
	hangs, release := make(chan struct{}), make(chan struct{})
	look := func(dir domain.ConfigDir) (fspath.FileID, bool) {
		if dir == "away" {
			close(hangs)
			<-release
		}
		return d.look(dir)
	}
	keys := newAccountKeys([]domain.ConfigDir{"work"}, look, noLimit)
	var events sync.WaitGroup
	events.Go(func() { keys.of("away") })
	<-hangs

	answered := make(chan struct{})
	events.Go(func() {
		defer close(answered)
		d.assertKeys(t, keys, lead{"work", 1, "work"}, lead{"link", 1, "work"})
	})
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Error("an event of one account waits for the look at another's folder")
	}
	close(release)
	events.Wait()
}

// Each event asks on a goroutine of its own.
func TestAccountKeys_TwoPathsAtOnceAreOneAccount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDrives()
		d.folders["old"] = 1
		keys := newAccountKeys(nil, d.look, nil)
		keys.of("old")
		d.folders = map[domain.ConfigDir]uint64{"new": 1, "link": 1}
		d.takes = map[domain.ConfigDir]time.Duration{"old": time.Millisecond, "new": time.Millisecond, "link": time.Millisecond}
		keys.look = d.look

		var events sync.WaitGroup
		for range 10 {
			for path := range d.folders {
				events.Go(func() { keys.of(path) })
			}
		}
		events.Wait()

		if a, b := keys.of("new"), keys.of("link"); a != b {
			t.Errorf("one folder is the accounts %s and %s", a, b)
		}
	})
}
