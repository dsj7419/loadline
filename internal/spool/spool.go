// Package spool keeps the events that the server did not take until it takes
// them.
package spool

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/filehold"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/protocol"
)

const (
	badDirName = "bad"
	// maxSpoolFile is the largest file a drain reads. An envelope is its
	// payload, capped at protocol.MaxPayloadBytes, and a few hundred bytes.
	maxSpoolFile = protocol.MaxPayloadBytes + 4<<10

	// A put writes its event to a temporary file named tempPrefix, digits
	// and tempSuffix before it publishes it under its final name.
	tempPrefix = ".put-"
	tempSuffix = ".tmp"

	// putBudget bounds how long a put waits for its folder. A hook has little
	// time (hookSendTimeout in relay), and another run makes the folder anew in
	// far less.
	putBudget = 250 * time.Millisecond
)

var (
	// ErrUndeliverable is what a Drain function wraps to say that it can
	// never take an event, as opposed to not taking it yet.
	ErrUndeliverable = errors.New("the event can never be delivered")

	// errUndecodable marks a spooled file that holds no valid envelope.
	errUndecodable = errors.New("not a valid envelope")

	// testHookBeforePublish, when a test sets it, runs between a put's write
	// and its rename.
	testHookBeforePublish func()
)

// Queue keeps the hook events the server did not take, one file per event,
// until a drain delivers them. Every hook is its own process, so several may
// put to one spool at once, and a drain may run meanwhile: a file appears
// whole under its final name or not at all.
type Queue struct {
	Dir string
	// MaxFiles caps the events kept; a put beyond it deletes the oldest.
	// Zero means 5000.
	MaxFiles int
}

// spooled is a spool file, with the time in its name (datadir.ParseEventName).
type spooled struct {
	name string
	at   int64
}

// Put stores env, then deletes the oldest events while the spool holds more
// than MaxFiles. An error means env was not stored; trimming is best effort,
// since another process may be deleting or reading the same files. Another run can
// remove the spool or the folder above meanwhile, to make it anew, and then Put
// tries again.
func (s Queue) Put(env protocol.Envelope) error {
	if err := env.Validate(); err != nil {
		return fmt.Errorf("spool event: %w", err)
	}
	data, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("spool event: encode: %w", err)
	}
	name, err := datadir.NewEventName(env.At)
	if err != nil {
		return fmt.Errorf("spool event: name: %w", err)
	}
	remade := func(err error) bool { return errors.Is(err, fs.ErrNotExist) || filehold.Transient(err) }
	err = filehold.WaitOut(time.Now().Add(putBudget), remade, func() error {
		if err := datadir.CheckLink(s.Dir); err != nil {
			return err
		}
		if err := fsperm.MkdirAll(s.Dir); err != nil {
			return err
		}
		return writeFile(s.Dir, name, data)
	})
	if err != nil {
		return fmt.Errorf("spool event: %w", err)
	}
	s.trim()
	return nil
}

// writeFile writes data to a new user-only file in dir and renames it to name.
func writeFile(dir, name string, data []byte) error {
	file, err := os.CreateTemp(dir, tempPrefix+"*"+tempSuffix)
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return fmt.Errorf("write temporary file: %w", err)
	}
	if testHookBeforePublish != nil {
		testHookBeforePublish()
	}
	if err := os.Rename(file.Name(), filepath.Join(dir, name)); err != nil {
		_ = os.Remove(file.Name())
		return fmt.Errorf("publish spool file: %w", err)
	}
	return nil
}

// trim deletes the oldest events beyond the cap, and the temporary files
// that puts left behind. A file it cannot delete was taken by a drain or
// another trim, or is open in another process, which Windows refuses to
// delete; the next put tries again.
func (s Queue) trim() {
	files, orphans, err := s.scan()
	if err != nil {
		return
	}
	s.remove(orphans)
	for _, f := range files[:max(len(files)-s.limit(), 0)] {
		_ = os.Remove(filepath.Join(s.Dir, f.name))
	}
}

// limit is how many events s keeps.
func (s Queue) limit() int {
	if s.MaxFiles <= 0 {
		return 5000
	}
	return s.MaxFiles
}

