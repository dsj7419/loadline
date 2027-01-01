package accountsetup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/jsonedit"
	"github.com/dsj7419/loadline/internal/rootcause"
)

const (
	// daysKey is the setting that says after how many days Claude Code deletes
	// transcripts and what it keeps for undoing edits.
	daysKey = "cleanupPeriodDays"
	// usualDays is how many those are where no settings file says.
	usualDays = "30"
)

// ErrSettingsChanged is Apply's answer where the account would keep transcripts
// for a shorter time than the main one, though it would not have when the steps
// were planned. To plan and apply again puts that right.
var ErrSettingsChanged = errors.New("the settings have changed since Loadline looked")

// transcriptDirs are the SharedDirs that Claude Code deletes from by daysKey.
var transcriptDirs = []string{"projects", "file-history"}

// The account's sessions run with the shared settings when the launchers or
// loadline start give them to claude, but not when somebody runs claude there in
// another way. Then only the account's own settings.json counts, and a session
// deletes by that whatever it reaches through the links to projects and
// file-history. So the account's own file has to say as many days as the shared
// one before there is such a link.

// retention is what one settings file says of cleanupPeriodDays.
type retention struct {
	// raw is the number as the file has it, or "" for none.
	raw string
	// days is that number, or what counts without one. It is 0 where the file does
	// not tell.
	days float64
}

func (r retention) String() string {
	if r.raw == "" {
		return "has no " + daysKey + ", which means " + usualDays + " days"
	}
	return "sets " + daysKey + " to " + r.raw
}

// wanted is the number that a file has to hold to keep transcripts as long as r
// does.
func (r retention) wanted() string {
	if r.raw == "" {
		return usualDays
	}
	return r.raw
}

// retentionOf returns what value, that of daysKey, says. problem tells what is
// wrong with one that is no number of days: Claude Code's documentation does
// not say how long it keeps transcripts then. Only a number is ever shown, as
// anything else can be there by mistake.
func retentionOf(value gjson.Result) (r retention, problem string) {
	switch {
	case !value.Exists():
		return retention{days: daysOf(usualDays)}, ""
	case value.Type != gjson.Number:
		return retention{}, "sets " + daysKey + " to something that is no number"
	}
	r = retention{raw: value.Raw, days: daysOf(value.Raw)}
	if r.days == 0 {
		return retention{}, r.String() + ", which is no number of days"
	}
	return r, ""
}

// daysOf returns the number of days that text, a JSON number, is, or 0 when it
// is not a whole number of at least one.
func daysOf(text string) float64 {
	days, err := strconv.ParseFloat(text, 64)
	if err != nil || days < 1 || days != math.Floor(days) {
		return 0
	}
	return days
}

// readRetention reads the settings file at path. problem says why the file does
// not tell, and is "" when it does. No file at all says as much as one without
// the key.
func readRetention(fsys FS, path string) (r retention, problem string, err error) {
	content, err := fsys.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		_, found, err := look(fsys, path)
		if found {
			return retention{}, unreadable("it is a link that leads nowhere"), nil
		}
		r, _ := retentionOf(gjson.Result{})
		return r, "", err
	}
	if err != nil {
		return retention{}, unreadable(rootcause.Of(err).Error()), nil
	}
	doc, err := jsonedit.Parse(content)
	if err != nil {
		return retention{}, unreadable(err.Error()), nil
	}
	r, problem = retentionOf(doc.Get(daysKey))
	return r, problem, nil
}

func unreadable(why string) string { return "cannot be read by Loadline (" + why + ")" }

// isShorter reports whether an account whose own settings say r can delete the
// transcripts of a main account whose settings say shared too early.
func (r retention) isShorter(shared retention) bool { return r.days < shared.days }

// retention plans that the account's own settings keep transcripts as long as
// the shared ones do. Where one of the two files does not tell, that is a
// conflict, so nothing is linked.
func (p *planner) retention() error {
	main, own := filepath.Join(p.Main, settingsFile), filepath.Join(p.Folder, settingsFile)
	says := map[string]retention{}
	for _, path := range []string{main, own} {
		r, problem, err := readRetention(p.fsys, path)
		if err != nil {
			return err
		}
		if problem != "" {
			p.conflict(path, "%s, so Loadline cannot tell how long transcripts are kept. Nothing was changed. Put that right and re-run.", problem)
			continue
		}
		says[path] = r
	}
	if len(says) < 2 {
		return nil
	}
	shared, account := says[main], says[own]
	// A value that the shared settings do have is also written where it is the
	// usual one or a shorter one: it is what the user chose for these
	// transcripts.
	if account.isShorter(shared) || account.raw == "" && shared.raw != "" {
		p.step(Step{Op: KeepDays, Path: own, Content: []byte(shared.wanted()), Was: account.raw})
		p.note("Claude Code deletes transcripts that are older than %s, and through the links it reaches the main account's too. "+
			"A session of this account that runs without the shared settings goes by the account's own %s, so that gets the same number.", daysKey, settingsFile)
	} else if shared.isShorter(account) {
		p.note("This account shares its transcripts with the main one, whose sessions delete them after %s days, though %s says %s. "+
			"To keep them that long, set %s to %s in %s.", shared.wanted(), own, account.raw, daysKey, account.raw, main)
	}
	return nil
}

