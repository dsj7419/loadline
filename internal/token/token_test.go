package token_test

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
	"github.com/dsj7419/loadline/internal/token"
)

func ensureToken(t *testing.T, path string) []byte {
	t.Helper()

	tok, err := token.Ensure(path)
	if err != nil {
		t.Fatalf("Ensure(%s): %v", path, err)
	}
	return tok
}

func TestEnsureToken_CreatesRandomHexToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")

	tok := ensureToken(t, path)

	raw, err := hex.DecodeString(string(tok))
	if err != nil {
		t.Fatalf("token %q is not hex: %v", tok, err)
	}
	if len(raw) != 32 {
		t.Errorf("token carries %d random bytes, want 32", len(raw))
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read token file: %v", err)
	}
	if !bytes.Equal(onDisk, tok) {
		t.Errorf("token file holds %q, Ensure returned %q", onDisk, tok)
	}
}

func TestEnsureToken_StableAcrossCalls(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")

	first := ensureToken(t, path)
	second := ensureToken(t, path)

	if !bytes.Equal(first, second) {
		t.Errorf("second call returned %q, want the first token %q", second, first)
	}
}

func TestEnsureToken_DifferentFilesGetDifferentTokens(t *testing.T) {
	dir := t.TempDir()

	// Each in a data directory of its own, which holds nothing but
	// Loadline's.
	a := ensureToken(t, filepath.Join(dir, "a", "token"))
	b := ensureToken(t, filepath.Join(dir, "b", "token"))

	if bytes.Equal(a, b) {
		t.Errorf("two new token files got the same token %q", a)
	}
}

func TestEnsureToken_CreatesParentDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "loadline", "token")

	ensureToken(t, path)

	if info, err := os.Stat(filepath.Dir(path)); err != nil || !info.IsDir() {
		t.Fatalf("parent directory was not created: %v", err)
	}
}

func TestEnsureToken_FileModeUserOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file mode bits do not express user-only access")
	}
	path := filepath.Join(t.TempDir(), "state", "token")

	ensureToken(t, path)

	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat token file: %v", err)
	}
	if got := fileInfo.Mode().Perm(); got != 0o600 {
		t.Errorf("token file mode = %o, want 600", got)
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("stat token directory: %v", err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Errorf("token directory mode = %o, want 700", got)
	}
}

func TestEnsureToken_LeavesOnlyTheTokenFile(t *testing.T) {
	dir := t.TempDir()

	ensureToken(t, filepath.Join(dir, "token"))

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read token directory: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "token" {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Errorf("directory holds %v, want only [token]", names)
	}
}

func TestEnsureToken_ToleratesTrailingNewline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	const want = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	if err := os.WriteFile(path, []byte(want+"\n"), 0o600); err != nil {
		t.Fatalf("write token fixture: %v", err)
	}

	if got := ensureToken(t, path); string(got) != want {
		t.Errorf("Ensure = %q, want %q", got, want)
	}
}

func TestEnsureToken_CorruptFileIsAnErrorAndStaysUntouched(t *testing.T) {
	for name, contents := range map[string]string{
		"empty":        "",
		"too short":    "00112233",
		"not hex":      "zz112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
		"odd length":   "00112233445566778899aabbccddeeff00112233445566778899aabbccddeef",
		"too long":     "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff00",
		"two tokens":   "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff\n00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
		"binary noise": "\x00\x01\x02\x03",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "token")
			if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
				t.Fatalf("write token fixture: %v", err)
			}

			if tok, err := token.Ensure(path); err == nil {
				t.Fatalf("Ensure accepted a corrupt token file and returned %q", tok)
			}

			onDisk, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read token file: %v", err)
			}
			if string(onDisk) != contents {
				t.Errorf("corrupt token file was rewritten to %q", onDisk)
			}
		})
	}
}

func TestEnsureToken_UnreadablePathIsAnError(t *testing.T) {
	if _, err := token.Ensure(t.TempDir()); err == nil {
		t.Fatal("Ensure accepted a directory as the token file")
	}
}

func TestEnsureToken_UncreatableDirectoryIsAnError(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	if _, err := token.Ensure(filepath.Join(blocker, "state", "token")); err == nil {
		t.Fatal("Ensure succeeded with a regular file where the directory belongs")
	}
}

func TestEnsureToken_ConcurrentCallersAgreeOnOneToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "token")
	const callers = 16

	tokens := make([][]byte, callers)
	errs := make([]error, callers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tokens[i], errs[i] = token.Ensure(path)
		}()
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d: %v", i, err)
		}
	}
	for i, tok := range tokens {
		if !bytes.Equal(tok, tokens[0]) {
			t.Errorf("caller %d got %q, caller 0 got %q", i, tok, tokens[0])
		}
	}
	if onDisk, err := os.ReadFile(path); err != nil || !bytes.Equal(onDisk, tokens[0]) {
		t.Errorf("token file holds %q (err %v), callers agreed on %q", onDisk, err, tokens[0])
	}
}