// Drain hands the spooled events to fn, oldest first, and deletes each one
// fn takes. It stops at the first error from fn and leaves that event and
// the ones after it for the next drain, unless the error wraps
// ErrUndeliverable. Such an event, like a file that holds no valid envelope,
// is moved to the bad directory, out of the way, and the drain goes on.
// Drain also deletes the temporary files that puts left behind. It returns
// how many events fn took.
func (s Queue) Drain(fn func(protocol.Envelope) error) (int, error) {
	files, orphans, err := s.scan()
	if err != nil {
		return 0, err
	}
	s.remove(orphans)
	drained := 0
	var quarantineErrs []error
	for _, f := range files {
		path := filepath.Join(s.Dir, f.name)
		env, err := readEnvelope(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// Another drain or a trim took it.
			continue
		case errors.Is(err, errUndecodable):
			if err := s.quarantine(f.name); err != nil {
				quarantineErrs = append(quarantineErrs, err)
			}
			continue
		case err != nil:
			return drained, errors.Join(append(quarantineErrs, err)...)
		}

		if err := fn(env); err != nil {
			if errors.Is(err, ErrUndeliverable) {
				if err := s.quarantine(f.name); err != nil {
					quarantineErrs = append(quarantineErrs, err)
				}
				continue
			}
			return drained, errors.Join(append(quarantineErrs, fmt.Errorf("deliver spooled event %s: %w", f.name, err))...)
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			// Delivered but still spooled: the next drain sends it again,
			// under the same event ID, which the server recognizes.
			return drained, errors.Join(append(quarantineErrs, fmt.Errorf("remove delivered event: %w", err))...)
		}
		drained++
	}
	return drained, errors.Join(quarantineErrs...)
}

// scan returns the spool's event files, oldest first, and the names of the
// temporary files that puts left behind: a hook killed between writing its
// event and publishing it leaves one, as Claude Code does to the hooks still
// running when a `claude -p` session ends. Other files, such as a put's
// temporary file while the put runs and the bad directory, are neither.
func (s Queue) scan() (files []spooled, orphans []string, err error) {
	if err := datadir.CheckLink(s.Dir); err != nil {
		return nil, nil, err
	}
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("list spool: %w", err)
	}
	files = make([]spooled, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		if datadir.LeftBehind(entry) {
			orphans = append(orphans, entry.Name())
			continue
		}
		if at, ok := datadir.ParseEventName(entry.Name()); ok {
			files = append(files, spooled{name: entry.Name(), at: at})
		}
	}
	slices.SortFunc(files, func(a, b spooled) int { return cmp.Compare(a.at, b.at) })
	return files, orphans, nil
}

// remove deletes the named files, as far as it can: one that another process
// holds open, or that a drain or a trim took first, is left to the next try.
func (s Queue) remove(names []string) {
	for _, name := range names {
		_ = os.Remove(filepath.Join(s.Dir, name))
	}
}

// readEnvelope reads the envelope stored at path. A file that is too large,
// is not JSON or fails the envelope's checks is errUndecodable.
func readEnvelope(path string) (protocol.Envelope, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return protocol.Envelope{}, fmt.Errorf("open spooled event: %w", err)
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, maxSpoolFile+1))
	if err != nil {
		return protocol.Envelope{}, fmt.Errorf("read spooled event: %w", err)
	}
	if len(data) > maxSpoolFile {
		return protocol.Envelope{}, fmt.Errorf("spooled event is over %d bytes: %w", maxSpoolFile, errUndecodable)
	}
	var env protocol.Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return protocol.Envelope{}, fmt.Errorf("decode spooled event: %w: %w", errUndecodable, err)
	}
	if err := env.Validate(); err != nil {
		return protocol.Envelope{}, fmt.Errorf("check spooled event: %w: %w", errUndecodable, err)
	}
	return env, nil
}

// quarantine moves a spool file into the bad directory.
func (s Queue) quarantine(name string) error {
	bad := filepath.Join(s.Dir, badDirName)
	if err := fsperm.MkdirAll(bad); err != nil {
		return fmt.Errorf("create %s directory: %w", badDirName, err)
	}
	err := os.Rename(filepath.Join(s.Dir, name), filepath.Join(bad, name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("move undecodable spool file %s aside: %w", name, err)
	}
	return nil
}