// readBoth reads what the settings files main and own say. problem is a sentence
// without its full stop about the first of them that does not tell.
func readBoth(fsys FS, main, own string) (shared, account retention, problem string) {
	read := func(path string) (retention, string) {
		r, problem, err := readRetention(fsys, path)
		if err != nil {
			problem = unreadable(rootcause.Of(err).Error())
		}
		if problem != "" {
			return r, path + " " + problem
		}
		return r, ""
	}
	if shared, problem = read(main); problem == "" {
		account, problem = read(own)
	}
	return shared, account, problem
}

// compare says what the file own holds, and beside it the file main.
func compare(own string, account retention, main string, shared retention) string {
	sharedSays := "sets it to " + shared.raw
	if shared.raw == "" {
		sharedSays = "has none, which means " + usualDays + " days"
	}
	return fmt.Sprintf("%s %s, and %s %s", own, account, main, sharedSays)
}

// checkRetention fails when step would link transcripts of the main account to an
// account that would delete them too early by now. People have time to change
// their settings after the steps were planned.
func checkRetention(step Step) error {
	if !slices.Contains(transcriptDirs, filepath.Base(step.Path)) {
		return nil
	}
	main, own := filepath.Join(filepath.Dir(step.Target), settingsFile), filepath.Join(filepath.Dir(step.Path), settingsFile)
	shared, account, problem := readBoth(OSFS{}, main, own)
	switch {
	case problem != "":
		return fmt.Errorf("%s is not linked: %s, so Loadline cannot tell how long transcripts are kept", step.Path, problem)
	case account.isShorter(shared):
		return fmt.Errorf("%s is not linked: %s: %w", step.Path, compare(own, account, main, shared), ErrSettingsChanged)
	}
	return nil
}

// RetentionProblem says what is wrong when the account in folder shares
// transcripts, or what is kept for undoing edits, with the main account in home
// and can delete them earlier than that one does. It returns "" when nothing is.
func RetentionProblem(home, folder string, fsys FS) string {
	mainFolder := filepath.Join(home, mainDir)
	sharesOne := slices.ContainsFunc(transcriptDirs, func(name string) bool {
		return leadToOne(fsys, filepath.Join(folder, name), filepath.Join(mainFolder, name))
	})
	if !sharesOne || leadToOne(fsys, folder, mainFolder) {
		return ""
	}

	main, own := filepath.Join(mainFolder, settingsFile), filepath.Join(folder, settingsFile)
	shared, account, problem := readBoth(fsys, main, own)
	switch {
	case problem != "":
		return problem + ", so Loadline cannot tell how long transcripts are kept, and this account shares them with the main one."
	case !account.isShorter(shared):
		return ""
	}
	return fmt.Sprintf("%s. The two share their transcripts, so a session of this account that runs without the shared settings "+
		"deletes the main account's as well once they are older than its own settings say. Set it to %s in %s.",
		compare(own, account, main, shared), shared.wanted(), own)
}

// keepDays writes the number of days in step.Content into the settings file
// step.Path. Whatever else the file holds stays, and a file that is there is
// kept beside it as it was, under the name that keepDays returns as the step's
// Target. A file that says as many days by now, or more, stays as it is.
func keepDays(ctx context.Context, step Step) (Step, error) {
	original, err := fileedit.ReadWhenFree(ctx, step.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return step, writeNew(Step{Path: step.Path, Content: fmt.Appendf(nil, "{\n  %q: %s\n}\n", daysKey, step.Content), Mode: fileMode})
	}
	if err != nil {
		return step, err
	}
	doc, err := jsonedit.Parse(original)
	if err != nil {
		return step, fmt.Errorf("%s %s", step.Path, unreadable(err.Error()))
	}
	now, problem := retentionOf(doc.Get(daysKey))
	if problem != "" {
		return step, fmt.Errorf("%s %s", step.Path, problem)
	}
	if now.raw != "" && now.days >= daysOf(string(step.Content)) {
		return step, nil
	}
	if now.raw == "" {
		err = doc.AppendMember("", daysKey, step.Content)
	} else {
		err = doc.Set(daysKey, step.Content)
	}
	if err != nil {
		return step, fmt.Errorf("edit %s: %w", step.Path, err)
	}
	step.Target, err = fileedit.Apply(ctx, step.Path, original, doc.Bytes(), time.Now())
	return step, err
}