// The file a token is written to before it is linked into place belongs to
// its caller while it is there, and the preparation of the data directory,
// which other callers run meanwhile, must know it for one.
func TestEnsureToken_WritesFirstToAFileTheDataDirectoryLeavesToItsWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	var temps []string
	token.SetBeforePublish(t, func(temp string) { temps = append(temps, temp) })

	ensureToken(t, path)

	if len(temps) != 1 || filepath.Dir(temps[0]) != filepath.Dir(path) || !datadir.Temporary(filepath.Base(temps[0])) {
		t.Errorf("Ensure wrote the token first to %q, want one file beside %s that datadir.Temporary takes", temps, path)
	}
}

func TestReadToken_ReadsWithoutCreating(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")

	if _, err := token.Read(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Read of a missing file: err = %v, want fs.ErrNotExist", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Read created %s", path)
	}

	created := ensureToken(t, path)
	got, err := token.Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !bytes.Equal(got, created) {
		t.Errorf("Read = %q, want %q", got, created)
	}
}

func TestRotateToken_ReplacesTheTokenWithANewOne(t *testing.T) {
	path := filepath.Join(pathtest.RealTempDir(t), "token")
	old := ensureToken(t, path)

	got, err := token.Rotate(path)
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}

	raw, err := hex.DecodeString(string(got))
	if err != nil || len(raw) != 32 {
		t.Errorf("Rotate returned %q (%d bytes, %v), want 64 hex digits", got, len(raw), err)
	}
	if bytes.Equal(got, old) {
		t.Errorf("Rotate returned the old token %q, want a new one", got)
	}
	if onDisk := fspermtest.ReadWhenPlaced(t, path); !bytes.Equal(onDisk, got) {
		t.Errorf("token file holds %q, Rotate returned %q", onDisk, got)
	}
}

func TestRotateToken_LeavesNoTemporaryFile(t *testing.T) {
	path := filepath.Join(pathtest.RealTempDir(t), "token")
	ensureToken(t, path)

	if _, err := token.Rotate(path); err != nil {
		t.Fatalf("Rotate: %v", err)
	}

	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("read token directory: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "token" {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Errorf("directory holds %v, want only [token]", names)
	}
}

// Rotate renames a fresh file over the token rather than writing through the
// one that is there, so a second, hard-linked name keeps the old token: a
// write through the token's name would change it under every name.
func TestRotateToken_NeverWritesThroughASecondName(t *testing.T) {
	dir := pathtest.RealTempDir(t)
	path := filepath.Join(dir, "token")
	old := ensureToken(t, path)
	second := filepath.Join(dir, "token2")
	if err := os.Link(path, second); err != nil {
		t.Fatalf("hard-link the token: %v", err)
	}

	got, err := token.Rotate(path)
	if err != nil {
		t.Fatalf("Rotate: %v", err)
	}

	if onDisk := fspermtest.ReadWhenPlaced(t, path); !bytes.Equal(onDisk, got) {
		t.Errorf("the token holds %q, want the new token %q", onDisk, got)
	}
	kept, err := os.ReadFile(second)
	if err != nil {
		t.Fatalf("read the second name: %v", err)
	}
	if !bytes.Equal(kept, old) {
		t.Errorf("the second name holds %q, want the old token %q it was linked to", kept, old)
	}
}

// Rotate refuses a token file that is a link: renaming over it would not put
// the new token where readers of the token look. (Making a symbolic link needs
// privilege on Windows, so CI checks this one.)
func TestRotateToken_RefusesATokenThatIsALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a symbolic link needs privilege on Windows; CI checks the Unix link")
	}
	dir := t.TempDir()
	const want = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	target := filepath.Join(dir, "real-token")
	if err := os.WriteFile(target, []byte(want), 0o600); err != nil {
		t.Fatalf("write the link's target: %v", err)
	}
	path := filepath.Join(dir, "token")
	if err := os.Symlink(target, path); err != nil {
		t.Fatalf("symlink the token: %v", err)
	}

	if tok, err := token.Rotate(path); err == nil {
		t.Fatalf("Rotate accepted a symlinked token and returned %q", tok)
	}
	if onDisk, err := os.ReadFile(target); err != nil || string(onDisk) != want {
		t.Errorf("the link's target holds %q (%v), want it left at %q", onDisk, err, want)
	}
}

// A rename that fails with anything but a transient hold is returned at once,
// not retried: only a hold Windows reports clears with time.
func TestRotateToken_DoesNotRetryAnErrorThatIsNotAHold(t *testing.T) {
	path := filepath.Join(pathtest.RealTempDir(t), "token")
	if _, err := token.Ensure(path); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	token.SetRotateBudget(t, 40*time.Millisecond, 8*time.Millisecond)
	calls := 0
	fail := errors.New("disk full")
	token.SetRenameToken(t, func(string, string) error {
		calls++
		return fail
	})

	if _, err := token.Rotate(path); !errors.Is(err, fail) {
		t.Errorf("Rotate error = %v, want it to surface the rename error", err)
	}
	if calls != 1 {
		t.Errorf("Rotate renamed %d times, want it to give up at once on an error that is not a hold", calls)
	}
}

func TestReadToken_RejectsWhatEnsureTokenRejects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("not a token"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := token.Read(path); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Read of a corrupt file: err = %v, want a format error", err)
	}
}
