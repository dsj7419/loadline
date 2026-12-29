package install

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/jsonedit"
)

var (
	// ErrInvalidSettings means a settings file is not valid JSON, or holds a
	// value of the wrong type where Loadline has to add its entries. The file
	// is left as it is. It is a jsonedit.ErrInvalid.
	ErrInvalidSettings error = &settingsError{text: "unusable settings file", kind: jsonedit.ErrInvalid}

	// ErrChangedSincePlan means the settings file no longer holds the bytes a
	// plan was made from, so applying the plan would lose someone's edit. It
	// is a fileedit.ErrChangedSincePlan.
	ErrChangedSincePlan error = &settingsError{
		text: "the settings file changed after it was read",
		kind: fileedit.ErrChangedSincePlan,
	}
)

// settingsError says of a settings file what kind, an error of package
// jsonedit or fileedit, says of any file.
type settingsError struct {
	text string
	kind error
}

func (e *settingsError) Error() string { return e.text }

func (e *settingsError) Unwrap() error { return e.kind }

// parseSettings returns settings as a document to edit, or ErrInvalidSettings
// with the reason it cannot be edited.
func parseSettings(settings []byte) (*jsonedit.Document, error) {
	doc, err := jsonedit.Parse(settings)
	if err == nil {
		return doc, nil
	}
	if _, duplicate := errors.AsType[*jsonedit.DuplicateKeyError](err); duplicate {
		return nil, fmt.Errorf("%w: %w, and Claude Code reads only the last", ErrInvalidSettings, err)
	}
	return nil, fmt.Errorf("%w: %w", ErrInvalidSettings, err)
}

// Apply writes out to the settings file at path as fileedit.Apply does, and
// returns the path of the backup it made. If the file no longer holds
// original, it returns ErrChangedSincePlan and writes nothing to the file. It
// then returns the path of a backup that stays as well, and the error names
// each file that does.
func Apply(ctx context.Context, path string, original, out []byte, now time.Time) (string, error) {
	backup, err := fileedit.Apply(ctx, path, original, out, now)
	if !errors.Is(err, fileedit.ErrChangedSincePlan) {
		return backup, err
	}
	changed := fmt.Errorf("%s: %w", path, ErrChangedSincePlan)
	if leftover, ok := errors.AsType[*fileedit.LeftoverError](err); ok {
		return backup, &fileedit.LeftoverError{Err: changed, Left: leftover.Left}
	}
	return backup, changed
}
