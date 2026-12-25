// Package outputtest shows what the code under test prints and logs, for the
// tests of code that handles secrets.
package outputtest

import (
	"bytes"
	"log"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// Of runs run and returns what this process wrote meanwhile to os.Stdout and
// os.Stderr, and logged at any level with the default loggers of slog and log.
// It does not see what the runtime prints by itself, as for a panic, nor the
// builtin println, nor a logger or writer that took os.Stdout or os.Stderr before
// the call. No other test may run at the same time.
func Of(tb testing.TB, run func()) string {
	tb.Helper()
	printed, err := os.Create(filepath.Join(tb.TempDir(), "output"))
	if err != nil {
		tb.Fatal(err)
	}
	defer func() { _ = printed.Close() }()
	var logged bytes.Buffer
	func() {
		defer redirect(printed, &logged)()
		run()
	}()
	content, err := os.ReadFile(printed.Name())
	if err != nil {
		tb.Fatal(err)
	}
	return string(content) + logged.String()
}

// redirect leads the output of this process to printed and logged, and returns
// what leads it back.
func redirect(printed *os.File, logged *bytes.Buffer) (restore func()) {
	stdout, stderr, logger := os.Stdout, os.Stderr, slog.Default()
	// slog.SetDefault changes these two as well, but not back.
	logTo, logFlags := log.Writer(), log.Flags()
	os.Stdout, os.Stderr = printed, printed
	slog.SetDefault(slog.New(slog.NewTextHandler(logged, &slog.HandlerOptions{Level: slog.Level(math.MinInt)})))
	return func() {
		os.Stdout, os.Stderr = stdout, stderr
		slog.SetDefault(logger)
		log.SetOutput(logTo)
		log.SetFlags(logFlags)
	}
}
