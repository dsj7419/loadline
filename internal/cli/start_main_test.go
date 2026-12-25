package cli_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/fakeclaude"
	"github.com/dsj7419/loadline/internal/sessionenv"
)

// The program's own main hands a context to every command that ends at the
// first Ctrl+C, and passes on the exit code.
func TestStart_ThroughTheRealMain(t *testing.T) {
	f := newStartFixture(t)
	exe := builtLoadline(t)
	start := func() started {
		t.Helper()
		return f.run(exec.CommandContext(t.Context(), exe, "start", "-p", "fix the build"), "", f.work)
	}

	checkRan(t, start(), f.on(".claude-work", f.work, "-p", "fix the build"), "loadline: account Work (Client work)\n")

	f.env[fakeclaude.ExitVar] = "3"
	if got := start(); got.claude == nil || got.code != 3 {
		t.Errorf("loadline ended with %d and said %q, want claude's exit code, 3", got.code, got.stderr)
	}

	f.env["LOADLINE_ACCOUNT"] = "Nope"
	checkRefused(t, start(), 125, `"Nope"`)
}

// buildLimit bounds the build of loadline, which can have all it needs to
// compile first.
const buildLimit = 10 * time.Minute

var (
	buildLoadline sync.Once
	loadlineExe   string
)

// builtLoadline returns the path of loadline as a release builds it, without
// cgo. The go command runs with the environment from before TestMain sealed it,
// which has its caches, less what belongs to a session. It reads nothing of
// Loadline's or Claude Code's, and writes only the program.
func builtLoadline(t *testing.T) string {
	t.Helper()
	// The go command repeats a test's last result until something that the test
	// read has changed. It doesn't know what the build below reads, but for the
	// packages that the test has in it, and those are all but this file.
	if _, err := os.ReadFile(filepath.Join("..", "..", "cmd", "loadline", "main.go")); err != nil {
		t.Fatal(err)
	}
	buildLoadline.Do(func() {
		dir, err := os.MkdirTemp("", "built-")
		if err != nil {
			t.Fatal(err)
		}
		exe := filepath.Join(dir, "loadline")
		if runtime.GOOS == "windows" {
			exe += ".exe"
		}
		ctx, cancel := context.WithTimeout(t.Context(), buildLimit)
		defer cancel()
		// GOFLAGS can hold -race, which needs cgo.
		build := exec.CommandContext(ctx, "go", "build", "-race=false", "-o", exe, "github.com/dsj7419/loadline/cmd/loadline") //nolint:gosec // G204: the go command, building this module
		build.Env = append(sessionenv.Strip(unsealedEnv), "CGO_ENABLED=0")
		if output, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build loadline: %v\n%s", err, output)
		}
		loadlineExe = exe
	})
	if loadlineExe == "" {
		t.Fatal("another test could not build loadline")
	}
	return loadlineExe
}
