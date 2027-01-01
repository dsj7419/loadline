package daemon

import (
	"cmp"
	"sync"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/timer"
)

// folderLookTimeout bounds a look at a folder. One that Claude Code runs in
// answers at once; one on a drive that is away can take many seconds. A hook
// waits 300 ms for the server.
const folderLookTimeout = 250 * time.Millisecond

// accountKeys gives each account one key, whichever path its folder is reached
// by: the first path that led there. A path that is a key stays one while the
// server runs, so that no account becomes another meanwhile. Any other is looked
// at each time, as a link can come to lead to another account.
type accountKeys struct {
	look  lookForFolder
	after timer.AfterFunc

	// mu is not held during a look, so that no event waits for the folder of
	// another.
	mu sync.Mutex
	// keys holds the newest key of each path, itself for one that is a key.
	keys  map[domain.ConfigDir]domain.ConfigDir
	first map[fspath.FileID]domain.ConfigDir
	// looks holds the look that is under way at a path. There is one at most,
	// or each event would add one while a drive is away.
	looks map[domain.ConfigDir]*folderLook
}

// folderLook is a look at a folder, for all events that need it meanwhile.
type folderLook struct {
	// done is closed when the look has ended, or hangs.
	done  chan struct{}
	id    fspath.FileID
	known bool
	// hangs is whether the look has taken too long and has not ended.
	hangs bool
}

// lookForFolder is config.AccountFolder.
type lookForFolder func(domain.ConfigDir) (id fspath.FileID, known bool)

// newAccountKeys makes each of listed, the paths that the config has, a key that
// comes before any other path to its folder.
func newAccountKeys(listed []domain.ConfigDir, look lookForFolder, after timer.AfterFunc) *accountKeys {
	k := &accountKeys{
		look:  look,
		after: after,
		keys:  make(map[domain.ConfigDir]domain.ConfigDir),
		first: make(map[fspath.FileID]domain.ConfigDir),
		looks: make(map[domain.ConfigDir]*folderLook),
	}
	for _, dir := range listed {
		k.of(dir)
		k.keys[dir] = dir
	}
	return k
}

// of returns dir's key. When its folder isn't known, that is the key it had, or
// dir itself until the next look.
func (k *accountKeys) of(dir domain.ConfigDir) domain.ConfigDir {
	k.mu.Lock()
	defer k.mu.Unlock()
	had := k.keys[dir]
	if had == dir {
		return dir
	}
	key := cmp.Or(had, dir)
	l := k.folder(dir)
	if l.known {
		key = k.firstTo(l.id, dir)
	}
	// Another event has found a key meanwhile. Should its look be the older one,
	// the next event puts that right.
	if found := k.keys[dir]; found != had {
		return found
	}
	if l.known {
		k.keys[dir] = key
	}
	return key
}

// firstTo returns the first path to the folder id, which dir leads to. One that
// leads elsewhere or nowhere by now gives way to dir, because a system can give
// a deleted folder's identity to a new one. So a listed path that is not found
// for a moment loses its place until the next start.
func (k *accountKeys) firstTo(id fspath.FileID, dir domain.ConfigDir) domain.ConfigDir {
	for first := k.first[id]; first != dir; first = k.first[id] {
		if l := k.folder(first); l.hangs || l.known && l.id == id {
			return first
		}
		// Another event can have put a path in its place during the look.
		if k.first[id] == first {
			k.first[id] = dir
		}
	}
	return dir
}

// folder returns the look at dir that is under way, or a new one, once it has
// ended or hangs. A folder that no path led to before is dir's from then on,
// however long the look took. folder is called with mu held, and lets go of it
// to wait.
func (k *accountKeys) folder(dir domain.ConfigDir) *folderLook {
	l, underWay := k.looks[dir]
	if !underWay {
		l = &folderLook{done: make(chan struct{})}
		k.looks[dir] = l
		stop := k.after.Start(folderLookTimeout, func() {
			k.mu.Lock()
			defer k.mu.Unlock()
			if k.looks[dir] == l {
				l.hangs = true
				close(l.done)
			}
		})
		go func() {
			id, known := k.look(dir)
			k.mu.Lock()
			defer k.mu.Unlock()
			stop()
			delete(k.looks, dir)
			if _, seen := k.first[id]; known && !seen {
				k.first[id] = dir
			}
			l.id, l.known = id, known
			if !l.hangs {
				close(l.done)
			}
			l.hangs = false
		}()
	}
	k.mu.Unlock()
	<-l.done
	k.mu.Lock()
	return l
}
