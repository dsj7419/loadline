package tracker

import (
	"path/filepath"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/pathkey"
	"github.com/dsj7419/loadline/internal/projectmap"
)

// assignment is what the project map says of a session's project folder.
type assignment struct {
	// folder is the key of the project folder the map was asked about.
	folder string
	// match is the entry that folder belongs to, if found.
	match projectmap.Match
	found bool
	// awaiting is set until the folder's physical path is known, or cannot be
	// found out. Until then match rests on the reported path alone.
	awaiting bool
}

// assign asks the project map about e's project folder, unless it is the one
// asked about last: a view is built several times a second, and should not
// match every session's folder against every pattern. Whatever gives e a
// session that may have another folder calls it, and clears e.assigned first
// when the session has begun a process: its drive can be back by then, or its
// drive letter another folder's.
//
// The answer comes at once, from the path Claude Code reported, and again once
// the folder's physical path is known (see locate). The map says which
// spellings are one path and what to make of a folder that has two paths, so
// that whatever else asks it about the folder gets the same account.
func (t *Tracker) assign(e *sessionEntry) {
	reported := e.session.ProjectDir
	folder := pathkey.Key(reported)
	if folder == e.assigned.folder {
		return
	}
	match, found := t.cfg.Projects.Resolve(reported)
	e.assigned = assignment{folder: folder, match: match, found: found, awaiting: t.lookUp(reported)}
}

// beginsProcess reports whether e, which made after of the session before, is
// the first sign of a process that has begun the session or resumed it. Its
// start hook says so, and without that hook, a poll that finds a session which
// had finished running in another process than it was last known in. In the same
// process it was only lost for a while, and has been where it was all along.
func beginsProcess(e domain.Event, before, after domain.Session) bool {
	h, ok := e.(domain.Hook)
	return ok && h.StartsProcess() || !isLive(before) && isLive(after) && after.PID != before.PID
}

// lookUp has the physical path of the folder reported looked up, and says
// whether there will be an answer. A look-up can take many seconds, or never
// end, as on a drive whose server is gone. So each has a goroutine of its own,
// and the sessions that report the folder meanwhile wait for the same one.
//
// Such a session can get an answer from before it began: a failure, though its
// drive has come back, or the folder its drive letter led to before. That takes
// a drive that changes during the look-up, and one that hangs for good must not
// gather a look-up for each session that starts on it.
func (t *Tracker) lookUp(reported string) bool {
	// A path that is not absolute would be looked up below this process's
	// own working folder.
	if t.cfg.PhysicalPath == nil || !filepath.IsAbs(reported) {
		return false
	}
	folder := pathkey.Key(reported)
	if !t.lookups[folder] {
		t.lookups[folder] = true
		go t.locate(reported)
	}
	return true
}

// locate finds out the physical path of the folder reported and asks the
// project map again for each session that still waits for it: a session may
// have another folder by now, or be gone. It must be called without the
// tracker's lock, which it takes only once it has the answer. Nothing waits for
// it to return, a stop included, since nothing can end a call to the system.
func (t *Tracker) locate(reported string) {
	physical, err := t.cfg.PhysicalPath(reported)
	if err != nil {
		physical = "" // which belongs to no account, so that the reported path decides
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	folder := pathkey.Key(reported)
	delete(t.lookups, folder)
	reassigned := false
	for _, e := range t.sessions {
		if e.assigned.folder != folder || !e.assigned.awaiting {
			continue
		}
		match, found := t.cfg.Projects.ResolveFirst(physical, e.session.ProjectDir)
		reassigned = reassigned || match != e.assigned.match
		e.assigned = assignment{folder: folder, match: match, found: found}
	}
	if reassigned {
		t.changed()
	}
}

// showAssignment fills in what view, which shows the session e, says of the
// account e's folder belongs to.
func (t *Tracker) showAssignment(view *SessionView, e *sessionEntry) {
	assigned := e.assigned
	view.Mismatch = domain.Mismatched(e.session.Dir, assigned.match.Account, assigned.found)
	if assigned.found {
		view.AssignedAccount, view.AssignedBy = t.accountLabel(assigned.match.Account), assigned.match.Path
	}
}
