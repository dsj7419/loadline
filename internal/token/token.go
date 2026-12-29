// Package token keeps the ingest token, the secret that Loadline's hooks and
// commands show its server, in a file. It creates the token once, reads it
// back, and keeps the file private to the user.
package token

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/filehold"
)

// tokenBytes is the amount of randomness in an ingest token.
const tokenBytes = 32

var (
	// rotateBudget bounds how long Rotate waits out another process's hold on
	// the token file while it renames the new token over it. A reader lets go
	// in moments; the budget covers an antivirus scanner's brief hold. Tests
	// shorten it.
	rotateBudget = 2 * time.Second
	// maxRotateDelay caps the pause between those tries.
	maxRotateDelay = 100 * time.Millisecond
	// renameToken renames the new token's temporary file over the old one.
	// Tests replace it to drive the retry a Windows hold triggers.
	renameToken = os.Rename
)

// testHookBeforePublish, when a test sets it, runs once a new token is
// written to its temporary file, at temp, and before it is linked into
// place.
var testHookBeforePublish func(temp string)

// Ensure returns the ingest token stored at path, creating it first when
// the file does not exist. The token is tokenBytes random bytes, hex-encoded.
// Creating it first makes the directory that holds it private to the user.
// A file that holds anything else is an error, never silently replaced,
// because replacing it would lock out every hook that already holds the old
// token.
//
// It is safe to call from several processes at once: the token is written to
// a private temporary file and then linked into place, which fails if the
// file already exists, so a reader never sees a partly written token and
// every caller ends up with the same value.
func Ensure(path string) ([]byte, error) {
	token, err := readToken(path)
	if err == nil {
		return token, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	// Whoever reads the token can feed the dashboard and read it. Made
	// private before the token is written, the directory passes nothing
	// wider down to it, whatever folder LOADLINE_HOME puts it in.
	if err := datadir.Make(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("prepare the token's directory: %w", err)
	}
	return createToken(path)
}

// Read returns the ingest token stored at path, holding it to the same
// rule as Ensure, but never creates one: a missing file is an error
// that matches fs.ErrNotExist.
func Read(path string) ([]byte, error) {
	return readToken(path)
}

// Rotate replaces the token at path with a fresh one and returns it, writing it
// to a temporary file beside path and renaming that over path so the old file
// is never written through. On Windows a rename over a file a reader or
// antivirus scanner holds open for a moment is retried for up to rotateBudget
// (the errors filehold.Held names). A path that is not a regular file is
// refused.
func Rotate(path string) ([]byte, error) {
	clean := filepath.Clean(path)
	info, err := os.Lstat(clean)
	if err != nil {
		return nil, fmt.Errorf("read token file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("token file %s is not a regular file, so the new token cannot take its place", clean)
	}

	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("generate token: %w", err)
	}
	token := []byte(hex.EncodeToString(raw))

	tempPath, err := writeTempFile(filepath.Dir(clean), token)
	if err != nil {
		return nil, err
	}
	defer func() {
		// Clear the temp file a failed rename leaves behind.
		_ = os.Remove(tempPath)
	}()

	if err := renameOverToken(tempPath, clean); err != nil {
		return nil, fmt.Errorf("replace the token file: %w", err)
	}
	return token, nil
}

// renameOverToken renames from over to, trying again after a growing pause
// while a hold on to refuses it and rotateBudget allows, and at least once.
func renameOverToken(from, to string) error {
	deadline := time.Now().Add(rotateBudget)
	delay := time.Millisecond
	for {
		err := renameToken(from, to)
		if err == nil || !filehold.Held(err) || !time.Now().Add(delay).Before(deadline) {
			return err
		}
		time.Sleep(delay)
		delay = min(2*delay, maxRotateDelay)
	}
}

func readToken(path string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read token file: %w", err)
	}

	token := bytes.TrimSpace(data)
	if raw, err := hex.DecodeString(string(token)); err != nil || len(raw) != tokenBytes {
		return nil, fmt.Errorf("token file %s does not hold %d hex characters; delete it to generate a new token",
			path, 2*tokenBytes)
	}
	return token, nil
}

// createToken publishes a new token at path, or returns the token another
// process published first.
func createToken(path string) ([]byte, error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("generate token: %w", err)
	}
	token := []byte(hex.EncodeToString(raw))

	tempPath, err := writeTempFile(filepath.Dir(path), token)
	if err != nil {
		return nil, err
	}
	defer func() {
		// Best effort. The token is already published by this call or by the
		// process that won, so a leftover name only costs tidiness.
		_ = os.Remove(tempPath)
	}()

	if testHookBeforePublish != nil {
		testHookBeforePublish(tempPath)
	}
	if err := os.Link(tempPath, path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return readToken(path)
		}
		return nil, fmt.Errorf("publish token file: %w", err)
	}
	return token, nil
}

// writeTempFile writes content to a new user-only file in dir and returns its
// path.
func writeTempFile(dir string, content []byte) (string, error) {
	file, err := os.CreateTemp(dir, ".token-*")
	if err != nil {
		return "", fmt.Errorf("create temporary token file: %w", err)
	}

	_, writeErr := file.Write(content)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return "", fmt.Errorf("write temporary token file: %w", err)
	}
	return file.Name(), nil
}
